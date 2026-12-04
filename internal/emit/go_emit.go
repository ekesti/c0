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

func dedupCallFrames(calls []spec.CallSpec, rb regBankPlan) ([]callFrame, []int) {
	var frames []callFrame
	byKey := make(map[string]int, len(calls))
	ids := make([]int, len(calls))
	for i, c := range calls {
		if rb.callKind[i] != regBankNone {
			ids[i] = -1
			continue
		}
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

func emitGoBody(pkg *spec.Package, callPlans []*abi.CallPlan, callStubIDs []int, numStubs int, rb regBankPlan) ([]byte, []byte, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "package %s\n\n", pkg.Name)

	// Collect imports required by generated code.
	imports := map[string]string{} // path -> alias
	for _, im := range pkg.Imports {
		imports[im.Path] = im.Alias
	}

	frames, callFrameIDs := dedupCallFrames(pkg.Calls, rb)

	hasCalls := len(pkg.Calls) > 0
	var (
		hasCustomPool   bool
		hasObjCSelInit  bool
		hasVarAssign    bool
		hasWinSyscallCB bool
		hasWinFloatCB   bool
		hasWinPtrCB     bool
		hasUnixCB       bool
		hasWinGeneralCB bool
	)
	for _, fr := range frames {
		if fr.needsPool {
			hasCustomPool = true
		}
	}
	for _, c := range pkg.Calls {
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

	if hasCalls {
		imports["github.com/ekesti/c0/rt"] = "c0rt"
	}
	if len(frames) > 0 || hasUnixCB || hasWinGeneralCB {
		imports["structs"] = ""
	}
	if rb.hasKeepAlive || hasWinPtrCB {
		imports["unsafe"] = ""
	}
	if hasCustomPool || hasWinSyscallCB {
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
	if hasWinFloatCB || rb.hasFloat {
		imports["math"] = ""
	}
	if rb.hasKeepAlive {
		imports["runtime"] = ""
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

	// Collect Darwin ObjC stret accessors so darwin/amd64 and darwin/arm64 share one main Go file.
	var stretBuf bytes.Buffer
	stretByKey := make(map[string]string)
	callFnExprs := make([]string, len(pkg.Calls))
	for i, c := range pkg.Calls {
		if c.Conv == abi.ConvCOM || c.ExplicitFn {
			continue
		}
		if c.Conv == abi.ConvObjC && pkg.Target.IsDarwin() && c.Result.ABI.Size > 16 {
			if pkg.Target == abi.DarwinAMD64 && c.FnStretExpr == "" {
				attr := "msgSendStret"
				if c.ObjCSuper {
					attr = "msgSendSuperStret"
				}
				return nil, nil, fmt.Errorf("objc method %s returns >16B struct (%s) on darwin/amd64: requires %s=<expr> on //c0:objc", c.Name, c.Result.GoType, attr)
			}
			key := c.FnExpr + "\x00" + c.FnStretExpr
			fnName, ok := stretByKey[key]
			if !ok {
				fnName = fmt.Sprintf("_c0_stret%d", len(stretByKey))
				stretByKey[key] = fnName
				expr := c.FnExpr
				if pkg.Target == abi.DarwinAMD64 {
					expr = c.FnStretExpr
				}
				fmt.Fprintf(&stretBuf, "func %s() uintptr { return uintptr(%s) }\n", fnName, expr)
			}
			callFnExprs[i] = fnName + "()"
			continue
		}
		callFnExprs[i] = fmt.Sprintf("uintptr(%s)", c.FnExpr)
	}

	// Emit custom ABI0 stub table, compact frame structs, and custom reenter pools.
	if numStubs > 0 {
		fmt.Fprintf(&b, "var _c0_s [%d]uintptr\n\n", numStubs)
	}
	for _, fr := range frames {
		emitCompactFrameStruct(&b, fr)
	}
	if len(frames) > 0 {
		b.WriteByte('\n')
	}
	if hasCustomPool {
		b.WriteString("var (\n")
		for _, fr := range frames {
			if fr.needsPool {
				fmt.Fprintf(&b, "\t_c0_p%d = sync.Pool{New: func() any { return new(_c0_f%d) }}\n", fr.id, fr.id)
			}
		}
		b.WriteString(")\n\n")
	}

	// Emit ObjC selector cache variables and unified init() (selectors + inline var bindings).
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
		for i, c := range pkg.Calls {
			if c.AssignVar {
				emitCallWrapper(&b, c, rb.callKind[i], callFrameIDs[i], callStubIDs[i], callFnExprs[i], true)
			}
		}
		b.WriteString("}\n\n")
	}

	// Emit top-level Go->C/ObjC/COM call wrappers for interface declarations.
	for i, c := range pkg.Calls {
		if !c.AssignVar {
			emitCallWrapper(&b, c, rb.callKind[i], callFrameIDs[i], callStubIDs[i], callFnExprs[i], false)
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
		fmt.Fprintf(&b, "var _c0_leaf_%s_abi0 uintptr\nfunc %sAddr() uintptr { return _c0_leaf_%s_abi0 }\n\n", lg.Name, lg.Name, lg.Name)
	}
	for _, ln := range pkg.LeafNoops {
		fmt.Fprintf(&b, "var _c0_noop_%s_abi0 uintptr\nfunc %sAddr() uintptr { return _c0_noop_%s_abi0 }\n\n", ln.Name, ln.Name, ln.Name)
	}

	return b.Bytes(), stretBuf.Bytes(), nil
}

func emitCompactFrameStruct(b *bytes.Buffer, fr callFrame) {
	type field struct{ name, typ string }
	fields := make([]field, 0, len(fr.params)+3)
	fields = append(fields, field{"fn", "uintptr"})
	for i, t := range fr.params {
		fields = append(fields, field{fmt.Sprintf("a%d", i), t})
	}
	if fr.retType != "" {
		fields = append(fields, field{"ret", fr.retType})
	}
	if fr.hasErrno {
		fields = append(fields, field{"errno", "uintptr"})
	}

	fmt.Fprintf(b, "type _c0_f%d struct { _ structs.HostLayout", fr.id)
	for i := 0; i < len(fields); {
		j := i + 1
		for j < len(fields) && fields[j].typ == fields[i].typ {
			j++
		}
		b.WriteString("; ")
		for k := i; k < j; k++ {
			if k > i {
				b.WriteString(", ")
			}
			b.WriteString(fields[k].name)
		}
		b.WriteByte(' ')
		b.WriteString(fields[i].typ)
		i = j
	}
	b.WriteString(" }\n")
}

func emitCallWrapper(b *bytes.Buffer, c spec.CallSpec, rk regBankKind, frameID, stubID int, fnExpr string, assignInInit bool) {
	// Direct alias when an explicit-fn var matches c0rt.GP<N> / c0rt.ReenterGP<N> exactly.
	if assignInInit && c.ExplicitFn && rk == regBankGP && isExactUintptrSig(c) {
		prefix := "c0rt.ReenterGP"
		if c.NoReenter {
			prefix = "c0rt.GP"
		}
		fmt.Fprintf(b, "\t%s = %s%d\n", c.Name, prefix, len(c.Params))
		return
	}

	if assignInInit {
		fmt.Fprintf(b, "\t%s = func(", c.Name)
	} else {
		fmt.Fprintf(b, "func %s(", c.Name)
	}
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

	// Build fn field expression and ordered ABI argument expressions.
	var fnVal string
	switch {
	case c.Conv == abi.ConvCOM:
		fnVal = fmt.Sprintf("%d", c.COMSlot*8)
	case c.ExplicitFn:
		fnVal = c.GoParams[0].Name
	default:
		fnVal = fnExpr
	}
	argExprs := make([]string, len(c.Params))
	switch {
	case c.Conv == abi.ConvC && c.ExplicitFn:
		for i := range c.Params {
			argExprs[i] = c.GoParams[i+1].Name
		}
	case c.Conv == abi.ConvObjC && (c.ObjCSel != "" || c.ObjCSelVar != ""):
		argExprs[0] = c.GoParams[0].Name
		if c.ObjCSelVar != "" {
			argExprs[1] = fmt.Sprintf("uintptr(%s)", c.ObjCSelVar)
		} else {
			argExprs[1] = fmt.Sprintf("_c0_sel_%s", c.Name)
		}
		for i := 1; i < len(c.GoParams); i++ {
			argExprs[i+1] = c.GoParams[i].Name
		}
	default:
		for i := range c.Params {
			argExprs[i] = c.GoParams[i].Name
		}
	}

	var stmts []string
	switch rk {
	case regBankGP, regBankCOMGP:
		vals := make([]string, 0, len(c.Params)+1)
		vals = append(vals, fnVal)
		var keepAlives []string
		for i, p := range c.Params {
			v, ka := scalarToUintptrExpr(argExprs[i], p)
			vals = append(vals, v)
			if ka != "" {
				keepAlives = append(keepAlives, ka)
			}
		}
		fnName := "c0rt.ReenterGP"
		if rk == regBankCOMGP {
			fnName = "c0rt.ReenterCOMGP"
		}
		if c.NoReenter {
			if rk == regBankCOMGP {
				fnName = "c0rt.COMGP"
			} else {
				fnName = "c0rt.GP"
			}
		}
		callExpr := fmt.Sprintf("%s%d(%s)", fnName, len(c.Params), strings.Join(vals, ", "))
		if len(keepAlives) > 0 {
			if !c.Result.ABI.IsVoid() {
				stmts = append(stmts, "r := "+callExpr)
			} else {
				stmts = append(stmts, callExpr)
			}
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
			if !c.Result.ABI.IsVoid() {
				stmts = append(stmts, "return "+regRetExpr("r", rk, c.Result))
			}
		} else if !c.Result.ABI.IsVoid() {
			stmts = append(stmts, "return "+regRetExpr(callExpr, rk, c.Result))
		} else {
			stmts = append(stmts, callExpr)
		}

	case regBankGPFP:
		var gpVals, fpVals, keepAlives []string
		for i, p := range c.Params {
			if p.ABI.IsFloat() {
				fpVals = append(fpVals, floatToUint64Expr(argExprs[i], p))
			} else {
				v, ka := scalarToUintptrExpr(argExprs[i], p)
				gpVals = append(gpVals, v)
				if ka != "" {
					keepAlives = append(keepAlives, ka)
				}
			}
		}
		fnName := "c0rt.ReenterGPFP"
		if c.NoReenter {
			fnName = "c0rt.GPFP"
		}
		callExpr := fmt.Sprintf("%s(%s, [6]uintptr{%s}, [8]uint64{%s})", fnName, fnVal, strings.Join(gpVals, ", "), strings.Join(fpVals, ", "))
		switch {
		case c.Result.ABI.IsVoid():
			stmts = append(stmts, callExpr)
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
		case c.Result.ABI.IsFloat():
			stmts = append(stmts, "_, fr := "+callExpr)
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
			stmts = append(stmts, "return "+regRetExpr("fr", rk, c.Result))
		default:
			stmts = append(stmts, "gr, _ := "+callExpr)
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
			stmts = append(stmts, "return "+regRetExpr("gr", rk, c.Result))
		}

	default:
		abi0 := fmt.Sprintf("_c0_s[%d]", stubID)
		fields := make([]string, 0, len(c.Params)+2)
		fields = append(fields, "fn: "+fnVal)
		for i, expr := range argExprs {
			fields = append(fields, fmt.Sprintf("a%d: %s", i, expr))
		}
		if c.CaptureErrno && c.ErrnoFnExpr != "" {
			fields = append(fields, fmt.Sprintf("errno: uintptr(%s)", c.ErrnoFnExpr))
		}
		lit := fmt.Sprintf("_c0_f%d{%s}", frameID, strings.Join(fields, ", "))
		var callExpr string
		if c.NoReenter {
			callExpr = fmt.Sprintf("c0rt.Call(%s, %s)", abi0, lit)
		} else {
			callExpr = fmt.Sprintf("c0rt.Reenter(&_c0_p%d, %s, %s)", frameID, abi0, lit)
		}
		switch {
		case !c.Result.ABI.IsVoid() && c.CaptureErrno:
			stmts = append(stmts, "r := "+callExpr, "return r.ret, r.errno")
		case !c.Result.ABI.IsVoid():
			stmts = append(stmts, "return "+callExpr+".ret")
		case c.CaptureErrno:
			stmts = append(stmts, "return "+callExpr+".errno")
		default:
			stmts = append(stmts, callExpr)
		}
	}

	fmt.Fprintf(b, " { %s }\n", strings.Join(stmts, "; "))
	if !assignInInit {
		b.WriteByte('\n')
	}
}

func isExactUintptrSig(c spec.CallSpec) bool {
	if c.Result.GoType != "uintptr" {
		return false
	}
	for _, p := range c.GoParams {
		if p.GoType != "uintptr" {
			return false
		}
	}
	return true
}

func scalarToUintptrExpr(expr string, p spec.Param) (val, keepAlive string) {
	switch p.ABI.Kind {
	case abi.Bool:
		if p.GoType == "bool" {
			return fmt.Sprintf("c0rt.Bool(%s)", expr), ""
		}
		return fmt.Sprintf("c0rt.Bool(bool(%s))", expr), ""
	case abi.Int8, abi.Int16:
		return fmt.Sprintf("uintptr(int64(%s))", expr), ""
	case abi.Pointer:
		if p.GoType == "unsafe.Pointer" {
			return fmt.Sprintf("uintptr(%s)", expr), expr
		}
		return fmt.Sprintf("uintptr(unsafe.Pointer(%s))", expr), expr
	default:
		if p.GoType == "uintptr" {
			return expr, ""
		}
		return fmt.Sprintf("uintptr(%s)", expr), ""
	}
}

func floatToUint64Expr(expr string, p spec.Param) string {
	switch p.ABI.Kind {
	case abi.Float32:
		if p.GoType == "float32" {
			return fmt.Sprintf("uint64(math.Float32bits(%s))", expr)
		}
		return fmt.Sprintf("uint64(math.Float32bits(float32(%s)))", expr)
	default:
		if p.GoType == "float64" {
			return fmt.Sprintf("math.Float64bits(%s)", expr)
		}
		return fmt.Sprintf("math.Float64bits(float64(%s))", expr)
	}
}

func regRetExpr(expr string, rk regBankKind, r spec.Result) string {
	if rk == regBankNone {
		return expr
	}
	switch r.ABI.Kind {
	case abi.Bool:
		if r.GoType == "bool" {
			return expr + " != 0"
		}
		return fmt.Sprintf("%s(%s != 0)", r.GoType, expr)
	case abi.Float32:
		v := fmt.Sprintf("math.Float32frombits(uint32(%s))", expr)
		if r.GoType == "float32" {
			return v
		}
		return fmt.Sprintf("%s(%s)", r.GoType, v)
	case abi.Float64:
		v := fmt.Sprintf("math.Float64frombits(%s)", expr)
		if r.GoType == "float64" {
			return v
		}
		return fmt.Sprintf("%s(%s)", r.GoType, v)
	default:
		if r.GoType == "uintptr" {
			return expr
		}
		return fmt.Sprintf("%s(%s)", r.GoType, expr)
	}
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
