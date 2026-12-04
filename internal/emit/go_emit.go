package emit

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/spec"
)

type callFrame struct {
	id        int
	params    []string
	retType   string
	hasErrno  bool
	needsPool bool
}

func dedupCallFrames(calls []spec.CallSpec) ([]callFrame, []int) {
	var frames []callFrame
	byKey := make(map[string]int, len(calls))
	ids := make([]int, len(calls))
	for i, c := range calls {
		var key strings.Builder
		for _, p := range c.Params {
			key.WriteString(p.GoType)
			key.WriteByte(0)
		}
		key.WriteByte(1)
		retType := ""
		if !c.Result.ABI.IsVoid() {
			retType = c.Result.GoType
			key.WriteString(retType)
		}
		if c.CaptureErrno {
			key.WriteString("\x02e")
		}
		k := key.String()
		id, ok := byKey[k]
		if !ok {
			id = len(frames)
			byKey[k] = id
			params := make([]string, len(c.Params))
			for j, p := range c.Params {
				params[j] = p.GoType
			}
			frames = append(frames, callFrame{
				id:       id,
				params:   params,
				retType:  retType,
				hasErrno: c.CaptureErrno,
			})
		}
		if !c.NoReenter {
			frames[id].needsPool = true
		}
		ids[i] = id
	}
	return frames, ids
}

func emitGoBody(pkg *spec.Package, callPlans []*abi.CallPlan, callStubIDs []int, numStubs int) ([]byte, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "package %s\n\n", pkg.Name)

	// Collect imports required by generated code.
	imports := map[string]string{} // path -> alias
	for _, im := range pkg.Imports {
		imports[im.Path] = im.Alias
	}

	hasCalls := len(pkg.Calls) > 0
	var (
		hasReenter      bool
		hasObjCSelInit  bool
		hasVarAssign    bool
		hasWinSyscallCB bool
		hasWinFloatCB   bool
		hasWinPtrCB     bool
		hasUnixCB       bool
		hasWinGeneralCB bool
	)
	for _, c := range pkg.Calls {
		if !c.NoReenter {
			hasReenter = true
		}
		if c.Conv == abi.ConvObjC && c.ObjCSel != "" && c.ObjCSelVar == "" {
			hasObjCSelInit = true
		}
		if c.AssignVar {
			hasVarAssign = true
		}
	}
	for _, cb := range pkg.Callbacks {
		if !pkg.Target.IsWindows() {
			hasUnixCB = true
			continue
		}
		if !winCallbackUsesSyscallThunk(cb) {
			hasWinGeneralCB = true
			continue
		}
		hasWinSyscallCB = true
		for _, p := range cb.Params {
			if p.ABI.IsFloat() {
				hasWinFloatCB = true
			}
			if p.ABI.Kind == abi.Pointer {
				hasWinPtrCB = true
			}
		}
		if cb.Result.ABI.IsFloat() {
			hasWinFloatCB = true
		}
		if cb.Result.ABI.Kind == abi.Pointer {
			hasWinPtrCB = true
		}
	}

	if hasCalls || hasUnixCB || hasWinGeneralCB {
		imports["structs"] = ""
	}
	if hasCalls || hasWinPtrCB {
		imports["unsafe"] = ""
	}
	if hasReenter || hasWinSyscallCB {
		imports["sync"] = ""
	}
	if hasObjCSelInit {
		imports["github.com/ebitengine/purego/objc"] = ""
	}
	if !pkg.Target.IsWindows() && (hasCalls || hasUnixCB) {
		if _, ok := imports["github.com/ebitengine/purego"]; !ok {
			imports["github.com/ebitengine/purego"] = "_"
		}
	}
	if hasWinSyscallCB {
		imports["syscall"] = ""
	}
	if hasWinFloatCB {
		imports["math"] = ""
	}

	if len(imports) > 0 {
		paths := make([]string, 0, len(imports))
		for p := range imports {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		b.WriteString("import (\n")
		for _, p := range paths {
			if alias := imports[p]; alias != "" {
				fmt.Fprintf(&b, "\t%s %q\n", alias, p)
			} else {
				fmt.Fprintf(&b, "\t%q\n", p)
			}
		}
		b.WriteString(")\n\n")
	}

	if hasCalls {
		b.WriteString("//go:linkname _c0_cgocall runtime.cgocall\n")
		b.WriteString("//go:noescape\n")
		b.WriteString("func _c0_cgocall(fn uintptr, arg unsafe.Pointer) int32\n\n")
	}
	if hasReenter {
		b.WriteString("func _c0_reenter[T any](p *sync.Pool, abi0 uintptr, v T) T {\n")
		b.WriteString("\tf := p.Get().(*T)\n")
		b.WriteString("\t*f = v\n")
		b.WriteString("\t_c0_cgocall(abi0, unsafe.Pointer(f))\n")
		b.WriteString("\tout := *f\n")
		b.WriteString("\tvar zero T\n")
		b.WriteString("\t*f = zero\n")
		b.WriteString("\tp.Put(f)\n")
		b.WriteString("\treturn out\n")
		b.WriteString("}\n\n")
	}

	// Emit deduplicated ABI0 stub pointers, frame structs, and reenter pools.
	frames, callFrameIDs := dedupCallFrames(pkg.Calls)
	if numStubs > 0 {
		b.WriteString("var (\n")
		for id := range numStubs {
			fmt.Fprintf(&b, "\t_c0_s%d_abi0 uintptr\n", id)
		}
		b.WriteString(")\n\n")
	}
	for _, fr := range frames {
		fmt.Fprintf(&b, "type _c0_f%d struct {\n\t_ structs.HostLayout\n\tfn uintptr\n", fr.id)
		for i, t := range fr.params {
			fmt.Fprintf(&b, "\ta%d %s\n", i, t)
		}
		if fr.retType != "" {
			fmt.Fprintf(&b, "\tret %s\n", fr.retType)
		}
		if fr.hasErrno {
			b.WriteString("\terrno uintptr\n")
		}
		b.WriteString("}\n\n")
	}
	if hasReenter {
		b.WriteString("var (\n")
		for _, fr := range frames {
			if fr.needsPool {
				fmt.Fprintf(&b, "\t_c0_p%d = sync.Pool{New: func() any { return new(_c0_f%d) }}\n", fr.id, fr.id)
			}
		}
		b.WriteString(")\n\n")
	}

	// Emit ObjC selector cache variables and unified init() (selectors + var bindings).
	if hasObjCSelInit {
		b.WriteString("var (\n")
		for _, c := range pkg.Calls {
			if c.Conv == abi.ConvObjC && c.ObjCSel != "" && c.ObjCSelVar == "" {
				fmt.Fprintf(&b, "\t_c0_sel_%s uintptr\n", c.Name)
			}
		}
		b.WriteString(")\n\n")
	}
	if hasObjCSelInit || hasVarAssign {
		b.WriteString("func init() {\n")
		for _, c := range pkg.Calls {
			if c.Conv == abi.ConvObjC && c.ObjCSel != "" && c.ObjCSelVar == "" {
				fmt.Fprintf(&b, "\t_c0_sel_%s = uintptr(objc.RegisterName(%q))\n", c.Name, c.ObjCSel)
			}
		}
		for _, c := range pkg.Calls {
			if c.AssignVar {
				fmt.Fprintf(&b, "\t%s = _c0_impl_%s\n", c.Name, c.Name)
			}
		}
		b.WriteString("}\n\n")
	}

	// Emit Go->C/ObjC/COM call wrappers.
	for i, c := range pkg.Calls {
		if err := emitCallGo(&b, pkg.Target, c, callPlans[i], callFrameIDs[i], callStubIDs[i]); err != nil {
			return nil, err
		}
	}

	// Emit C->Go callbacks.
	for _, cb := range pkg.Callbacks {
		if pkg.Target.IsWindows() && winCallbackUsesSyscallThunk(cb) {
			emitWinSyscallCallbackGo(&b, cb)
		} else {
			emitCgocallbackGo(&b, cb)
		}
	}

	// Emit leaf getter and leaf noop address accessors.
	for _, lg := range pkg.LeafGetters {
		fmt.Fprintf(&b, "var _c0_leaf_%s_abi0 uintptr\n\n", lg.Name)
		fmt.Fprintf(&b, "func %sAddr() uintptr { return _c0_leaf_%s_abi0 }\n\n", lg.Name, lg.Name)
	}
	for _, ln := range pkg.LeafNoops {
		fmt.Fprintf(&b, "var _c0_noop_%s_abi0 uintptr\n\n", ln.Name)
		fmt.Fprintf(&b, "func %sAddr() uintptr { return _c0_noop_%s_abi0 }\n\n", ln.Name, ln.Name)
	}

	return b.Bytes(), nil
}

func emitCallGo(b *bytes.Buffer, target abi.Target, c spec.CallSpec, plan *abi.CallPlan, frameID, stubID int) error {
	frameType := fmt.Sprintf("_c0_f%d", frameID)
	abi0Var := fmt.Sprintf("_c0_s%d_abi0", stubID)

	// Validate darwin/amd64 objc_msgSend_stret requirement for indirect (>16B) struct returns.
	fnExpr := c.FnExpr
	if c.Conv == abi.ConvObjC && target == abi.DarwinAMD64 && plan.Result.Mode == abi.RetIndirect {
		if c.FnStretExpr == "" {
			attr := "msgSendStret"
			if c.ObjCSuper {
				attr = "msgSendSuperStret"
			}
			return fmt.Errorf("objc method %s returns >16B struct (%s) on darwin/amd64: requires %s=<expr> on //c0:objc", c.Name, c.Result.GoType, attr)
		}
		fnExpr = c.FnStretExpr
	}

	// Function signature
	funcName := c.Name
	if c.AssignVar {
		funcName = "_c0_impl_" + c.Name
	}
	fmt.Fprintf(b, "func %s(", funcName)
	for i, p := range c.GoParams {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(b, "%s %s", p.Name, p.GoType)
	}
	b.WriteString(")")
	switch {
	case !c.Result.ABI.IsVoid() && c.CaptureErrno:
		fmt.Fprintf(b, " (%s, uintptr)", c.Result.GoType)
	case !c.Result.ABI.IsVoid():
		fmt.Fprintf(b, " %s", c.Result.GoType)
	case c.CaptureErrno:
		b.WriteString(" uintptr")
	}
	b.WriteString(" {\n")

	// Build compact struct literal: _c0_fN{fn: ..., a0: ..., ...}
	var fields []string
	switch {
	case c.Conv == abi.ConvCOM:
		// fn loaded from self->vtable[slot] in assembly
	case c.ExplicitFn:
		fields = append(fields, "fn: "+c.GoParams[0].Name)
	default:
		fields = append(fields, fmt.Sprintf("fn: uintptr(%s)", fnExpr))
	}
	switch {
	case c.Conv == abi.ConvC && c.ExplicitFn:
		for i := range c.Params {
			fields = append(fields, fmt.Sprintf("a%d: %s", i, c.GoParams[i+1].Name))
		}
	case c.Conv == abi.ConvObjC && (c.ObjCSel != "" || c.ObjCSelVar != ""):
		fields = append(fields, "a0: "+c.GoParams[0].Name)
		if c.ObjCSelVar != "" {
			fields = append(fields, fmt.Sprintf("a1: uintptr(%s)", c.ObjCSelVar))
		} else {
			fields = append(fields, fmt.Sprintf("a1: _c0_sel_%s", c.Name))
		}
		for i := 1; i < len(c.GoParams); i++ {
			fields = append(fields, fmt.Sprintf("a%d: %s", i+1, c.GoParams[i].Name))
		}
	default:
		for i := range c.Params {
			fields = append(fields, fmt.Sprintf("a%d: %s", i, c.GoParams[i].Name))
		}
	}
	if c.CaptureErrno && c.ErrnoFnExpr != "" {
		fields = append(fields, fmt.Sprintf("errno: uintptr(%s)", c.ErrnoFnExpr))
	}
	lit := fmt.Sprintf("%s{%s}", frameType, strings.Join(fields, ", "))

	if c.NoReenter {
		fmt.Fprintf(b, "\tf := %s\n", lit)
		fmt.Fprintf(b, "\t_c0_cgocall(%s, unsafe.Pointer(&f))\n", abi0Var)
		switch {
		case !c.Result.ABI.IsVoid() && c.CaptureErrno:
			b.WriteString("\treturn f.ret, f.errno\n")
		case !c.Result.ABI.IsVoid():
			b.WriteString("\treturn f.ret\n")
		case c.CaptureErrno:
			b.WriteString("\treturn f.errno\n")
		}
	} else {
		call := fmt.Sprintf("_c0_reenter(&_c0_p%d, %s, %s)", frameID, abi0Var, lit)
		switch {
		case !c.Result.ABI.IsVoid() && c.CaptureErrno:
			fmt.Fprintf(b, "\tr := %s\n\treturn r.ret, r.errno\n", call)
		case !c.Result.ABI.IsVoid():
			fmt.Fprintf(b, "\treturn %s.ret\n", call)
		case c.CaptureErrno:
			fmt.Fprintf(b, "\treturn %s.errno\n", call)
		default:
			fmt.Fprintf(b, "\t%s\n", call)
		}
	}
	b.WriteString("}\n\n")
	return nil
}

func emitCgocallbackGo(b *bytes.Buffer, cb spec.CallbackSpec) {
	frameType := "_c0_cbframe_" + cb.Name
	wrapFn := "_c0_cb_" + cb.Name + "_wrap"
	callVar := "_c0_cb_" + cb.Name + "_call"
	abi0Var := "_c0_cb_" + cb.Name + "_abi0"

	fmt.Fprintf(b, "type %s struct {\n", frameType)
	b.WriteString("\t_ structs.HostLayout\n")
	for i, p := range cb.Params {
		fmt.Fprintf(b, "\ta%d %s\n", i, p.GoType)
	}
	if !cb.Result.ABI.IsVoid() {
		fmt.Fprintf(b, "\tret %s\n", cb.Result.GoType)
	}
	b.WriteString("}\n\n")

	fmt.Fprintf(b, "func %s(f *%s) {\n", wrapFn, frameType)
	if !cb.Result.ABI.IsVoid() {
		fmt.Fprintf(b, "\tf.ret = %s(", cb.TargetFunc)
	} else {
		fmt.Fprintf(b, "\t%s(", cb.TargetFunc)
	}
	for i := range cb.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(b, "f.a%d", i)
	}
	b.WriteString(")\n}\n\n")

	fmt.Fprintf(b, "var %s = %s\n", callVar, wrapFn)
	fmt.Fprintf(b, "var %s uintptr\n\n", abi0Var)
	fmt.Fprintf(b, "func %sAddr() uintptr { return %s }\n\n", cb.Name, abi0Var)
}

func emitWinSyscallCallbackGo(b *bytes.Buffer, cb spec.CallbackSpec) {
	cbVar := "_c0_wincb_" + cb.Name + "_go"
	onceVar := "_c0_wincb_" + cb.Name + "_once"
	abi0Var := "_c0_cb_" + cb.Name + "_abi0"

	fmt.Fprintf(b, "var (\n\t%s uintptr\n\t%s sync.Once\n\t%s uintptr\n)\n\n", cbVar, onceVar, abi0Var)

	// Go wrapper matching syscall.NewCallback's uintptr-only calling convention.
	fmt.Fprintf(b, "func _c0_wincb_%s_wrap(", cb.Name)
	for i := range cb.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(b, "a%d uintptr", i)
	}
	b.WriteString(") uintptr {\n")

	// Invoke user target with typed conversions.
	if !cb.Result.ABI.IsVoid() {
		fmt.Fprintf(b, "\tres := %s(", cb.TargetFunc)
	} else {
		fmt.Fprintf(b, "\t%s(", cb.TargetFunc)
	}
	for i, p := range cb.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(uintptrToGoExpr(fmt.Sprintf("a%d", i), p))
	}
	b.WriteString(")\n")

	switch {
	case cb.Result.ABI.IsVoid():
		b.WriteString("\treturn 0\n")
	case cb.Result.ABI.Kind == abi.Bool:
		b.WriteString("\tif res {\n\t\treturn 1\n\t}\n\treturn 0\n")
	default:
		fmt.Fprintf(b, "\treturn %s\n", goToUintptrExpr("res", cb.Result))
	}
	b.WriteString("}\n\n")

	fmt.Fprintf(b, "func %sAddr() uintptr {\n", cb.Name)
	fmt.Fprintf(b, "\t%s.Do(func() {\n", onceVar)
	fmt.Fprintf(b, "\t\t%s = syscall.NewCallback(_c0_wincb_%s_wrap)\n", cbVar, cb.Name)
	b.WriteString("\t})\n")
	fmt.Fprintf(b, "\treturn %s\n", abi0Var)
	b.WriteString("}\n\n")
}

func uintptrToGoExpr(arg string, p spec.Param) string {
	switch p.ABI.Kind {
	case abi.Bool:
		return fmt.Sprintf("%s(%s != 0)", p.GoType, arg)
	case abi.Float32:
		return fmt.Sprintf("%s(math.Float32frombits(uint32(%s)))", p.GoType, arg)
	case abi.Float64:
		return fmt.Sprintf("%s(math.Float64frombits(uint64(%s)))", p.GoType, arg)
	case abi.Pointer:
		if p.GoType == "unsafe.Pointer" {
			return fmt.Sprintf("unsafe.Pointer(%s)", arg)
		}
		return fmt.Sprintf("(%s)(unsafe.Pointer(%s))", p.GoType, arg)
	default:
		if p.GoType == "uintptr" {
			return arg
		}
		return fmt.Sprintf("%s(%s)", p.GoType, arg)
	}
}

func goToUintptrExpr(val string, r spec.Result) string {
	switch r.ABI.Kind {
	case abi.Float32:
		return fmt.Sprintf("uintptr(math.Float32bits(float32(%s)))", val)
	case abi.Float64:
		return fmt.Sprintf("uintptr(math.Float64bits(float64(%s)))", val)
	case abi.Pointer:
		return fmt.Sprintf("uintptr(unsafe.Pointer(%s))", val)
	default:
		return fmt.Sprintf("uintptr(%s)", val)
	}
}
