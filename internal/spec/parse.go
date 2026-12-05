package spec

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ekesti/c0/internal/abi"
)

// ParsePackage parses and type-checks all //c0: declarations in dir for target.
func ParsePackage(dir string, target abi.Target) (*Package, error) {
	if err := target.Validate(); err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	pkgName, files, fileNames, err := loadTargetFiles(fset, dir, target, true, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return &Package{Dir: dir, Target: target}, nil
	}

	sizes := types.SizesFor("gc", target.Arch)
	conf := types.Config{
		Importer:         newSourceImporter(dir, target),
		Sizes:            sizes,
		IgnoreFuncBodies: true,
		Error:            func(error) {}, // Tolerate unrelated missing generated symbols; c0 types are validated strictly.
	}
	info := &types.Info{
		Implicits: make(map[ast.Node]types.Object),
	}
	tpkg, _ := conf.Check(pkgName, fset, files, info)

	p := &Package{
		Name:   pkgName,
		Dir:    dir,
		Target: target,
	}
	neededImports := make(map[string]ImportSpec)

	for fi, f := range files {
		fileImports := collectFileImports(f, info)
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			switch gd.Tok {
			case token.VAR:
				if err := parseVarDecl(p, fset, tpkg, sizes, gd, fileNames[fi], fileImports, neededImports); err != nil {
					return nil, err
				}
			case token.TYPE:
				if err := parseTypeDecl(p, fset, tpkg, sizes, gd, fileNames[fi], fileImports, neededImports); err != nil {
					return nil, err
				}
			}
		}
	}

	for _, im := range neededImports {
		p.Imports = append(p.Imports, im)
	}
	sort.Slice(p.Imports, func(i, j int) bool { return p.Imports[i].Path < p.Imports[j].Path })
	return p, nil
}

func parseTypeDecl(
	p *Package,
	fset *token.FileSet,
	tpkg *types.Package,
	sizes types.Sizes,
	gd *ast.GenDecl,
	fileName string,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) error {
	for _, sp := range gd.Specs {
		ts, ok := sp.(*ast.TypeSpec)
		if !ok {
			continue
		}
		doc := ts.Doc
		if doc == nil && len(gd.Specs) == 1 {
			doc = gd.Doc
		}
		dirLine, ok := extractDirective(doc)
		if !ok {
			continue
		}
		kind, attrs, err := parseDirective(dirLine)
		if err != nil {
			return fmt.Errorf("%s:%s: %w", fileName, ts.Name.Name, err)
		}
		if tlist, ok := attrs["targets"]; ok && !targetInList(p.Target, tlist) {
			continue
		}

		switch kind {
		case "c", "objc", "com":
			err = parseInterfaceDecl(p, fset, tpkg, sizes, ts, kind, attrs, fileImports, neededImports)
		case "callback":
			err = parseCallbackDecl(p, fset, tpkg, sizes, ts, attrs, fileImports, neededImports)
		case "leaf_getter":
			err = parseLeafGetterDecl(p, fset, tpkg, sizes, ts, attrs, fileImports, neededImports)
		case "leaf_noop":
			p.LeafNoops = append(p.LeafNoops, LeafNoopSpec{Name: ts.Name.Name})
		default:
			err = fmt.Errorf("unknown directive //c0:%s", kind)
		}
		if err != nil {
			return fmt.Errorf("%s:%s: %w", fileName, ts.Name.Name, err)
		}
	}
	return nil
}

type callGroupOpts struct {
	conv                  abi.CallConv
	defaultNoReenter      bool
	defaultErrno          bool
	defaultErrnoFn        string
	defaultFnExpr         string
	msgSendExpr           string
	msgSendStretExpr      string
	msgSendSuperExpr      string
	msgSendSuperStretExpr string
}

func parseCallGroupOpts(target abi.Target, kind string, attrs map[string]string) (callGroupOpts, error) {
	var g callGroupOpts
	switch kind {
	case "c":
		g.conv = abi.ConvC
	case "fn":
		g.conv = abi.ConvC
		g.defaultFnExpr = attrs["_pos0"]
		if g.defaultFnExpr == "" {
			return g, fmt.Errorf("//c0:fn requires a function pointer expression")
		}
	case "objc":
		g.conv = abi.ConvObjC
		if !target.IsApple() {
			return g, fmt.Errorf("//c0:objc is only valid on darwin/ios targets (got %s)", target)
		}
		g.msgSendExpr = attrs["msgSend"]
		g.msgSendStretExpr = attrs["msgSendStret"]
		g.msgSendSuperExpr = attrs["msgSendSuper"]
		g.msgSendSuperStretExpr = attrs["msgSendSuperStret"]
		if g.msgSendExpr == "" {
			return g, fmt.Errorf("//c0:objc requires msgSend=<expr>")
		}
	case "com":
		g.conv = abi.ConvCOM
	default:
		return g, fmt.Errorf("unsupported call directive //c0:%s", kind)
	}
	g.defaultNoReenter = hasFlag(attrs, "noreenter")
	g.defaultErrno = hasFlag(attrs, "errno") || attrs["errno"] != ""
	if v := attrs["errno"]; v != "" && v != "true" {
		g.defaultErrnoFn = v
	}
	return g, nil
}

func parseItemAttrs(doc *ast.CommentGroup, name string) (map[string]string, error) {
	line, ok := extractDirective(doc)
	if !ok {
		return map[string]string{}, nil
	}
	mk, ma, err := parseDirective(line)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	switch mk {
	case "sel", "slot", "fn":
		if v, ok := ma["_pos0"]; ok {
			ma[mk] = v
		}
	case "opt":
	default:
		return nil, fmt.Errorf("%s: unsupported item directive //c0:%s", name, mk)
	}
	return ma, nil
}

func buildCallSpec(
	p *Package,
	fset *token.FileSet,
	tpkg *types.Package,
	sizes types.Sizes,
	name string,
	ft *ast.FuncType,
	sig *types.Signature,
	group callGroupOpts,
	mAttrs map[string]string,
	assignVar bool,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) (CallSpec, error) {
	noReenter := group.defaultNoReenter
	if hasFlag(mAttrs, "noreenter") {
		noReenter = true
	}
	if hasFlag(mAttrs, "reenter") {
		noReenter = false
	}
	captureErrno := group.defaultErrno || hasFlag(mAttrs, "errno") || mAttrs["errno"] != ""
	errnoFn := group.defaultErrnoFn
	if v := mAttrs["errno"]; v != "" && v != "true" {
		errnoFn = v
	}
	if captureErrno && !p.Target.IsWindows() && errnoFn == "" {
		return CallSpec{}, fmt.Errorf("%s: errno on %s requires errno=<errnoLocationFnExpr> (e.g. dlsym __errno_location, __error, or __errno)", name, p.Target)
	}

	goParams, err := extractParams(fset, ft.Params, sig.Params(), sizes, fileImports, neededImports)
	if err != nil {
		return CallSpec{}, fmt.Errorf("%s: %w", name, err)
	}

	var res Result
	if assignVar && captureErrno {
		res, err = extractVarErrnoResult(fset, ft.Results, sig.Results(), sizes, fileImports, neededImports)
	} else {
		res, err = extractResult(fset, ft.Results, sig.Results(), sizes, fileImports, neededImports)
	}
	if err != nil {
		return CallSpec{}, fmt.Errorf("%s: %w", name, err)
	}

	cs := CallSpec{
		Name:         name,
		AssignVar:    assignVar,
		Conv:         group.conv,
		NoReenter:    noReenter,
		CaptureErrno: captureErrno,
		ErrnoFnExpr:  errnoFn,
		COMSlot:      -1,
		GoParams:     goParams,
		Result:       res,
	}

	switch group.conv {
	case abi.ConvC:
		fnExpr := mAttrs["fn"]
		if fnExpr == "" {
			fnExpr = group.defaultFnExpr
		}
		if fnExpr != "" {
			cs.FnExpr = fnExpr
			cs.Params = goParams
		} else {
			if len(goParams) == 0 || goParams[0].ABI.Kind != abi.Uintptr {
				return CallSpec{}, fmt.Errorf("%s: //c0:c declaration without //c0:fn must take uintptr function pointer as first parameter", name)
			}
			cs.ExplicitFn = true
			cs.Params = goParams[1:]
		}

	case abi.ConvObjC:
		cs.ObjCSuper = hasFlag(mAttrs, "super")
		if cs.ObjCSuper {
			if group.msgSendSuperExpr == "" {
				return CallSpec{}, fmt.Errorf("%s: super requires msgSendSuper=<expr> on //c0:objc", name)
			}
			cs.FnExpr = group.msgSendSuperExpr
			cs.FnStretExpr = group.msgSendSuperStretExpr
		} else {
			cs.FnExpr = group.msgSendExpr
			cs.FnStretExpr = group.msgSendStretExpr
		}
		if cs.FnStretExpr != "" && !exprRootDeclared(cs.FnStretExpr, p.Target, tpkg, fileImports) {
			cs.FnStretMissing = true
		}
		selName := mAttrs["sel"]
		selVar := mAttrs["selVar"]
		if selName != "" || selVar != "" {
			if len(goParams) < 1 {
				return CallSpec{}, fmt.Errorf("%s: //c0:objc declaration requires receiver parameter", name)
			}
			cs.ObjCSel = selName
			cs.ObjCSelVar = selVar
			cs.Params = make([]Param, 0, len(goParams)+1)
			cs.Params = append(cs.Params, goParams[0], Param{Name: "_sel", GoType: "uintptr", ABI: abi.UintptrType()})
			cs.Params = append(cs.Params, goParams[1:]...)
		} else {
			if len(goParams) < 2 {
				return CallSpec{}, fmt.Errorf("%s: //c0:objc declaration without //c0:sel requires (receiver, sel, ...) parameters", name)
			}
			cs.Params = goParams
		}

	case abi.ConvCOM:
		slotStr := mAttrs["slot"]
		if slotStr == "" {
			return CallSpec{}, fmt.Errorf("%s: //c0:com declaration requires //c0:slot <N>", name)
		}
		slot, err := strconv.Atoi(slotStr)
		if err != nil || slot < 0 {
			return CallSpec{}, fmt.Errorf("%s: invalid COM slot %q", name, slotStr)
		}
		if len(goParams) < 1 || !goParams[0].ABI.IsInteger() || goParams[0].ABI.Size != 8 {
			return CallSpec{}, fmt.Errorf("%s: //c0:com declaration first parameter must be 64-bit self/this pointer", name)
		}
		cs.COMSlot = slot
		cs.Params = goParams
	}

	return cs, nil
}

func parseVarDecl(
	p *Package,
	fset *token.FileSet,
	tpkg *types.Package,
	sizes types.Sizes,
	gd *ast.GenDecl,
	fileName string,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) error {
	blockLine, hasBlockDir := extractDirective(gd.Doc)
	var blockGroup callGroupOpts
	if hasBlockDir {
		kind, attrs, err := parseDirective(blockLine)
		if err != nil {
			return fmt.Errorf("%s: %w", fileName, err)
		}
		if tlist, ok := attrs["targets"]; ok && !targetInList(p.Target, tlist) {
			return nil
		}
		blockGroup, err = parseCallGroupOpts(p.Target, kind, attrs)
		if err != nil {
			return fmt.Errorf("%s: %w", fileName, err)
		}
	}

	for _, sp := range gd.Specs {
		vs, ok := sp.(*ast.ValueSpec)
		if !ok {
			continue
		}
		label := "var"
		if len(vs.Names) > 0 {
			label = vs.Names[0].Name
		}

		var group callGroupOpts
		var itemAttrs map[string]string
		if hasBlockDir {
			group = blockGroup
			var err error
			itemAttrs, err = parseItemAttrs(vs.Doc, label)
			if err != nil {
				return fmt.Errorf("%s:%w", fileName, err)
			}
		} else {
			line, ok := extractDirective(vs.Doc)
			if !ok {
				continue
			}
			kind, attrs, err := parseDirective(line)
			if err != nil {
				return fmt.Errorf("%s:%s: %w", fileName, label, err)
			}
			if tlist, ok := attrs["targets"]; ok && !targetInList(p.Target, tlist) {
				continue
			}
			group, err = parseCallGroupOpts(p.Target, kind, attrs)
			if err != nil {
				return fmt.Errorf("%s:%s: %w", fileName, label, err)
			}
			itemAttrs = attrs
		}

		ft, ok := vs.Type.(*ast.FuncType)
		if !ok {
			return fmt.Errorf("%s:%s: //c0 var declaration must have a func(...) type", fileName, label)
		}
		if len(vs.Values) > 0 {
			return fmt.Errorf("%s:%s: //c0 var declaration must not have an initializer", fileName, label)
		}

		for _, ident := range vs.Names {
			obj := tpkg.Scope().Lookup(ident.Name)
			if obj == nil {
				return fmt.Errorf("%s:%s: var not found in package scope", fileName, ident.Name)
			}
			sig, ok := obj.Type().Underlying().(*types.Signature)
			if !ok {
				return fmt.Errorf("%s:%s: var type is not a function signature", fileName, ident.Name)
			}
			cs, err := buildCallSpec(p, fset, tpkg, sizes, ident.Name, ft, sig, group, itemAttrs, true, fileImports, neededImports)
			if err != nil {
				return fmt.Errorf("%s:%w", fileName, err)
			}
			p.Calls = append(p.Calls, cs)
		}
	}
	return nil
}

func parseInterfaceDecl(
	p *Package,
	fset *token.FileSet,
	tpkg *types.Package,
	sizes types.Sizes,
	ts *ast.TypeSpec,
	kind string,
	attrs map[string]string,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) error {
	iface, ok := ts.Type.(*ast.InterfaceType)
	if !ok {
		return fmt.Errorf("//c0:%s must annotate an interface type", kind)
	}
	group, err := parseCallGroupOpts(p.Target, kind, attrs)
	if err != nil {
		return err
	}

	obj := tpkg.Scope().Lookup(ts.Name.Name)
	if obj == nil {
		return fmt.Errorf("type %s not found in package scope", ts.Name.Name)
	}
	tIface, ok := obj.Type().Underlying().(*types.Interface)
	if !ok {
		return fmt.Errorf("type %s underlying type is not interface", ts.Name.Name)
	}
	methodByName := make(map[string]*types.Signature, tIface.NumExplicitMethods())
	for i := range tIface.NumExplicitMethods() {
		m := tIface.ExplicitMethod(i)
		if sig, ok := m.Type().(*types.Signature); ok {
			methodByName[m.Name()] = sig
		}
	}

	for _, field := range iface.Methods.List {
		if len(field.Names) != 1 {
			return fmt.Errorf("embedded interfaces are not supported in //c0:%s", kind)
		}
		mName := field.Names[0].Name
		ft, ok := field.Type.(*ast.FuncType)
		if !ok {
			return fmt.Errorf("method %s is not a function signature", mName)
		}
		sig, ok := methodByName[mName]
		if !ok {
			return fmt.Errorf("method %s not type-checked", mName)
		}
		mAttrs, err := parseItemAttrs(field.Doc, "method "+mName)
		if err != nil {
			return err
		}
		cs, err := buildCallSpec(p, fset, tpkg, sizes, mName, ft, sig, group, mAttrs, false, fileImports, neededImports)
		if err != nil {
			return fmt.Errorf("method %w", err)
		}
		p.Calls = append(p.Calls, cs)
	}
	return nil
}

func parseCallbackDecl(
	p *Package,
	fset *token.FileSet,
	tpkg *types.Package,
	sizes types.Sizes,
	ts *ast.TypeSpec,
	attrs map[string]string,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) error {
	ft, ok := ts.Type.(*ast.FuncType)
	if !ok {
		return fmt.Errorf("//c0:callback must annotate a func type")
	}
	targetFn := attrs["target"]
	if targetFn == "" {
		return fmt.Errorf("//c0:callback requires target=<goFuncName>")
	}
	conv := abi.ConvC
	if attrs["conv"] == "com" {
		conv = abi.ConvCOM
	}

	sig, err := lookupFuncType(tpkg, ts.Name.Name)
	if err != nil {
		return err
	}
	params, err := extractParams(fset, ft.Params, sig.Params(), sizes, fileImports, neededImports)
	if err != nil {
		return err
	}
	// Leaf getters only emit func <Name>Addr() uintptr in generated Go, so their
	// return type's imports must not be added to neededImports.
	res, err := extractResult(fset, ft.Results, sig.Results(), sizes, fileImports, map[string]ImportSpec{})
	if err != nil {
		return err
	}
	p.Callbacks = append(p.Callbacks, CallbackSpec{
		Name:       ts.Name.Name,
		TargetFunc: targetFn,
		Conv:       conv,
		Params:     params,
		Result:     res,
	})
	return nil
}

func parseLeafGetterDecl(
	p *Package,
	fset *token.FileSet,
	tpkg *types.Package,
	sizes types.Sizes,
	ts *ast.TypeSpec,
	attrs map[string]string,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) error {
	ft, ok := ts.Type.(*ast.FuncType)
	if !ok {
		return fmt.Errorf("//c0:leaf_getter must annotate a func type")
	}
	fieldName := attrs["field"]
	indexStr := attrs["index"]
	if (fieldName == "") == (indexStr == "") {
		return fmt.Errorf("//c0:leaf_getter requires exactly one of field=<FieldName> or index=<N>")
	}

	sig, err := lookupFuncType(tpkg, ts.Name.Name)
	if err != nil {
		return err
	}
	if sig.Params().Len() != 1 {
		return fmt.Errorf("//c0:leaf_getter must take exactly 1 pointer parameter")
	}
	ptrType, ok := sig.Params().At(0).Type().Underlying().(*types.Pointer)
	if !ok {
		return fmt.Errorf("//c0:leaf_getter parameter must be a pointer to struct or array")
	}

	var fieldOff int64 = -1
	var fieldABI *abi.Type
	if indexStr != "" {
		idx, err := strconv.Atoi(indexStr)
		if err != nil || idx < 0 {
			return fmt.Errorf("invalid index %q", indexStr)
		}
		arrType, ok := ptrType.Elem().Underlying().(*types.Array)
		if !ok {
			return fmt.Errorf("//c0:leaf_getter index= requires pointer to array")
		}
		if int64(idx) >= arrType.Len() {
			return fmt.Errorf("index %d out of range for array length %d", idx, arrType.Len())
		}
		elemABI, err := toABIType(arrType.Elem(), sizes)
		if err != nil {
			return err
		}
		fieldOff = int64(idx) * elemABI.Size
		fieldABI = elemABI
		fieldName = fmt.Sprintf("[%d]", idx)
	} else {
		st, ok := ptrType.Elem().Underlying().(*types.Struct)
		if !ok {
			return fmt.Errorf("//c0:leaf_getter field= requires pointer to struct")
		}
		stABI, err := toABIType(ptrType.Elem(), sizes)
		if err != nil {
			return err
		}
		for _, f := range stABI.Fields {
			if f.Name == fieldName {
				fieldOff = f.Offset
				fieldABI = f.Type
				break
			}
		}
		if fieldOff < 0 {
			return fmt.Errorf("struct %s has no field %q", st.String(), fieldName)
		}
	}

	// Leaf getters only emit func <Name>Addr() uintptr in generated Go, so their
	// return type's imports must not be added to neededImports.
	res, err := extractResult(fset, ft.Results, sig.Results(), sizes, fileImports, map[string]ImportSpec{})
	if err != nil {
		return err
	}
	if res.ABI.IsVoid() || !res.ABI.IsScalar() {
		return fmt.Errorf("//c0:leaf_getter must return a scalar type")
	}
	if fieldABI.Kind != res.ABI.Kind || fieldABI.Size != res.ABI.Size {
		return fmt.Errorf("field %s type (%s) does not match return type (%s)", fieldName, fieldABI.Name, res.ABI.Name)
	}

	p.LeafGetters = append(p.LeafGetters, LeafGetterSpec{
		Name:        ts.Name.Name,
		FieldName:   fieldName,
		FieldOffset: fieldOff,
		Result:      res,
	})
	return nil
}

func lookupFuncType(tpkg *types.Package, name string) (*types.Signature, error) {
	obj := tpkg.Scope().Lookup(name)
	if obj == nil {
		return nil, fmt.Errorf("type %s not found", name)
	}
	sig, ok := obj.Type().Underlying().(*types.Signature)
	if !ok {
		return nil, fmt.Errorf("type %s is not a function signature", name)
	}
	return sig, nil
}

// --- Type conversion ---

func extractParams(
	fset *token.FileSet,
	astList *ast.FieldList,
	tuple *types.Tuple,
	sizes types.Sizes,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) ([]Param, error) {
	if tuple == nil || tuple.Len() == 0 {
		return nil, nil
	}
	astTypes := flattenFieldTypes(astList)
	if len(astTypes) != tuple.Len() {
		return nil, fmt.Errorf("parameter count mismatch: ast=%d types=%d", len(astTypes), tuple.Len())
	}
	params := make([]Param, tuple.Len())
	for i := range tuple.Len() {
		v := tuple.At(i)
		at, err := toABIType(v.Type(), sizes)
		if err != nil {
			return nil, fmt.Errorf("param %d (%s): %w", i, v.Name(), err)
		}
		name := v.Name()
		if name == "" || name == "_" {
			name = fmt.Sprintf("a%d", i)
		}
		recordNeededImports(astTypes[i], fileImports, neededImports)
		params[i] = Param{Name: name, GoType: exprString(fset, astTypes[i]), ABI: at}
	}
	return params, nil
}

func extractResult(
	fset *token.FileSet,
	astList *ast.FieldList,
	tuple *types.Tuple,
	sizes types.Sizes,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) (Result, error) {
	if tuple == nil || tuple.Len() == 0 {
		return Result{ABI: abi.VoidType()}, nil
	}
	if tuple.Len() > 1 {
		return Result{}, fmt.Errorf("foreign signatures may return at most 1 value (got %d)", tuple.Len())
	}
	return extractSingleResult(fset, astList, tuple.At(0).Type(), sizes, fileImports, neededImports)
}

func extractVarErrnoResult(
	fset *token.FileSet,
	astList *ast.FieldList,
	tuple *types.Tuple,
	sizes types.Sizes,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) (Result, error) {
	if tuple == nil || tuple.Len() == 0 || tuple.Len() > 2 {
		return Result{}, fmt.Errorf("var with errno must return (T, uintptr) or uintptr")
	}
	last, err := toABIType(tuple.At(tuple.Len()-1).Type(), sizes)
	if err != nil || last.Kind != abi.Uintptr {
		return Result{}, fmt.Errorf("var with errno must have trailing uintptr errno result")
	}
	if tuple.Len() == 1 {
		return Result{ABI: abi.VoidType()}, nil
	}
	return extractSingleResult(fset, astList, tuple.At(0).Type(), sizes, fileImports, neededImports)
}

func extractSingleResult(
	fset *token.FileSet,
	astList *ast.FieldList,
	t types.Type,
	sizes types.Sizes,
	fileImports map[string]ImportSpec,
	neededImports map[string]ImportSpec,
) (Result, error) {
	astTypes := flattenFieldTypes(astList)
	at, err := toABIType(t, sizes)
	if err != nil {
		return Result{}, fmt.Errorf("result: %w", err)
	}
	recordNeededImports(astTypes[0], fileImports, neededImports)
	return Result{GoType: exprString(fset, astTypes[0]), ABI: at}, nil
}

func toABIType(t types.Type, sizes types.Sizes) (*abi.Type, error) {
	if t == nil {
		return nil, fmt.Errorf("nil type")
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool:
			return abi.BoolType(), nil
		case types.Int8:
			return abi.Int8Type(), nil
		case types.Uint8:
			return abi.Uint8Type(), nil
		case types.Int16:
			return abi.Int16Type(), nil
		case types.Uint16:
			return abi.Uint16Type(), nil
		case types.Int32:
			return abi.Int32Type(), nil
		case types.Uint32:
			return abi.Uint32Type(), nil
		case types.Int64, types.Int:
			return abi.Int64Type(), nil
		case types.Uint64, types.Uint:
			return abi.Uint64Type(), nil
		case types.Uintptr:
			return abi.UintptrType(), nil
		case types.Float32:
			return abi.Float32Type(), nil
		case types.Float64:
			return abi.Float64Type(), nil
		case types.UnsafePointer:
			return abi.PointerType("unsafe.Pointer"), nil
		case types.Invalid:
			return nil, fmt.Errorf("unresolved/invalid Go type %s", t.String())
		default:
			return nil, fmt.Errorf("unsupported basic type %s", u.String())
		}
	case *types.Pointer:
		return abi.PointerType(t.String()), nil
	case *types.Array:
		elem, err := toABIType(u.Elem(), sizes)
		if err != nil {
			return nil, err
		}
		return abi.ArrayType(elem, u.Len()), nil
	case *types.Struct:
		rawVars := make([]*types.Var, u.NumFields())
		for i := range u.NumFields() {
			rawVars[i] = u.Field(i)
		}
		offs := sizes.Offsetsof(rawVars)
		var fields []abi.Field
		for i := range u.NumFields() {
			f := u.Field(i)
			if isHostLayoutMarker(f.Type()) {
				continue
			}
			ft, err := toABIType(f.Type(), sizes)
			if err != nil {
				return nil, fmt.Errorf("struct field %s: %w", f.Name(), err)
			}
			if ft.Size == 0 {
				continue
			}
			fields = append(fields, abi.Field{Name: f.Name(), Type: ft, Offset: offs[i]})
		}
		return &abi.Type{
			Kind:   abi.Struct,
			Name:   t.String(),
			Size:   sizes.Sizeof(u),
			Align:  sizes.Alignof(u),
			Fields: fields,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported ABI type %s (%T)", t.String(), u)
	}
}

func isHostLayoutMarker(t types.Type) bool {
	named, ok := t.(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	return obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == "structs" && obj.Name() == "HostLayout"
}

// --- Directive & AST helpers ---

func extractDirective(doc *ast.CommentGroup) (string, bool) {
	if doc == nil {
		return "", false
	}
	for _, c := range doc.List {
		if strings.HasPrefix(c.Text, "//c0:") {
			return strings.TrimSpace(strings.TrimPrefix(c.Text, "//c0:")), true
		}
	}
	return "", false
}

func parseDirective(line string) (kind string, attrs map[string]string, err error) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", nil, fmt.Errorf("empty //c0: directive")
	}
	kind = fields[0]
	attrs = make(map[string]string)
	pos := 0
	for _, tok := range fields[1:] {
		if k, v, ok := strings.Cut(tok, "="); ok {
			attrs[k] = v
		} else if pos == 0 && (kind == "sel" || kind == "slot" || kind == "fn") {
			attrs["_pos0"] = tok
			pos++
		} else {
			attrs[tok] = "true"
		}
	}
	return kind, attrs, nil
}

func hasFlag(attrs map[string]string, name string) bool { return attrs[name] == "true" }

func findFileTargets(f *ast.File) ([]abi.Target, error) {
	var out []abi.Target
	seen := make(map[abi.Target]bool)
	addTargets := func(list []abi.Target) {
		for _, t := range list {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	addFromDoc := func(doc *ast.CommentGroup) error {
		line, ok := extractDirective(doc)
		if !ok {
			return nil
		}
		_, attrs, err := parseDirective(line)
		if err != nil {
			return err
		}
		tlist, ok := attrs["targets"]
		if !ok {
			addTargets(abi.AllTargets)
			return nil
		}
		parsed, err := abi.ParseTargetList(tlist)
		if err != nil {
			return err
		}
		addTargets(parsed)
		return nil
	}

	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || (gd.Tok != token.TYPE && gd.Tok != token.VAR) {
			continue
		}
		if _, hasBlockDir := extractDirective(gd.Doc); hasBlockDir {
			if err := addFromDoc(gd.Doc); err != nil {
				return nil, err
			}
			continue
		}
		for _, sp := range gd.Specs {
			switch s := sp.(type) {
			case *ast.TypeSpec:
				if err := addFromDoc(s.Doc); err != nil {
					return nil, err
				}
			case *ast.ValueSpec:
				if err := addFromDoc(s.Doc); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

func targetInList(t abi.Target, list string) bool {
	want := t.String()
	for part := range strings.SplitSeq(list, ",") {
		if strings.TrimSpace(part) == want {
			return true
		}
	}
	return false
}

func flattenFieldTypes(fl *ast.FieldList) []ast.Expr {
	if fl == nil {
		return nil
	}
	var out []ast.Expr
	for _, f := range fl.List {
		n := max(len(f.Names), 1)
		for range n {
			out = append(out, f.Type)
		}
	}
	return out
}

func exprString(fset *token.FileSet, e ast.Expr) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, fset, e)
	return buf.String()
}

func collectFileImports(f *ast.File, info *types.Info) map[string]ImportSpec {
	m := make(map[string]ImportSpec, len(f.Imports))
	for _, im := range f.Imports {
		p := strings.Trim(im.Path.Value, `"`)
		var alias string
		localName := filepath.Base(p)
		if im.Name != nil {
			if im.Name.Name == "_" || im.Name.Name == "." {
				continue
			}
			alias = im.Name.Name
			localName = alias
		} else if info != nil {
			if pkgName, ok := info.Implicits[im].(*types.PkgName); ok && pkgName.Name() != "" {
				localName = pkgName.Name()
			}
		}
		m[localName] = ImportSpec{Alias: alias, Path: p}
	}
	return m
}

func exprRootDeclared(expr string, _ abi.Target, tpkg *types.Package, fileImports map[string]ImportSpec) bool {
	if tpkg == nil {
		return true
	}
	e, err := parser.ParseExpr(expr)
	if err != nil {
		return true
	}
	for {
		switch x := e.(type) {
		case *ast.Ident:
			if tpkg.Scope().Lookup(x.Name) != nil {
				return true
			}
			_, ok := fileImports[x.Name]
			return ok
		case *ast.SelectorExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.StarExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		default:
			return true
		}
	}
}

func recordNeededImports(e ast.Expr, fileImports map[string]ImportSpec, needed map[string]ImportSpec) {
	ast.Inspect(e, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if im, ok := fileImports[id.Name]; ok {
			needed[im.Path] = im
		}
		return true
	})
}
