package spec

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/importer"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ekesti/c0/internal/abi"
)

// DiscoverTargets inspects a package directory for //c0: directives and returns
// the set of supported abi.Targets that match their files' //go:build constraints
// (or explicit targets=... attributes).
func DiscoverTargets(dir string) ([]abi.Target, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	seen := make(map[abi.Target]bool)
	var out []abi.Target

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || isGeneratedC0File(name) {
			continue
		}
		path := filepath.Join(dir, name)
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !bytes.Contains(src, []byte("//c0:")) {
			continue
		}
		expr, err := parseBuildConstraint(src)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		explicitTargets, err := findExplicitTargets(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		candidates := abi.AllTargets
		if len(explicitTargets) > 0 {
			candidates = explicitTargets
		}
		for _, t := range candidates {
			if expr != nil && !matchesTarget(expr, t) {
				continue
			}
			if !matchesFilenameTarget(name, t) {
				continue
			}
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// ParsePackage parses and type-checks all c0 declarations in dir for target.
func ParsePackage(dir string, target abi.Target) (*Package, error) {
	if err := target.Validate(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	var (
		files     []*ast.File
		fileNames []string
		pkgName   string
	)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || isGeneratedC0File(name) {
			continue
		}
		if !matchesFilenameTarget(name, target) {
			continue
		}
		fullPath := filepath.Join(dir, name)
		src, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, err
		}
		expr, err := parseBuildConstraint(src)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fullPath, err)
		}
		if expr != nil && !matchesTarget(expr, target) {
			continue
		}
		f, err := parser.ParseFile(fset, fullPath, src, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", fullPath, err)
		}
		if pkgName == "" {
			pkgName = f.Name.Name
		}
		files = append(files, f)
		fileNames = append(fileNames, name)
	}
	if len(files) == 0 {
		return &Package{Dir: dir, Target: target}, nil
	}

	imp := newSourceImporter(dir, target)
	sizes := types.SizesFor("gc", target.Arch)
	conf := types.Config{
		Importer:         imp,
		Sizes:            sizes,
		IgnoreFuncBodies: true,
		Error:            func(error) {}, // Tolerate unrelated missing generated symbols; validate c0 decls strictly below.
	}
	info := &types.Info{
		Types: make(map[ast.Expr]types.TypeAndValue),
		Defs:  make(map[*ast.Ident]types.Object),
	}
	tpkg, _ := conf.Check(pkgName, fset, files, info)

	p := &Package{
		Name:   pkgName,
		Dir:    dir,
		Target: target,
	}
	neededImports := make(map[string]ImportSpec)

	for fi, f := range files {
		fileImports := collectFileImports(f)
		hasDirectives := false
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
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
				hasDirectives = true
				kind, attrs, err := parseDirective(dirLine)
				if err != nil {
					return nil, fmt.Errorf("%s:%s: %w", fileNames[fi], ts.Name.Name, err)
				}
				if tlist, ok := attrs["targets"]; ok && !targetInList(target, tlist) {
					continue
				}

				switch kind {
				case "c", "objc", "com":
					if err := parseInterfaceDecl(p, fset, tpkg, sizes, ts, kind, attrs, fileImports, neededImports); err != nil {
						return nil, fmt.Errorf("%s:%s: %w", fileNames[fi], ts.Name.Name, err)
					}
				case "callback":
					if err := parseCallbackDecl(p, fset, tpkg, sizes, ts, attrs, fileImports, neededImports); err != nil {
						return nil, fmt.Errorf("%s:%s: %w", fileNames[fi], ts.Name.Name, err)
					}
				case "leaf_getter":
					if err := parseLeafGetterDecl(p, fset, tpkg, sizes, ts, attrs, fileImports, neededImports); err != nil {
						return nil, fmt.Errorf("%s:%s: %w", fileNames[fi], ts.Name.Name, err)
					}
				case "leaf_noop":
					p.LeafNoops = append(p.LeafNoops, LeafNoopSpec{Name: ts.Name.Name})
				case "layout":
					if err := parseLayoutDecl(p, tpkg, sizes, ts); err != nil {
						return nil, fmt.Errorf("%s:%s: %w", fileNames[fi], ts.Name.Name, err)
					}
				default:
					return nil, fmt.Errorf("%s:%s: unknown directive //c0:%s", fileNames[fi], ts.Name.Name, kind)
				}
			}
		}
		if hasDirectives && p.SourceFile == "" {
			p.SourceFile = strings.TrimSuffix(fileNames[fi], ".go")
		}
	}

	for _, im := range neededImports {
		p.Imports = append(p.Imports, im)
	}
	sort.Slice(p.Imports, func(i, j int) bool { return p.Imports[i].Path < p.Imports[j].Path })
	return p, nil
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
	var conv abi.CallConv
	switch kind {
	case "c":
		conv = abi.ConvC
	case "objc":
		conv = abi.ConvObjC
		if !p.Target.IsDarwin() {
			return fmt.Errorf("//c0:objc is only valid on darwin targets (got %s)", p.Target)
		}
	case "com":
		conv = abi.ConvCOM
	}

	defaultNoReenter := hasFlag(attrs, "noreenter")
	defaultErrno := hasFlag(attrs, "errno") || attrs["errno"] != ""
	defaultErrnoFn := ""
	if v := attrs["errno"]; v != "" && v != "true" {
		defaultErrnoFn = v
	}
	msgSendExpr := attrs["msgSend"]
	msgSendStretExpr := attrs["msgSendStret"]
	msgSendSuperExpr := attrs["msgSendSuper"]
	msgSendSuperStretExpr := attrs["msgSendSuperStret"]
	if conv == abi.ConvObjC && msgSendExpr == "" {
		return fmt.Errorf("//c0:objc requires msgSend=<expr>")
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

		mAttrs := map[string]string{}
		if line, ok := extractDirective(field.Doc); ok {
			mk, ma, err := parseDirective(line)
			if err != nil {
				return fmt.Errorf("method %s: %w", mName, err)
			}
			// Allow shorthand method directives:
			//   //c0:sel setViewport: [super] [noreenter]
			//   //c0:slot 13 [noreenter]
			//   //c0:fn symAddr [noreenter] [errno]
			switch mk {
			case "sel":
				if v, ok := ma["_pos0"]; ok {
					ma["sel"] = v
				}
			case "slot":
				if v, ok := ma["_pos0"]; ok {
					ma["slot"] = v
				}
			case "fn":
				if v, ok := ma["_pos0"]; ok {
					ma["fn"] = v
				}
			case "opt":
				// general attribute overrides only
			default:
				return fmt.Errorf("method %s: unsupported method directive //c0:%s", mName, mk)
			}
			mAttrs = ma
		}

		noReenter := defaultNoReenter
		if hasFlag(mAttrs, "noreenter") {
			noReenter = true
		}
		if hasFlag(mAttrs, "reenter") {
			noReenter = false
		}
		captureErrno := defaultErrno || hasFlag(mAttrs, "errno") || mAttrs["errno"] != ""
		errnoFn := defaultErrnoFn
		if v := mAttrs["errno"]; v != "" && v != "true" {
			errnoFn = v
		}
		if captureErrno && !p.Target.IsWindows() && errnoFn == "" {
			return fmt.Errorf("method %s: errno on %s requires errno=<errnoLocationFnExpr> (e.g. dlsym __errno_location or __error)", mName, p.Target)
		}

		goParams, err := extractParams(fset, ft.Params, sig.Params(), sizes, fileImports, neededImports)
		if err != nil {
			return fmt.Errorf("method %s: %w", mName, err)
		}
		res, err := extractResult(fset, ft.Results, sig.Results(), sizes, fileImports, neededImports)
		if err != nil {
			return fmt.Errorf("method %s: %w", mName, err)
		}

		cs := CallSpec{
			Name:         mName,
			Conv:         conv,
			NoReenter:    noReenter,
			CaptureErrno: captureErrno,
			ErrnoFnExpr:  errnoFn,
			COMSlot:      -1,
			GoParams:     goParams,
			Result:       res,
		}

		switch conv {
		case abi.ConvC:
			if fnExpr := mAttrs["fn"]; fnExpr != "" {
				cs.FnExpr = fnExpr
				cs.Params = goParams
			} else {
				// First Go parameter is the explicit function pointer (`fn uintptr`).
				if len(goParams) == 0 || goParams[0].ABI.Kind != abi.Uintptr {
					return fmt.Errorf("method %s: //c0:c method without //c0:fn must take uintptr function pointer as first parameter", mName)
				}
				cs.ExplicitFn = true
				cs.Params = goParams[1:]
			}

		case abi.ConvObjC:
			cs.ObjCSuper = hasFlag(mAttrs, "super")
			if cs.ObjCSuper {
				if msgSendSuperExpr == "" {
					return fmt.Errorf("method %s: super requires msgSendSuper=<expr> on //c0:objc", mName)
				}
				cs.FnExpr = msgSendSuperExpr
				cs.FnStretExpr = msgSendSuperStretExpr
			} else {
				cs.FnExpr = msgSendExpr
				cs.FnStretExpr = msgSendStretExpr
			}
			selName := mAttrs["sel"]
			selVar := mAttrs["selVar"]
			if selName != "" || selVar != "" {
				if len(goParams) < 1 {
					return fmt.Errorf("method %s: //c0:objc method requires receiver parameter", mName)
				}
				cs.ObjCSel = selName
				cs.ObjCSelVar = selVar
				// ABI params are (receiver, hidden SEL, rest...)
				abiParams := make([]Param, 0, len(goParams)+1)
				abiParams = append(abiParams, goParams[0])
				abiParams = append(abiParams, Param{Name: "_sel", GoType: "uintptr", ABI: abi.UintptrType()})
				abiParams = append(abiParams, goParams[1:]...)
				cs.Params = abiParams
			} else {
				// Explicit selector passed as parameter 1 by the caller.
				if len(goParams) < 2 {
					return fmt.Errorf("method %s: //c0:objc method without //c0:sel requires (receiver, sel, ...) parameters", mName)
				}
				cs.Params = goParams
			}

		case abi.ConvCOM:
			slotStr := mAttrs["slot"]
			if slotStr == "" {
				return fmt.Errorf("method %s: //c0:com method requires //c0:slot <N>", mName)
			}
			slot, err := strconv.Atoi(slotStr)
			if err != nil || slot < 0 {
				return fmt.Errorf("method %s: invalid COM slot %q", mName, slotStr)
			}
			if len(goParams) < 1 || !goParams[0].ABI.IsInteger() || goParams[0].ABI.Size != 8 {
				return fmt.Errorf("method %s: //c0:com method first parameter must be 64-bit self/this pointer", mName)
			}
			cs.COMSlot = slot
			cs.Params = goParams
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

	obj := tpkg.Scope().Lookup(ts.Name.Name)
	if obj == nil {
		return fmt.Errorf("type %s not found", ts.Name.Name)
	}
	sig, ok := obj.Type().Underlying().(*types.Signature)
	if !ok {
		return fmt.Errorf("type %s is not a function signature", ts.Name.Name)
	}
	params, err := extractParams(fset, ft.Params, sig.Params(), sizes, fileImports, neededImports)
	if err != nil {
		return err
	}
	res, err := extractResult(fset, ft.Results, sig.Results(), sizes, fileImports, neededImports)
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
	if fieldName == "" && indexStr == "" {
		return fmt.Errorf("//c0:leaf_getter requires field=<FieldName> or index=<N>")
	}
	if fieldName != "" && indexStr != "" {
		return fmt.Errorf("//c0:leaf_getter cannot specify both field and index")
	}
	obj := tpkg.Scope().Lookup(ts.Name.Name)
	if obj == nil {
		return fmt.Errorf("type %s not found", ts.Name.Name)
	}
	sig, ok := obj.Type().Underlying().(*types.Signature)
	if !ok {
		return fmt.Errorf("type %s is not a func signature", ts.Name.Name)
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

	res, err := extractResult(fset, ft.Results, sig.Results(), sizes, fileImports, neededImports)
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

func parseLayoutDecl(p *Package, tpkg *types.Package, sizes types.Sizes, ts *ast.TypeSpec) error {
	obj := tpkg.Scope().Lookup(ts.Name.Name)
	if obj == nil {
		return fmt.Errorf("type %s not found", ts.Name.Name)
	}
	at, err := toABIType(obj.Type(), sizes)
	if err != nil {
		return err
	}
	p.Layouts = append(p.Layouts, LayoutSpec{
		GoType: ts.Name.Name,
		ABI:    at,
	})
	return nil
}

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
		params[i] = Param{
			Name:   name,
			GoType: exprString(fset, astTypes[i]),
			ABI:    at,
		}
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
	astTypes := flattenFieldTypes(astList)
	at, err := toABIType(tuple.At(0).Type(), sizes)
	if err != nil {
		return Result{}, fmt.Errorf("result: %w", err)
	}
	recordNeededImports(astTypes[0], fileImports, neededImports)
	return Result{
		GoType: exprString(fset, astTypes[0]),
		ABI:    at,
	}, nil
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
		var fields []abi.Field
		rawVars := make([]*types.Var, u.NumFields())
		for i := range u.NumFields() {
			rawVars[i] = u.Field(i)
		}
		offs := sizes.Offsetsof(rawVars)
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
			fields = append(fields, abi.Field{
				Name:   f.Name(),
				Type:   ft,
				Offset: offs[i],
			})
		}
		st := &abi.Type{
			Kind:   abi.Struct,
			Name:   t.String(),
			Size:   sizes.Sizeof(u),
			Align:  sizes.Alignof(u),
			Fields: fields,
		}
		return st, nil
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

// --- Directive parsing ---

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
		} else {
			if pos == 0 && (kind == "sel" || kind == "slot" || kind == "fn") {
				attrs["_pos0"] = tok
				pos++
			} else {
				attrs[tok] = "true"
			}
		}
	}
	return kind, attrs, nil
}

func hasFlag(attrs map[string]string, name string) bool {
	return attrs[name] == "true"
}

func findExplicitTargets(f *ast.File) ([]abi.Target, error) {
	var out []abi.Target
	seen := make(map[abi.Target]bool)
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, sp := range gd.Specs {
			ts, ok := sp.(*ast.TypeSpec)
			if !ok {
				continue
			}
			doc := ts.Doc
			if doc == nil && len(gd.Specs) == 1 {
				doc = gd.Doc
			}
			line, ok := extractDirective(doc)
			if !ok {
				continue
			}
			_, attrs, err := parseDirective(line)
			if err != nil {
				return nil, err
			}
			tlist, ok := attrs["targets"]
			if !ok {
				continue
			}
			for part := range strings.SplitSeq(tlist, ",") {
				osName, archName, ok := strings.Cut(strings.TrimSpace(part), "/")
				if !ok {
					return nil, fmt.Errorf("invalid target %q (want os/arch)", part)
				}
				t := abi.Target{OS: osName, Arch: archName}
				if err := t.Validate(); err != nil {
					return nil, err
				}
				if !seen[t] {
					seen[t] = true
					out = append(out, t)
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

// --- Build constraint & filename helpers ---

func isGeneratedC0File(name string) bool {
	return strings.Contains(name, "_c0.") || strings.Contains(name, "_c0_")
}

func parseBuildConstraint(src []byte) (constraint.Expr, error) {
	lines := bytes.Split(src, []byte("\n"))
	for _, raw := range lines {
		line := strings.TrimSpace(string(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "//go:build ") {
			return constraint.Parse(line)
		}
		if !strings.HasPrefix(line, "//") {
			break
		}
	}
	return nil, nil
}

func matchesTarget(expr constraint.Expr, t abi.Target) bool {
	return expr.Eval(func(tag string) bool {
		switch tag {
		case t.OS, t.Arch, "gc":
			return true
		case "unix":
			return t.OS == "linux" || t.OS == "darwin"
		case "cgo":
			return false
		default:
			if strings.HasPrefix(tag, "go1.") {
				return true
			}
			return false
		}
	})
}

func matchesFilenameTarget(name string, t abi.Target) bool {
	base := strings.TrimSuffix(name, ".go")
	parts := strings.Split(base, "_")
	if len(parts) < 2 {
		return true
	}
	knownOS := map[string]bool{"linux": true, "darwin": true, "windows": true, "freebsd": true, "netbsd": true, "android": true, "ios": true, "js": true, "wasip1": true}
	knownArch := map[string]bool{"amd64": true, "arm64": true, "386": true, "arm": true, "riscv64": true, "ppc64le": true, "s390x": true, "loong64": true, "wasm": true}

	last := parts[len(parts)-1]
	if knownArch[last] {
		if last != t.Arch {
			return false
		}
		if len(parts) >= 3 && knownOS[parts[len(parts)-2]] {
			return parts[len(parts)-2] == t.OS
		}
		return true
	}
	if knownOS[last] {
		return last == t.OS
	}
	return true
}

// --- AST & Import helpers ---

func flattenFieldTypes(fl *ast.FieldList) []ast.Expr {
	if fl == nil {
		return nil
	}
	var out []ast.Expr
	for _, f := range fl.List {
		n := len(f.Names)
		if n == 0 {
			n = 1
		}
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

func collectFileImports(f *ast.File) map[string]ImportSpec {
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
		}
		m[localName] = ImportSpec{Alias: alias, Path: p}
	}
	return m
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

// --- Pure-stdlib cross-target source importer ---

type sourceImporter struct {
	workDir string
	target  abi.Target
	def     types.Importer
	cache   map[string]*types.Package
}

func newSourceImporter(workDir string, target abi.Target) *sourceImporter {
	return &sourceImporter{
		workDir: workDir,
		target:  target,
		def:     importer.Default(),
		cache:   make(map[string]*types.Package),
	}
}

func (s *sourceImporter) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if pkg, ok := s.cache[path]; ok {
		return pkg, nil
	}
	// Fast path: stdlib packages that don't differ across OS/Arch (e.g. structs, sync).
	if !strings.Contains(path, ".") && path != "syscall" {
		if pkg, err := s.def.Import(path); err == nil {
			s.cache[path] = pkg
			return pkg, nil
		}
	}

	// Resolve source directory for the exact target OS/Arch via `go list`.
	cmd := exec.Command("go", "list", "-e", "-f", "{{.Dir}}", path)
	cmd.Dir = s.workDir
	cmd.Env = append(os.Environ(),
		"GOOS="+s.target.OS,
		"GOARCH="+s.target.Arch,
		"CGO_ENABLED=0",
	)
	out, err := cmd.Output()
	if err != nil {
		return s.def.Import(path)
	}
	pkgDir := strings.TrimSpace(string(out))
	if pkgDir == "" {
		return s.def.Import(path)
	}

	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var files []*ast.File
	var pkgName string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if !matchesFilenameTarget(name, s.target) {
			continue
		}
		src, err := os.ReadFile(filepath.Join(pkgDir, name))
		if err != nil {
			continue
		}
		expr, err := parseBuildConstraint(src)
		if err != nil || (expr != nil && !matchesTarget(expr, s.target)) {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(pkgDir, name), src, 0)
		if err != nil {
			continue
		}
		if pkgName == "" {
			pkgName = f.Name.Name
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		return types.NewPackage(path, filepath.Base(path)), nil
	}

	// Insert placeholder before recursing to guard against unexpected cycles.
	placeholder := types.NewPackage(path, pkgName)
	s.cache[path] = placeholder

	conf := types.Config{
		Importer:         s,
		Sizes:            types.SizesFor("gc", s.target.Arch),
		IgnoreFuncBodies: true,
		Error:            func(error) {},
	}
	pkg, _ := conf.Check(path, fset, files, nil)
	if pkg != nil {
		s.cache[path] = pkg
		return pkg, nil
	}
	return placeholder, nil
}
