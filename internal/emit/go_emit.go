package emit

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"ekesti.dev/c0/internal/abi"
	"ekesti.dev/c0/internal/spec"
)

type emitNeeds struct {
	unsafe  bool
	math    bool
	runtime bool
}

func sameGoDecls(a, b *spec.Package) bool {
	if a.Name != b.Name || len(a.Calls) != len(b.Calls) || len(a.Callbacks) != len(b.Callbacks) ||
		len(a.LeafGetters) != len(b.LeafGetters) || len(a.LeafNoops) != len(b.LeafNoops) {
		return false
	}
	for i := range a.Calls {
		ca, cb := a.Calls[i], b.Calls[i]
		if ca.Name != cb.Name || ca.AssignVar != cb.AssignVar || ca.Conv != cb.Conv ||
			ca.CaptureErrno != cb.CaptureErrno || ca.ObjCSel != cb.ObjCSel || ca.ObjCSelVar != cb.ObjCSelVar ||
			ca.FnStretMissing != cb.FnStretMissing ||
			ca.Result.GoType != cb.Result.GoType || len(ca.GoParams) != len(cb.GoParams) {
			return false
		}
		for j := range ca.GoParams {
			if ca.GoParams[j].Name != cb.GoParams[j].Name || ca.GoParams[j].GoType != cb.GoParams[j].GoType {
				return false
			}
		}
	}
	for i := range a.Callbacks {
		if a.Callbacks[i].Name != b.Callbacks[i].Name || a.Callbacks[i].TargetFunc != b.Callbacks[i].TargetFunc ||
			a.Callbacks[i].Result.GoType != b.Callbacks[i].Result.GoType || len(a.Callbacks[i].Params) != len(b.Callbacks[i].Params) {
			return false
		}
		for j := range a.Callbacks[i].Params {
			if a.Callbacks[i].Params[j].GoType != b.Callbacks[i].Params[j].GoType {
				return false
			}
		}
	}
	for i := range a.LeafGetters {
		if a.LeafGetters[i].Name != b.LeafGetters[i].Name {
			return false
		}
	}
	for i := range a.LeafNoops {
		if a.LeafNoops[i].Name != b.LeafNoops[i].Name {
			return false
		}
	}
	return true
}

func emitGoBody(pkg *spec.Package, callPlans []*abi.CallPlan) ([]byte, error) {
	return emitGoBodyGroup([]parsedTarget{{target: pkg.Target, pkg: pkg, callPlans: callPlans}})
}

func emitGoBodyGroup(group []parsedTarget) ([]byte, error) {
	pkg := group[0].pkg
	imports := map[string]string{} // path -> alias
	for _, pt := range group {
		for _, im := range pt.pkg.Imports {
			imports[im.Path] = im.Alias
		}
	}

	hasCalls := len(pkg.Calls) > 0
	var (
		hasObjCSelInit  bool
		hasVarAssign    bool
		hasWinSyscallCB bool
		hasWinFloatCB   bool
		hasWinPtrCB     bool
		hasUnixCB       bool
		hasWinGeneralCB bool
	)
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

	var body bytes.Buffer
	var needs emitNeeds

	if hasObjCSelInit {
		body.WriteString("var (\n")
		for _, c := range pkg.Calls {
			if c.Conv == abi.ConvObjC && c.ObjCSel != "" && c.ObjCSelVar == "" {
				fmt.Fprintf(&body, "\t_c0_sel_%s uintptr\n", c.Name)
			}
		}
		body.WriteString(")\n\n")
	}

	emitOneCall := func(i int, assignInInit bool) error {
		if len(group) == 1 {
			return emitCallWrapper(&body, group[0].target, group[0].pkg.Calls[i], group[0].callPlans[i], assignInInit, &needs)
		}
		return emitCallWrapperGroup(&body, group, i, assignInInit, &needs)
	}

	if hasObjCSelInit || hasVarAssign {
		body.WriteString("func init() {\n")
		for _, c := range pkg.Calls {
			if c.Conv == abi.ConvObjC && c.ObjCSel != "" && c.ObjCSelVar == "" {
				fmt.Fprintf(&body, "\t_c0_sel_%s = uintptr(objc.RegisterName(%q))\n", c.Name, c.ObjCSel)
			}
		}
		for i, c := range pkg.Calls {
			if c.AssignVar {
				if err := emitOneCall(i, true); err != nil {
					return nil, err
				}
			}
		}
		body.WriteString("}\n\n")
	}

	for i, c := range pkg.Calls {
		if !c.AssignVar {
			if err := emitOneCall(i, false); err != nil {
				return nil, err
			}
		}
	}

	for _, cb := range pkg.Callbacks {
		if pkg.Target.IsWindows() && winCallbackUsesSyscallThunk(cb) {
			emitWinSyscallCallbackGo(&body, cb)
		} else {
			emitCgocallbackGo(&body, cb)
		}
	}

	for _, lg := range pkg.LeafGetters {
		fmt.Fprintf(&body, "var _c0_leaf_%s_abi0 uintptr\nfunc %sAddr() uintptr { return _c0_leaf_%s_abi0 }\n\n", lg.Name, lg.Name, lg.Name)
	}
	for _, ln := range pkg.LeafNoops {
		fmt.Fprintf(&body, "var _c0_noop_%s_abi0 uintptr\nfunc %sAddr() uintptr { return _c0_noop_%s_abi0 }\n\n", ln.Name, ln.Name, ln.Name)
	}

	if hasCalls {
		imports["ekesti.dev/c0/rt"] = "c0rt"
	} else if hasUnixCB {
		imports["ekesti.dev/c0/rt"] = "_"
	}
	if hasUnixCB || hasWinGeneralCB {
		imports["structs"] = ""
	}
	if needs.unsafe || hasWinPtrCB {
		imports["unsafe"] = ""
	}
	if hasWinSyscallCB {
		imports["sync"] = ""
		imports["syscall"] = ""
	}
	if needs.math || hasWinFloatCB {
		imports["math"] = ""
	}
	if needs.runtime {
		imports["runtime"] = ""
	}
	if hasObjCSelInit {
		imports["github.com/ebitengine/purego/objc"] = ""
	}

	var out bytes.Buffer
	fmt.Fprintf(&out, "package %s\n\n", pkg.Name)
	if len(imports) > 0 {
		paths := make([]string, 0, len(imports))
		for p := range imports {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		out.WriteString("import (\n")
		for _, p := range paths {
			if alias := imports[p]; alias != "" {
				fmt.Fprintf(&out, "\t%s %q\n", alias, p)
			} else {
				fmt.Fprintf(&out, "\t%q\n", p)
			}
		}
		out.WriteString(")\n\n")
	}
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func emitCallWrapper(b *bytes.Buffer, target abi.Target, c spec.CallSpec, plan *abi.CallPlan, assignInInit bool, needs *emitNeeds) error {
	rk := classifyRegBank(target, c)
	if assignInInit && c.ExplicitFn && rk == regBankGP && isExactUintptrSig(c) {
		prefix := "c0rt.ReenterGP"
		if c.NoReenter {
			prefix = "c0rt.GP"
		}
		fmt.Fprintf(b, "\t%s = %s%d\n", c.Name, prefix, len(c.Params))
		return nil
	}

	fnVal, err := resolveCallFnExpr(target, c, plan)
	if err != nil {
		return err
	}
	argExprs := orderedArgExprs(c)
	writeCallHeader(b, c, assignInInit)

	if rk != regBankNone {
		emitRegBankBody(b, target, c, rk, fnVal, argExprs, assignInInit, needs)
		return nil
	}
	b.WriteString(" {\n")
	ind := "\t"
	if assignInInit {
		ind = "\t\t"
	}
	emitExecStmts(b, target, c, plan, fnVal, argExprs, ind, needs)
	if assignInInit {
		b.WriteString("\t}\n")
	} else {
		b.WriteString("}\n\n")
	}
	return nil
}

type archVariant struct {
	arches []string
	rk     regBankKind
	body   []byte
	stmts  []byte
}

func emitCallWrapperGroup(b *bytes.Buffer, group []parsedTarget, callIdx int, assignInInit bool, needs *emitNeeds) error {
	first := group[0]
	firstC := first.pkg.Calls[callIdx]

	allDirectGP := assignInInit && firstC.ExplicitFn && isExactUintptrSig(firstC)
	if allDirectGP {
		for _, pt := range group {
			if classifyRegBank(pt.target, pt.pkg.Calls[callIdx]) != regBankGP {
				allDirectGP = false
				break
			}
		}
	}
	if allDirectGP {
		prefix := "c0rt.ReenterGP"
		if firstC.NoReenter {
			prefix = "c0rt.GP"
		}
		fmt.Fprintf(b, "\t%s = %s%d\n", firstC.Name, prefix, len(firstC.Params))
		return nil
	}

	ind := "\t"
	if assignInInit {
		ind = "\t\t"
	}

	var variants []archVariant
	for _, pt := range group {
		c := pt.pkg.Calls[callIdx]
		plan := pt.callPlans[callIdx]
		rk := classifyRegBank(pt.target, c)
		fnVal, err := resolveCallFnExpr(pt.target, c, plan)
		if err != nil {
			return err
		}
		args := orderedArgExprs(c)

		var (
			oneBody  bytes.Buffer
			oneStmts bytes.Buffer
			oneNeeds emitNeeds
		)
		if rk != regBankNone {
			emitRegBankBody(&oneBody, pt.target, c, rk, fnVal, args, assignInInit, &oneNeeds)
			emitRegBankStmts(&oneStmts, pt.target, c, rk, fnVal, args, ind+"\t", &oneNeeds)
		} else {
			emitExecStmts(&oneBody, pt.target, c, plan, fnVal, args, ind, &oneNeeds)
			emitExecStmts(&oneStmts, pt.target, c, plan, fnVal, args, ind+"\t", &oneNeeds)
		}

		needs.unsafe = needs.unsafe || oneNeeds.unsafe
		needs.math = needs.math || oneNeeds.math
		needs.runtime = needs.runtime || oneNeeds.runtime

		matched := false
		for vi := range variants {
			if variants[vi].rk == rk && bytes.Equal(variants[vi].body, oneBody.Bytes()) {
				variants[vi].arches = append(variants[vi].arches, pt.target.Arch)
				matched = true
				break
			}
		}
		if !matched {
			variants = append(variants, archVariant{
				arches: []string{pt.target.Arch},
				rk:     rk,
				body:   oneBody.Bytes(),
				stmts:  oneStmts.Bytes(),
			})
		}
	}

	writeCallHeader(b, firstC, assignInInit)
	if len(variants) == 1 {
		v := variants[0]
		if v.rk != regBankNone {
			b.Write(v.body)
			return nil
		}
		b.WriteString(" {\n")
		b.Write(v.body)
		if assignInInit {
			b.WriteString("\t}\n")
		} else {
			b.WriteString("}\n\n")
		}
		return nil
	}

	// Architecture-specific lowering: Go eliminates dead runtime.GOARCH branches at compile time.
	needs.runtime = true
	b.WriteString(" {\n")
	if len(variants) == 2 && (len(variants[0].arches) == 1 || len(variants[1].arches) == 1) {
		ifIdx, elseIdx := 1, 0
		if len(variants[1].arches) != 1 {
			ifIdx, elseIdx = 0, 1
		}
		fmt.Fprintf(b, "%sif runtime.GOARCH == %q {\n", ind, variants[ifIdx].arches[0])
		b.Write(variants[ifIdx].stmts)
		fmt.Fprintf(b, "%s} else {\n", ind)
		b.Write(variants[elseIdx].stmts)
		fmt.Fprintf(b, "%s}\n", ind)
	} else {
		fmt.Fprintf(b, "%sswitch runtime.GOARCH {\n", ind)
		// Put variants[0] (typically amd64) in default: so Go sees an exhaustive return.
		for _, v := range variants[1:] {
			quoted := make([]string, len(v.arches))
			for i, a := range v.arches {
				quoted[i] = fmt.Sprintf("%q", a)
			}
			fmt.Fprintf(b, "%scase %s:\n", ind, strings.Join(quoted, ", "))
			b.Write(v.stmts)
		}
		fmt.Fprintf(b, "%sdefault:\n", ind)
		b.Write(variants[0].stmts)
		fmt.Fprintf(b, "%s}\n", ind)
	}
	if assignInInit {
		b.WriteString("\t}\n")
	} else {
		b.WriteString("}\n\n")
	}
	return nil
}

func writeCallHeader(b *bytes.Buffer, c spec.CallSpec, assignInInit bool) {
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
}

func resolveCallFnExpr(target abi.Target, c spec.CallSpec, plan *abi.CallPlan) (string, error) {
	switch {
	case c.Conv == abi.ConvCOM:
		return fmt.Sprintf("%d", c.COMSlot*8), nil
	case c.ExplicitFn:
		if c.GoParams[0].GoType != "uintptr" {
			return fmt.Sprintf("uintptr(%s)", c.GoParams[0].Name), nil
		}
		return c.GoParams[0].Name, nil
	case c.Conv == abi.ConvObjC && target.IsApple() && target.IsAMD64() && plan.Result.Mode == abi.RetIndirect:
		if c.FnStretExpr == "" {
			attr := "msgSendStret"
			if c.ObjCSuper {
				attr = "msgSendSuperStret"
			}
			return "", fmt.Errorf("objc method %s returns >16B struct (%s) on %s: requires %s=<expr> on //c0:objc", c.Name, c.Result.GoType, target, attr)
		}
		return fmt.Sprintf("uintptr(%s)", c.FnStretExpr), nil
	default:
		return fmt.Sprintf("uintptr(%s)", c.FnExpr), nil
	}
}

func orderedArgExprs(c spec.CallSpec) []string {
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
	return argExprs
}

func buildRegBankStmts(target abi.Target, c spec.CallSpec, rk regBankKind, fnVal string, argExprs []string, needs *emitNeeds) []string {
	var stmts []string
	switch rk {
	case regBankGP, regBankCOMGP:
		vals := make([]string, 0, len(c.Params)+1)
		vals = append(vals, fnVal)
		var keepAlives []string
		for i, p := range c.Params {
			v, ka := scalarToUintptrExpr(target, argExprs[i], p, false, needs)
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
			needs.runtime = true
			if !c.Result.ABI.IsVoid() {
				stmts = append(stmts, "_c0_r := "+callExpr)
			} else {
				stmts = append(stmts, callExpr)
			}
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
			if !c.Result.ABI.IsVoid() {
				stmts = append(stmts, "return "+scalarRetExpr("_c0_r", c.Result, needs))
			}
		} else if !c.Result.ABI.IsVoid() {
			stmts = append(stmts, "return "+scalarRetExpr(callExpr, c.Result, needs))
		} else {
			stmts = append(stmts, callExpr)
		}

	case regBankGPFP:
		var gpVals, fpVals, keepAlives []string
		for i, p := range c.Params {
			if p.ABI.IsFloat() {
				fpVals = append(fpVals, floatToUint64Expr(target, argExprs[i], p, true, needs))
			} else {
				v, ka := scalarToUintptrExpr(target, argExprs[i], p, true, needs)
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
		if len(keepAlives) > 0 {
			needs.runtime = true
		}
		switch {
		case c.Result.ABI.IsVoid():
			stmts = append(stmts, callExpr)
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
		case c.Result.ABI.IsFloat():
			stmts = append(stmts, "_, _c0_fr := "+callExpr)
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
			stmts = append(stmts, "return "+scalarRetExpr("_c0_fr", c.Result, needs))
		default:
			stmts = append(stmts, "_c0_gr, _ := "+callExpr)
			for _, ka := range keepAlives {
				stmts = append(stmts, fmt.Sprintf("runtime.KeepAlive(%s)", ka))
			}
			stmts = append(stmts, "return "+scalarRetExpr("_c0_gr", c.Result, needs))
		}
	}
	return stmts
}

func emitRegBankBody(b *bytes.Buffer, target abi.Target, c spec.CallSpec, rk regBankKind, fnVal string, argExprs []string, assignInInit bool, needs *emitNeeds) {
	stmts := buildRegBankStmts(target, c, rk, fnVal, argExprs, needs)
	fmt.Fprintf(b, " { %s }\n", strings.Join(stmts, "; "))
	if !assignInInit {
		b.WriteByte('\n')
	}
}

func emitRegBankStmts(b *bytes.Buffer, target abi.Target, c spec.CallSpec, rk regBankKind, fnVal string, argExprs []string, ind string, needs *emitNeeds) {
	for _, s := range buildRegBankStmts(target, c, rk, fnVal, argExprs, needs) {
		fmt.Fprintf(b, "%s%s\n", ind, s)
	}
}

func emitExecStmts(b *bytes.Buffer, target abi.Target, c spec.CallSpec, plan *abi.CallPlan, fnVal string, argExprs []string, ind string, needs *emitNeeds) {
	stackBytes := alignUp64(plan.Frame.StackArgBytes, 8)
	bufOff := stackBytes
	indirectOffs := make([]int64, len(plan.Params))
	hasIndirect := false
	for i, pl := range plan.Params {
		if pl.Mode != abi.PassIndirect {
			continue
		}
		hasIndirect = true
		bufOff = alignUp64(bufOff, max(pl.Type.Align, 8))
		indirectOffs[i] = bufOff
		bufOff += alignUp64(pl.CopySize, 8)
	}
	var sretBufOff int64
	if plan.Result.Mode == abi.RetIndirect && !c.NoReenter {
		bufOff = alignUp64(bufOff, max(plan.Result.Type.Align, 8))
		sretBufOff = bufOff
		bufOff += alignUp64(plan.Result.Type.Size, 8)
	}

	fVar := "_c0_f"
	if !c.NoReenter {
		fVar = "_c0_hf"
		fmt.Fprintf(b, "%s_c0_hf := c0rt.Acquire()\n", ind)
	}
	if plan.Result.Mode == abi.RetIndirect && c.NoReenter {
		fmt.Fprintf(b, "%svar _c0_ret %s\n", ind, c.Result.GoType)
	}
	if bufOff > 0 {
		needs.unsafe = true
		if c.NoReenter {
			fmt.Fprintf(b, "%svar _c0_buf [%d]byte; _c0_bp := unsafe.Pointer(&_c0_buf[0])\n", ind, bufOff)
		} else if bufOff <= 256 {
			fmt.Fprintf(b, "%s_c0_bp := unsafe.Pointer(&_c0_hf.Buf[0])\n", ind)
		} else {
			fmt.Fprintf(b, "%s_c0_hf.LargeBuf = make([]byte, %d); _c0_bp := unsafe.Pointer(&_c0_hf.LargeBuf[0])\n", ind, bufOff)
		}
	}

	// Collect GP/FP register values and emit buffer writes + pointer pins.
	var gpVals [8]string
	var fpVals [8]string
	var sretField string
	if plan.Result.Mode == abi.RetIndirect {
		needs.unsafe = true
		sretPtr := "unsafe.Pointer(&_c0_ret)"
		if !c.NoReenter {
			sretPtr = bufPtrExpr(sretBufOff)
		}
		sretField = sretPtr
	}

	stkOff := func(abiOff int64) int64 {
		if target.IsAMD64() && target.IsWindows() {
			return abiOff - 32
		}
		return abiOff
	}
	var keepAlives []string
	pinIdx := 0
	emitPin := func(ptrExpr string) {
		needs.unsafe = true
		if pinIdx < 8 {
			fmt.Fprintf(b, "%s_c0_hf.Pins[%d] = %s\n", ind, pinIdx, ptrExpr)
		} else {
			fmt.Fprintf(b, "%s_c0_hf.ExtraPins = append(_c0_hf.ExtraPins, %s)\n", ind, ptrExpr)
		}
		pinIdx++
	}
	for i, pl := range plan.Params {
		p := c.Params[i]
		arg := argExprs[i]

		if p.ABI.Kind == abi.Pointer {
			if c.NoReenter {
				keepAlives = append(keepAlives, arg)
			} else {
				ptrExpr := arg
				if p.GoType != "unsafe.Pointer" {
					ptrExpr = fmt.Sprintf("unsafe.Pointer(%s)", arg)
				}
				emitPin(ptrExpr)
			}
		} else if !p.ABI.IsScalar() && p.ABI.ContainsPointer() {
			if c.NoReenter {
				needs.unsafe = true
				fmt.Fprintf(b, "%s_ = c0rt.Ptr(unsafe.Pointer(&%s))\n", ind, arg)
				keepAlives = append(keepAlives, arg)
			} else {
				// Pinning &arg into the heap-resident HeapFrame forces arg (and any
				// Go pointers embedded inside it) to escape and stay live across callbacks.
				emitPin(fmt.Sprintf("unsafe.Pointer(&%s)", arg))
			}
		}

		if pl.Mode == abi.PassIndirect {
			needs.unsafe = true
			fmt.Fprintf(b, "%sc0rt.Copy(_c0_bp, %d, unsafe.Pointer(&%s), 0, %d)\n", ind, indirectOffs[i], arg, pl.CopySize)
			ptrExpr := fmt.Sprintf("uintptr(%s)", bufPtrExpr(indirectOffs[i]))
			if c.NoReenter {
				ptrExpr = fmt.Sprintf("c0rt.Ptr(%s)", bufPtrExpr(indirectOffs[i]))
			}
			if !pl.PtrDest.OnStack {
				gpVals[gpRegIdx(target, pl.PtrDest.Reg)] = ptrExpr
			} else {
				fmt.Fprintf(b, "%sc0rt.WriteU64(_c0_bp, %d, 8, uint64(%s))\n", ind, stkOff(pl.PtrDest.StackOff), ptrExpr)
			}
			continue
		}

		if pl.Type.IsScalar() {
			pc := pl.Pieces[0]
			if !pc.OnStack {
				if pc.Reg.IsFP() {
					fpVals[fpRegIdx(pc.Reg)] = floatToUint64Expr(target, arg, p, true, needs)
				} else if pl.Type.IsFloat() {
					gpVals[gpRegIdx(target, pc.Reg)] = fmt.Sprintf("uintptr(%s)", floatToUint64Expr(target, arg, p, false, needs))
				} else {
					v, _ := scalarToUintptrExpr(target, arg, p, c.NoReenter, needs)
					gpVals[gpRegIdx(target, pc.Reg)] = v
				}
			} else {
				off := stkOff(pc.StackOff)
				switch {
				case pl.Type.IsFloat():
					fmt.Fprintf(b, "%sc0rt.WriteU64(_c0_bp, %d, %d, %s)\n", ind, off, pc.Size, floatToUint64Expr(target, arg, p, false, needs))
				case target.IsAMD64() && pl.Type.IsInteger() && pc.Size < 4:
					if pl.Type.IsSignedSubWord() {
						fmt.Fprintf(b, "%sc0rt.WriteU64(_c0_bp, %d, 4, uint64(uint32(int32(%s))))\n", ind, off, arg)
					} else {
						v, _ := scalarToUintptrExpr(target, arg, p, c.NoReenter, needs)
						fmt.Fprintf(b, "%sc0rt.WriteU64(_c0_bp, %d, 4, uint64(%s))\n", ind, off, v)
					}
				case target.IsLP64D() && pc.SignExt:
					v, _ := scalarToUintptrExpr(target, arg, p, c.NoReenter, needs)
					fmt.Fprintf(b, "%sc0rt.WriteU64(_c0_bp, %d, 8, uint64(%s))\n", ind, off, v)
				default:
					v, _ := scalarToUintptrExpr(target, arg, p, c.NoReenter, needs)
					fmt.Fprintf(b, "%sc0rt.WriteU64(_c0_bp, %d, %d, uint64(%s))\n", ind, off, pc.Size, v)
				}
			}
			continue
		}

		needs.unsafe = true
		if isContiguousStackStruct(pl) {
			fmt.Fprintf(b, "%sc0rt.Copy(_c0_bp, %d, unsafe.Pointer(&%s), 0, %d)\n", ind, stkOff(pl.Pieces[0].StackOff), arg, pl.Type.Size)
			continue
		}
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				fmt.Fprintf(b, "%sc0rt.Copy(_c0_bp, %d, unsafe.Pointer(&%s), %d, %d)\n", ind, stkOff(pc.StackOff), arg, pc.Offset, pc.Size)
			} else if pc.Reg.IsFP() {
				expr := fmt.Sprintf("c0rt.ReadU64(unsafe.Pointer(&%s), %d, %d)", arg, pc.Offset, pc.Size)
				if pc.Size == 4 && target.NeedsFloat32NaNBox() {
					expr += " | 0xffffffff00000000"
				}
				fpVals[fpRegIdx(pc.Reg)] = expr
			} else {
				raw := fmt.Sprintf("c0rt.ReadU64(unsafe.Pointer(&%s), %d, %d)", arg, pc.Offset, pc.Size)
				gpVals[gpRegIdx(target, pc.Reg)] = pieceReadToUintptr(raw, pc)
			}
		}
	}

	// Build compact c0rt.Frame literal.
	fields := []string{"Fn: " + fnVal}
	var flagParts []string
	if c.Conv == abi.ConvCOM {
		flagParts = append(flagParts, "c0rt.FlagCOM")
	}
	if c.CaptureErrno {
		flagParts = append(flagParts, "c0rt.FlagErrno")
	}
	if !target.IsWindows() && target.IsAMD64() && plan.NumXMMRegs > 0 {
		flagParts = append(flagParts, fmt.Sprintf("c0rt.FlagsXMM(%d)", plan.NumXMMRegs))
	}
	if len(flagParts) > 0 {
		fields = append(fields, "Flags: "+strings.Join(flagParts, "|"))
	}
	if gpLit := formatArrayLit("[8]uintptr", gpVals[:]); gpLit != "" {
		fields = append(fields, "GP: "+gpLit)
	}
	if fpLit := formatArrayLit("[8]uint64", fpVals[:]); fpLit != "" {
		fields = append(fields, "FP: "+fpLit)
	}
	if sretField != "" {
		fields = append(fields, "SRet: "+sretField)
	}
	if stackBytes > 0 {
		fields = append(fields, "Stack: _c0_bp", fmt.Sprintf("StackSz: %d", stackBytes))
	}
	if c.CaptureErrno && c.ErrnoFnExpr != "" {
		fields = append(fields, fmt.Sprintf("Errno: uintptr(%s)", c.ErrnoFnExpr))
	}
	if c.NoReenter {
		fmt.Fprintf(b, "%s_c0_f := c0rt.Frame{%s}\n", ind, strings.Join(fields, ", "))
	} else {
		fmt.Fprintf(b, "%s_c0_hf.Frame = c0rt.Frame{%s}\n", ind, strings.Join(fields, ", "))
	}
	fmt.Fprintf(b, "%s%s.Exec()\n", ind, fVar)

	if c.NoReenter {
		if hasIndirect && stackBytes == 0 {
			keepAlives = append(keepAlives, "&_c0_buf")
		}
		if len(keepAlives) > 0 {
			needs.runtime = true
			for _, ka := range keepAlives {
				fmt.Fprintf(b, "%sruntime.KeepAlive(%s)\n", ind, ka)
			}
		}
	}

	retExpr := ""
	switch plan.Result.Mode {
	case abi.RetIndirect:
		if c.NoReenter {
			retExpr = "_c0_ret"
		} else {
			fmt.Fprintf(b, "%s_c0_ret := *(*%s)(%s)\n", ind, c.Result.GoType, bufPtrExpr(sretBufOff))
			retExpr = "_c0_ret"
		}
	case abi.RetDirect:
		if plan.Result.Type.IsScalar() {
			switch {
			case plan.Result.Type.Kind == abi.Pointer:
				if c.Result.GoType == "unsafe.Pointer" {
					retExpr = fVar + ".RetPtr()"
				} else {
					retExpr = fmt.Sprintf("(%s)(%s.RetPtr())", c.Result.GoType, fVar)
				}
			case plan.Result.Type.IsFloat():
				retExpr = scalarRetExpr(fVar+".FR[0]", c.Result, needs)
			default:
				retExpr = scalarRetExpr(fVar+".GR[0]", c.Result, needs)
			}
			if !c.NoReenter {
				fmt.Fprintf(b, "%s_c0_ret := %s\n", ind, retExpr)
				retExpr = "_c0_ret"
			}
		} else if regBank := contiguousRetBank(plan.Result); regBank != "" {
			needs.unsafe = true
			expr := fmt.Sprintf("*(*%s)(unsafe.Pointer(&%s.%s[0]))", c.Result.GoType, fVar, regBank)
			if c.NoReenter {
				retExpr = expr
			} else {
				fmt.Fprintf(b, "%s_c0_ret := %s\n", ind, expr)
				retExpr = "_c0_ret"
			}
		} else {
			needs.unsafe = true
			fmt.Fprintf(b, "%svar _c0_ret %s\n", ind, c.Result.GoType)
			for _, pc := range plan.Result.Pieces {
				if pc.Reg.IsFP() {
					fmt.Fprintf(b, "%sc0rt.WriteU64(unsafe.Pointer(&_c0_ret), %d, %d, %s.FR[%d])\n", ind, pc.Offset, pc.Size, fVar, fpRetIdx(pc.Reg))
				} else {
					fmt.Fprintf(b, "%sc0rt.WriteU64(unsafe.Pointer(&_c0_ret), %d, %d, uint64(%s.GR[%d]))\n", ind, pc.Offset, pc.Size, fVar, gpRetIdx(pc.Reg))
				}
			}
			retExpr = "_c0_ret"
		}
	}

	errnoExpr := fVar + ".Errno"
	if !c.NoReenter {
		if c.CaptureErrno {
			fmt.Fprintf(b, "%s_c0_errno := _c0_hf.Errno\n", ind)
			errnoExpr = "_c0_errno"
		}
		fmt.Fprintf(b, "%sc0rt.Release(_c0_hf)\n", ind)
	}

	switch {
	case retExpr != "" && c.CaptureErrno:
		fmt.Fprintf(b, "%sreturn %s, %s\n", ind, retExpr, errnoExpr)
	case retExpr != "":
		fmt.Fprintf(b, "%sreturn %s\n", ind, retExpr)
	case c.CaptureErrno:
		fmt.Fprintf(b, "%sreturn %s\n", ind, errnoExpr)
	}
}

func formatArrayLit(typ string, vals []string) string {
	last := -1
	for i, v := range vals {
		if v != "" {
			last = i
		}
	}
	if last < 0 {
		return ""
	}
	dense := true
	for i := 0; i <= last; i++ {
		if vals[i] == "" {
			dense = false
			break
		}
	}
	if dense {
		return fmt.Sprintf("%s{%s}", typ, strings.Join(vals[:last+1], ", "))
	}
	var parts []string
	for i := 0; i <= last; i++ {
		if vals[i] != "" {
			parts = append(parts, fmt.Sprintf("%d: %s", i, vals[i]))
		}
	}
	return fmt.Sprintf("%s{%s}", typ, strings.Join(parts, ", "))
}

// contiguousRetBank returns "FR" or "GR" if all return pieces map contiguously
// to FR[0..k] or GR[0..k] at 8-byte offsets so *(*T)(unsafe.Pointer(&f.FR[0])) is exact.
func contiguousRetBank(res abi.RetLoc) string {
	if len(res.Pieces) == 0 {
		return ""
	}
	isFP := res.Pieces[0].Reg.IsFP()
	var end int64
	for k, pc := range res.Pieces {
		if pc.Reg.IsFP() != isFP || pc.Offset != int64(k*8) || pc.Offset != end {
			return ""
		}
		if isFP {
			if fpRetIdx(pc.Reg) != k {
				return ""
			}
		} else if gpRetIdx(pc.Reg) != k {
			return ""
		}
		end += pc.Size
	}
	if end != res.Type.Size {
		return ""
	}
	if isFP {
		return "FR"
	}
	return "GR"
}

func bufPtrExpr(off int64) string {
	if off == 0 {
		return "_c0_bp"
	}
	return fmt.Sprintf("unsafe.Add(_c0_bp, %d)", off)
}

func isContiguousStackStruct(pl abi.ParamLoc) bool {
	if len(pl.Pieces) == 0 || !pl.Pieces[0].OnStack || pl.Pieces[0].Offset != 0 {
		return false
	}
	base := pl.Pieces[0].StackOff
	var end int64
	for _, pc := range pl.Pieces {
		if !pc.OnStack || pc.Offset != end || pc.StackOff != base+pc.Offset {
			return false
		}
		end += pc.Size
	}
	return end == pl.Type.Size
}

func pieceReadToUintptr(raw string, pc abi.Piece) string {
	if pc.SignExt {
		switch pc.Size {
		case 1:
			return fmt.Sprintf("uintptr(int64(int8(%s)))", raw)
		case 2:
			return fmt.Sprintf("uintptr(int64(int16(%s)))", raw)
		case 4:
			return fmt.Sprintf("uintptr(int64(int32(%s)))", raw)
		}
	}
	return fmt.Sprintf("uintptr(%s)", raw)
}

func gpRegIdx(target abi.Target, r abi.Reg) int {
	if target.IsARM64() {
		return int(r - abi.RegA0)
	}
	if target.IsRISCV64() {
		return int(r - abi.RegRV_A0)
	}
	if target.IsLOONG64() {
		return int(r - abi.RegLA_A0)
	}
	if target.IsWindows() {
		switch r {
		case abi.RegCX:
			return 0
		case abi.RegDX:
			return 1
		case abi.RegR8:
			return 2
		case abi.RegR9:
			return 3
		}
	}
	switch r {
	case abi.RegDI:
		return 0
	case abi.RegSI:
		return 1
	case abi.RegDX:
		return 2
	case abi.RegCX:
		return 3
	case abi.RegR8:
		return 4
	case abi.RegR9:
		return 5
	}
	panic(fmt.Sprintf("unexpected GP arg reg %s for %s", r, target))
}

func fpRegIdx(r abi.Reg) int {
	if r >= abi.RegX0 && r <= abi.RegX7 {
		return int(r - abi.RegX0)
	}
	if r >= abi.RegF0 && r <= abi.RegF7 {
		return int(r - abi.RegF0)
	}
	if r >= abi.RegRV_FA0 && r <= abi.RegRV_FA7 {
		return int(r - abi.RegRV_FA0)
	}
	if r >= abi.RegLA_FA0 && r <= abi.RegLA_FA7 {
		return int(r - abi.RegLA_FA0)
	}
	panic(fmt.Sprintf("unexpected FP arg reg %s", r))
}

func gpRetIdx(r abi.Reg) int {
	switch r {
	case abi.RegAX, abi.RegA0, abi.RegRV_A0, abi.RegLA_A0:
		return 0
	case abi.RegDX, abi.RegA1, abi.RegRV_A1, abi.RegLA_A1:
		return 1
	}
	panic(fmt.Sprintf("unexpected GP ret reg %s", r))
}

func fpRetIdx(r abi.Reg) int {
	switch r {
	case abi.RegX0, abi.RegF0, abi.RegRV_FA0, abi.RegLA_FA0:
		return 0
	case abi.RegX1, abi.RegF1, abi.RegRV_FA1, abi.RegLA_FA1:
		return 1
	case abi.RegF2:
		return 2
	case abi.RegF3:
		return 3
	}
	panic(fmt.Sprintf("unexpected FP ret reg %s", r))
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

func scalarToUintptrExpr(target abi.Target, expr string, p spec.Param, escapePtr bool, needs *emitNeeds) (val, keepAlive string) {
	switch p.ABI.Kind {
	case abi.Bool:
		if p.GoType == "bool" {
			return fmt.Sprintf("c0rt.Bool(%s)", expr), ""
		}
		return fmt.Sprintf("c0rt.Bool(bool(%s))", expr), ""
	case abi.Int8, abi.Int16:
		return fmt.Sprintf("uintptr(int64(%s))", expr), ""
	case abi.Uint32:
		if target.IsLP64D() {
			return fmt.Sprintf("uintptr(int64(int32(%s)))", expr), ""
		}
		return fmt.Sprintf("uintptr(%s)", expr), ""
	case abi.Pointer:
		if escapePtr {
			if p.GoType == "unsafe.Pointer" {
				return fmt.Sprintf("c0rt.Ptr(%s)", expr), expr
			}
			needs.unsafe = true
			return fmt.Sprintf("c0rt.Ptr(unsafe.Pointer(%s))", expr), expr
		}
		if p.GoType == "unsafe.Pointer" {
			return fmt.Sprintf("uintptr(%s)", expr), expr
		}
		needs.unsafe = true
		return fmt.Sprintf("uintptr(unsafe.Pointer(%s))", expr), expr
	default:
		if p.GoType == "uintptr" {
			return expr, ""
		}
		return fmt.Sprintf("uintptr(%s)", expr), ""
	}
}

func floatToUint64Expr(target abi.Target, expr string, p spec.Param, forFPReg bool, needs *emitNeeds) string {
	needs.math = true
	switch p.ABI.Kind {
	case abi.Float32:
		var bits string
		if p.GoType == "float32" {
			bits = fmt.Sprintf("uint64(math.Float32bits(%s))", expr)
		} else {
			bits = fmt.Sprintf("uint64(math.Float32bits(float32(%s)))", expr)
		}
		if forFPReg && target.NeedsFloat32NaNBox() {
			return bits + " | 0xffffffff00000000"
		}
		return bits
	default:
		if p.GoType == "float64" {
			return fmt.Sprintf("math.Float64bits(%s)", expr)
		}
		return fmt.Sprintf("math.Float64bits(float64(%s))", expr)
	}
}

func scalarRetExpr(expr string, r spec.Result, needs *emitNeeds) string {
	switch r.ABI.Kind {
	case abi.Bool:
		if r.GoType == "bool" {
			return fmt.Sprintf("uint8(%s) != 0", expr)
		}
		return fmt.Sprintf("%s(uint8(%s) != 0)", r.GoType, expr)
	case abi.Float32:
		needs.math = true
		v := fmt.Sprintf("math.Float32frombits(uint32(%s))", expr)
		if r.GoType == "float32" {
			return v
		}
		return fmt.Sprintf("%s(%s)", r.GoType, v)
	case abi.Float64:
		needs.math = true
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

	fmt.Fprintf(b, "func _c0_wincb_%s_wrap(", cb.Name)
	for i := range cb.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(b, "a%d uintptr", i)
	}
	b.WriteString(") uintptr {\n")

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
		return fmt.Sprintf("%s(uint8(%s) != 0)", p.GoType, arg)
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
