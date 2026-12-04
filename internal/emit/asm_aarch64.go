package emit

import (
	"bytes"
	"fmt"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/spec"
)

func emitARM64Asm(pkg *spec.Package, callPlans []*abi.CallPlan, cbPlans []*abi.CallbackPlan, rb regBankPlan) ([]byte, []int, int) {
	tbl := buildCallStubTable(pkg.Calls, callPlans, rb, func(_ int, c spec.CallSpec, plan *abi.CallPlan) (string, string, string) {
		var sb bytes.Buffer
		emitARM64CallStubBody(&sb, pkg.Target, c, plan)
		return "NOSPLIT|NOFRAME", "$0", sb.String()
	})
	if tbl.numSlots == 0 && len(pkg.Callbacks) == 0 && len(pkg.LeafGetters) == 0 && len(pkg.LeafNoops) == 0 {
		return nil, tbl.callSlots, 0
	}

	var b bytes.Buffer
	b.WriteString("#include \"textflag.h\"\n\n")
	emitCallStubTableAsm(&b, tbl)
	for i, cb := range pkg.Callbacks {
		switch {
		case pkg.Target.IsWindows() && winCallbackUsesSyscallThunk(cb):
			emitWinARM64SyscallCBThunk(&b, cb, cbPlans[i])
		case pkg.Target.IsWindows():
			emitWinARM64GeneralCBStub(&b, cb, cbPlans[i])
		default:
			emitUnixARM64CBStub(&b, cb, cbPlans[i])
		}
	}
	for _, lg := range pkg.LeafGetters {
		emitARM64LeafGetter(&b, lg)
	}
	for _, ln := range pkg.LeafNoops {
		emitARM64LeafNoop(&b, ln)
	}
	return b.Bytes(), tbl.callSlots, tbl.numSlots
}

// emitARM64CallStubBody generates the body of a NOSPLIT|NOFRAME ABI0 function invoked
// by runtime.cgocall. Uses only AAPCS64 caller-saved scratch registers (R9, R10, R11);
// never touches R18 (platform-reserved on Darwin/Windows) or R19..R28.
func emitARM64CallStubBody(b *bytes.Buffer, target abi.Target, c spec.CallSpec, plan *abi.CallPlan) {
	fl := plan.Frame
	fpOff := fl.AsmFrameSize - 16

	fmt.Fprintf(b, "\tSUB $%d, RSP\n", fl.AsmFrameSize)
	emitARM64StorePair(b, "R29", "R30", fpOff)
	fmt.Fprintf(b, "\tADD $%d, RSP, R29\n", fpOff)
	fmt.Fprintf(b, "\tMOVD R0, %d(RSP)\n", fl.SavedFrameOff)
	b.WriteString("\tMOVD R0, R9\n")

	// 1. Copy PassIndirect (>16B non-HFA) structs onto g0 stack copy area.
	for i, pl := range plan.Params {
		if pl.Mode != abi.PassIndirect {
			continue
		}
		emitARM64CopyMem(b, "R9", fl.ParamOffs[i], "RSP", pl.CopyOff, pl.CopySize)
	}

	// 2. Write outbound stack arguments.
	for i, pl := range plan.Params {
		baseOff := fl.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			if pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tADD $%d, RSP, R10\n", pl.CopyOff)
				fmt.Fprintf(b, "\tMOVD R10, %d(RSP)\n", pl.PtrDest.StackOff)
			}
			continue
		}
		for _, pc := range pl.Pieces {
			if !pc.OnStack {
				continue
			}
			emitARM64LoadPieceToGP(b, "R9", baseOff+pc.Offset, pc.Size, false, "R10", "R11")
			emitARM64StoreGPToMem(b, "R10", "RSP", pc.StackOff, pc.Size)
		}
	}

	// 3. Load FP & GP register arguments (R9 holds &frame untouched).
	for i, pl := range plan.Params {
		baseOff := fl.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			if !pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tADD $%d, RSP, %s\n", pl.CopyOff, pl.PtrDest.Reg)
			}
			continue
		}
		signExt := pl.Type.IsSignedSubWord()
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				continue
			}
			if pc.Reg.IsFP() {
				emitARM64LoadPieceToFP(b, "R9", baseOff+pc.Offset, pc.Size, pc.Reg.String())
			} else {
				emitARM64LoadPieceToGP(b, "R9", baseOff+pc.Offset, pc.Size, signExt, pc.Reg.String(), "R11")
			}
		}
	}

	// 4. Indirect return location in R8.
	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tADD $%d, R9, R8\n", fl.RetOff)
	}

	// 5. Load target function pointer into R10 and branch-with-link.
	if c.Conv == abi.ConvCOM {
		fmt.Fprintf(b, "\tMOVD %d(R9), R10\n", fl.ParamOffs[0])
		b.WriteString("\tMOVD (R10), R10\n")
		b.WriteString("\tMOVD 0(R9), R11\n")
		b.WriteString("\tADD R11, R10, R10\n")
		b.WriteString("\tMOVD (R10), R10\n")
	} else {
		b.WriteString("\tMOVD 0(R9), R10\n")
	}
	b.WriteString("\tBL (R10)\n")

	// 6. Store return value into frame.ret.
	if plan.Result.Mode == abi.RetDirect || plan.CaptureErrno {
		fmt.Fprintf(b, "\tMOVD %d(RSP), R9\n", fl.SavedFrameOff)
	}
	if plan.Result.Mode == abi.RetDirect {
		for _, pc := range plan.Result.Pieces {
			if pc.Reg.IsFP() {
				emitARM64StoreFPToMem(b, pc.Reg.String(), "R9", fl.RetOff+pc.Offset, pc.Size)
			} else {
				emitARM64StoreGPToMem(b, pc.Reg.String(), "R9", fl.RetOff+pc.Offset, pc.Size)
			}
		}
	}
	if plan.CaptureErrno {
		if target.IsWindows() {
			// Windows ARM64 TEB pointer is in R18; LastErrorValue is at offset 0x68.
			b.WriteString("\tMOVWU 0x68(R18), R10\n")
			fmt.Fprintf(b, "\tMOVD R10, %d(R9)\n", fl.ErrnoOff)
		} else {
			// Unix: frame.errno initially carries __errno_location / __error function address.
			fmt.Fprintf(b, "\tMOVD %d(R9), R10\n", fl.ErrnoOff)
			b.WriteString("\tBL (R10)\n")
			fmt.Fprintf(b, "\tMOVD %d(RSP), R9\n", fl.SavedFrameOff)
			b.WriteString("\tMOVWU (R0), R10\n")
			fmt.Fprintf(b, "\tMOVD R10, %d(R9)\n", fl.ErrnoOff)
		}
	}

	emitARM64LoadPair(b, "R29", "R30", fpOff)
	fmt.Fprintf(b, "\tADD $%d, RSP\n", fl.AsmFrameSize)
	b.WriteString("\tMOVD $0, R0\n")
	b.WriteString("\tRET\n\n")
}

// emitUnixARM64CBStub generates a zero-reflection C->Go callback entry point
// using crosscall2(SB). Preserves R27 (clobbered by Go asm global loads), R29, and R30.
func emitUnixARM64CBStub(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	callVar := "·_c0_cb_" + cb.Name + "_call"
	fl := plan.Frame

	// Stack layout:
	//   [0 .. FrameSize)             : cbFrame
	//   [savedSretOff .. +8)         : saved R8 (sret)
	//   [savedR27Off .. +16)         : saved (R27, R30)
	//   [savedR29Off .. +8)          : saved R29
	savedSretOff := alignUp64(fl.FrameSize, 8)
	savedR27Off := alignUp64(savedSretOff+8, 16)
	savedR29Off := savedR27Off + 16
	cbStack := alignUp64(savedR29Off+8, 16)

	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0")
	fmt.Fprintf(b, "\tSUB $%d, RSP\n", cbStack)

	emitARM64StorePair(b, "R27", "R30", savedR27Off)
	fmt.Fprintf(b, "\tMOVD R29, %d(RSP)\n", savedR29Off)
	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tMOVD R8, %d(RSP)\n", savedSretOff)
	}

	// Copy incoming AAPCS64 parameters into cbFrame at 0(RSP).
	emitARM64LoadIncomingArgs(b, plan, 0, cbStack)

	// Call crosscall2(fnPC, &cbFrame, 0, 0).
	fmt.Fprintf(b, "\tMOVD %s(SB), R0\n", callVar)
	b.WriteString("\tMOVD (R0), R0\n")
	b.WriteString("\tMOVD RSP, R1\n")
	b.WriteString("\tMOVD $0, R3\n")
	b.WriteString("\tBL crosscall2(SB)\n")

	// Marshal return value back to AAPCS64.
	emitARM64MarshalReturn(b, plan, 0, savedSretOff)

	fmt.Fprintf(b, "\tMOVD %d(RSP), R29\n", savedR29Off)
	emitARM64LoadPair(b, "R27", "R30", savedR27Off)
	fmt.Fprintf(b, "\tADD $%d, RSP\n", cbStack)
	b.WriteString("\tRET\n\n")
}

// emitWinARM64SyscallCBThunk emits a compact register-permutation thunk over
// syscall.NewCallback on Windows ARM64.
// Because AAPCS64 separates GP (R0..R7) and FP (F0..F7), each GP parameter at
// logical index `pos` arrived in R[k] with k <= pos; iterating backwards moves
// all GP args into R[pos] with zero conflicts, then FP args move into R[pos].
func emitWinARM64SyscallCBThunk(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	goCB := "·_c0_wincb_" + cb.Name + "_go"

	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0")

	// 1. Shift GP args rightwards in reverse order (guaranteed conflict-free since src <= dst).
	for pos := len(plan.Params) - 1; pos >= 0; pos-- {
		pc := plan.Params[pos].Pieces[0]
		if !pc.Reg.IsFP() {
			dst := fmt.Sprintf("R%d", pos)
			if pc.Reg.String() != dst {
				fmt.Fprintf(b, "\tMOVD %s, %s\n", pc.Reg, dst)
			}
		}
	}
	// 2. Move FP args into their positional GP slots.
	for pos, pl := range plan.Params {
		pc := pl.Pieces[0]
		if pc.Reg.IsFP() {
			if pc.Size <= 4 {
				fmt.Fprintf(b, "\tFMOVS %s, R%d\n", pc.Reg, pos)
			} else {
				fmt.Fprintf(b, "\tFMOVD %s, R%d\n", pc.Reg, pos)
			}
		}
	}

	// Preserve callee-saved R27 (clobbered by Go asm global load) and R30 across BL.
	b.WriteString("\tSUB $16, RSP\n")
	b.WriteString("\tSTP (R27, R30), 0(RSP)\n")
	fmt.Fprintf(b, "\tMOVD %s(SB), R9\n", goCB)
	b.WriteString("\tBL (R9)\n")
	if plan.Result.Mode == abi.RetDirect && plan.Result.Pieces[0].Reg.IsFP() {
		if plan.Result.Pieces[0].Size <= 4 {
			b.WriteString("\tFMOVS R0, F0\n")
		} else {
			b.WriteString("\tFMOVD R0, F0\n")
		}
	}
	b.WriteString("\tLDP 0(RSP), (R27, R30)\n")
	b.WriteString("\tADD $16, RSP\n")
	b.WriteString("\tRET\n\n")
}

// emitWinARM64GeneralCBStub emits a full Windows ARM64 C->Go callback via
// runtime.cgocallback(SB), saving all AAPCS64 callee-saved registers (R19..R30, F8..F15).
func emitWinARM64GeneralCBStub(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	callVar := "·_c0_cb_" + cb.Name + "_call"
	fl := plan.Frame

	// Layout (starting at 8(RSP) for Go ABI0 args to runtime.cgocallback):
	//   0(RSP)        : link slot
	//   8..24(RSP)    : fn, frame, ctxt (3x8=24B)
	//   cbFrameOff    : cbFrame
	//   savedSretOff  : saved R8
	//   gpSaveOff     : R19..R30 (12x8=96B)
	//   fpSaveOff     : F8..F15  (8x8=64B)
	cbFrameOff := int64(32)
	savedSretOff := alignUp64(cbFrameOff+fl.FrameSize, 8)
	gpSaveOff := alignUp64(savedSretOff+8, 16)
	fpSaveOff := gpSaveOff + 96
	cbStack := alignUp64(fpSaveOff+64, 16)

	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0")
	fmt.Fprintf(b, "\tSUB $%d, RSP\n", cbStack)

	// Save R19..R30 (in Plan 9 arm64 asm, R28 is named `g`) and F8..F15.
	arm64CalleeGP := [...]string{"R19", "R20", "R21", "R22", "R23", "R24", "R25", "R26", "R27", "g", "R29", "R30"}
	for i := range 6 {
		emitARM64StorePair(b, arm64CalleeGP[i*2], arm64CalleeGP[i*2+1], gpSaveOff+int64(i*16))
	}
	for i := range 8 {
		fmt.Fprintf(b, "\tFMOVD F%d, %d(RSP)\n", 8+i, fpSaveOff+int64(i*8))
	}

	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tMOVD R8, %d(RSP)\n", savedSretOff)
	}

	// Copy incoming args into cbFrame.
	emitARM64LoadIncomingArgs(b, plan, cbFrameOff, cbStack)

	// Push runtime.cgocallback(fnPC, &cbFrame, 0) at 8(RSP), 16(RSP), 24(RSP).
	fmt.Fprintf(b, "\tMOVD %s(SB), R0\n", callVar)
	b.WriteString("\tMOVD (R0), R0\n")
	b.WriteString("\tMOVD R0, 8(RSP)\n")
	fmt.Fprintf(b, "\tADD $%d, RSP, R1\n", cbFrameOff)
	b.WriteString("\tMOVD R1, 16(RSP)\n")
	b.WriteString("\tMOVD $0, R2\n")
	b.WriteString("\tMOVD R2, 24(RSP)\n")
	b.WriteString("\tBL runtime·cgocallback(SB)\n")

	emitARM64MarshalReturn(b, plan, cbFrameOff, savedSretOff)

	for i := range 8 {
		fmt.Fprintf(b, "\tFMOVD %d(RSP), F%d\n", fpSaveOff+int64(i*8), 8+i)
	}
	for i := range 6 {
		emitARM64LoadPair(b, arm64CalleeGP[i*2], arm64CalleeGP[i*2+1], gpSaveOff+int64(i*16))
	}
	fmt.Fprintf(b, "\tADD $%d, RSP\n", cbStack)
	b.WriteString("\tRET\n\n")
}

func emitARM64LeafGetter(b *bytes.Buffer, lg spec.LeafGetterSpec) {
	sym := "_c0_leaf_" + lg.Name + "<>"
	abi0 := "·_c0_leaf_" + lg.Name + "_abi0"
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	if lg.Result.ABI.IsFloat() {
		emitARM64LoadPieceToFP(b, "R0", lg.FieldOffset, lg.Result.ABI.Size, "F0")
	} else {
		emitARM64LoadPieceToGP(b, "R0", lg.FieldOffset, lg.Result.ABI.Size, lg.Result.ABI.IsSignedSubWord(), "R0", "R10")
	}
	b.WriteString("\tRET\n\n")
}

func emitARM64LeafNoop(b *bytes.Buffer, ln spec.LeafNoopSpec) {
	sym := "_c0_noop_" + ln.Name + "<>"
	abi0 := "·_c0_noop_" + ln.Name + "_abi0"
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	b.WriteString("\tRET\n\n")
}

// --- Low-level ARM64 transfer helpers ---

func emitARM64LoadIncomingArgs(b *bytes.Buffer, plan *abi.CallbackPlan, cbFrameOff, inStackOff int64) {
	for i, pl := range plan.Params {
		dstBase := cbFrameOff + plan.Frame.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			srcPtr := "R11"
			if pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tMOVD %d(RSP), R11\n", inStackOff+pl.PtrDest.StackOff)
			} else {
				srcPtr = pl.PtrDest.Reg.String()
			}
			emitARM64CopyMem(b, srcPtr, 0, "RSP", dstBase, pl.Type.Size)
			continue
		}
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				emitARM64LoadPieceToGP(b, "RSP", inStackOff+pc.StackOff, pc.Size, false, "R10", "R11")
				emitARM64StoreGPToMem(b, "R10", "RSP", dstBase+pc.Offset, pc.Size)
			} else if pc.Reg.IsFP() {
				emitARM64StoreFPToMem(b, pc.Reg.String(), "RSP", dstBase+pc.Offset, pc.Size)
			} else {
				emitARM64StoreGPToMem(b, pc.Reg.String(), "RSP", dstBase+pc.Offset, pc.Size)
			}
		}
	}
}

func emitARM64MarshalReturn(b *bytes.Buffer, plan *abi.CallbackPlan, cbFrameOff, savedSretOff int64) {
	switch plan.Result.Mode {
	case abi.RetDirect:
		signExt := plan.Result.Type.IsSignedSubWord()
		for _, pc := range plan.Result.Pieces {
			if pc.Reg.IsFP() {
				emitARM64LoadPieceToFP(b, "RSP", cbFrameOff+plan.Frame.RetOff+pc.Offset, pc.Size, pc.Reg.String())
			} else {
				emitARM64LoadPieceToGP(b, "RSP", cbFrameOff+plan.Frame.RetOff+pc.Offset, pc.Size, signExt, pc.Reg.String(), "R10")
			}
		}
	case abi.RetIndirect:
		fmt.Fprintf(b, "\tMOVD %d(RSP), R9\n", savedSretOff)
		emitARM64CopyMem(b, "RSP", cbFrameOff+plan.Frame.RetOff, "R9", 0, plan.Result.Type.Size)
	}
}

func emitARM64StorePair(b *bytes.Buffer, r1, r2 string, off int64) {
	if off <= 504 {
		fmt.Fprintf(b, "\tSTP (%s, %s), %d(RSP)\n", r1, r2, off)
		return
	}
	fmt.Fprintf(b, "\tMOVD %s, %d(RSP)\n", r1, off)
	fmt.Fprintf(b, "\tMOVD %s, %d(RSP)\n", r2, off+8)
}

func emitARM64LoadPair(b *bytes.Buffer, r1, r2 string, off int64) {
	if off <= 504 {
		fmt.Fprintf(b, "\tLDP %d(RSP), (%s, %s)\n", off, r1, r2)
		return
	}
	fmt.Fprintf(b, "\tMOVD %d(RSP), %s\n", off, r1)
	fmt.Fprintf(b, "\tMOVD %d(RSP), %s\n", off+8, r2)
}

func emitARM64LoadPieceToGP(b *bytes.Buffer, base string, off, size int64, signExt bool, dst, tmp string) {
	switch size {
	case 1:
		if signExt {
			fmt.Fprintf(b, "\tMOVB %d(%s), %s\n", off, base, dst)
		} else {
			fmt.Fprintf(b, "\tMOVBU %d(%s), %s\n", off, base, dst)
		}
	case 2:
		if signExt {
			fmt.Fprintf(b, "\tMOVH %d(%s), %s\n", off, base, dst)
		} else {
			fmt.Fprintf(b, "\tMOVHU %d(%s), %s\n", off, base, dst)
		}
	case 4:
		fmt.Fprintf(b, "\tMOVWU %d(%s), %s\n", off, base, dst)
	case 8:
		fmt.Fprintf(b, "\tMOVD %d(%s), %s\n", off, base, dst)
	default:
		fmt.Fprintf(b, "\tMOVD $0, %s\n", dst)
		for k := size - 1; k >= 0; k-- {
			if k < size-1 {
				fmt.Fprintf(b, "\tLSL $8, %s, %s\n", dst, dst)
			}
			fmt.Fprintf(b, "\tMOVBU %d(%s), %s\n", off+k, base, tmp)
			fmt.Fprintf(b, "\tORR %s, %s, %s\n", tmp, dst, dst)
		}
	}
}

func emitARM64StoreGPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	switch size {
	case 1:
		fmt.Fprintf(b, "\tMOVB %s, %d(%s)\n", src, off, base)
	case 2:
		fmt.Fprintf(b, "\tMOVH %s, %d(%s)\n", src, off, base)
	case 4:
		fmt.Fprintf(b, "\tMOVW %s, %d(%s)\n", src, off, base)
	case 8:
		fmt.Fprintf(b, "\tMOVD %s, %d(%s)\n", src, off, base)
	default:
		for k := range size {
			fmt.Fprintf(b, "\tMOVB %s, %d(%s)\n", src, off+k, base)
			if k < size-1 {
				fmt.Fprintf(b, "\tLSR $8, %s, %s\n", src, src)
			}
		}
	}
}

func emitARM64LoadPieceToFP(b *bytes.Buffer, base string, off, size int64, dst string) {
	if size <= 4 {
		fmt.Fprintf(b, "\tFMOVS %d(%s), %s\n", off, base, dst)
	} else {
		fmt.Fprintf(b, "\tFMOVD %d(%s), %s\n", off, base, dst)
	}
}

func emitARM64StoreFPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	if size <= 4 {
		fmt.Fprintf(b, "\tFMOVS %s, %d(%s)\n", src, off, base)
	} else {
		fmt.Fprintf(b, "\tFMOVD %s, %d(%s)\n", src, off, base)
	}
}

func emitARM64CopyMem(b *bytes.Buffer, srcBase string, srcOff int64, dstBase string, dstOff int64, size int64) {
	var cur int64
	for cur+8 <= size {
		fmt.Fprintf(b, "\tMOVD %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVD R10, %d(%s)\n", dstOff+cur, dstBase)
		cur += 8
	}
	if cur+4 <= size {
		fmt.Fprintf(b, "\tMOVWU %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVW R10, %d(%s)\n", dstOff+cur, dstBase)
		cur += 4
	}
	if cur+2 <= size {
		fmt.Fprintf(b, "\tMOVHU %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVH R10, %d(%s)\n", dstOff+cur, dstBase)
		cur += 2
	}
	if cur < size {
		fmt.Fprintf(b, "\tMOVBU %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVB R10, %d(%s)\n", dstOff+cur, dstBase)
	}
}
