package emit

import (
	"bytes"
	"fmt"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/spec"
)

func emitAMD64Asm(pkg *spec.Package, callPlans []*abi.CallPlan, cbPlans []*abi.CallbackPlan, rb regBankPlan) ([]byte, []int, int) {
	tbl := buildCallStubTable(pkg.Calls, callPlans, rb, func(_ int, c spec.CallSpec, plan *abi.CallPlan) (string, string, string) {
		var sb bytes.Buffer
		emitAMD64CallStubBody(&sb, pkg.Target, c, plan)
		return "NOSPLIT", fmt.Sprintf("$%d", plan.Frame.AsmFrameSize), sb.String()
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
			emitWin64SyscallCBThunk(&b, cb, cbPlans[i])
		case pkg.Target.IsWindows():
			emitWin64GeneralCBStub(&b, cb, cbPlans[i])
		default:
			emitSysVAMD64CBStub(&b, cb, cbPlans[i])
		}
	}
	for _, lg := range pkg.LeafGetters {
		emitAMD64LeafGetter(&b, pkg.Target, lg)
	}
	for _, ln := range pkg.LeafNoops {
		emitAMD64LeafNoop(&b, ln)
	}
	return b.Bytes(), tbl.callSlots, tbl.numSlots
}

// emitAMD64CallStubBody generates the body of a NOSPLIT ABI0 function invoked by
// runtime.cgocall. Uses only caller-saved scratch registers (R10, R11, AX); never
// clobbers SysV or Win64 callee-saved registers (BX, BP, SI/DI on Win64, R12..R15).
func emitAMD64CallStubBody(b *bytes.Buffer, target abi.Target, c spec.CallSpec, plan *abi.CallPlan) {
	fl := plan.Frame

	// On entry: SysV passes &frame in DI; Win64 passes &frame in CX.
	argReg := "DI"
	if target.IsWindows() {
		argReg = "CX"
	}
	fmt.Fprintf(b, "\tMOVQ %s, %d(SP)\n", argReg, fl.SavedFrameOff)
	fmt.Fprintf(b, "\tMOVQ %s, R11\n", argReg)

	// 1. Copy PassIndirect struct parameters onto g0 stack copy area.
	for i, pl := range plan.Params {
		if pl.Mode != abi.PassIndirect {
			continue
		}
		emitAMD64CopyMem(b, "R11", fl.ParamOffs[i], "SP", pl.CopyOff, pl.CopySize)
	}

	// 2. Write outbound stack arguments (using R10 as scratch).
	for i, pl := range plan.Params {
		baseOff := fl.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			if pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tLEAQ %d(SP), R10\n", pl.CopyOff)
				fmt.Fprintf(b, "\tMOVQ R10, %d(SP)\n", pl.PtrDest.StackOff)
			}
			continue
		}
		for _, pc := range pl.Pieces {
			if !pc.OnStack {
				continue
			}
			if pl.Type.IsInteger() && pc.Size < 4 {
				emitAMD64LoadPieceToGP(b, "R11", baseOff+pc.Offset, pc.Size, pl.Type.IsSignedSubWord(), "R10", "AX")
				emitAMD64StoreGPToMem(b, "R10", "SP", pc.StackOff, 4)
				continue
			}
			emitAMD64LoadPieceToGP(b, "R11", baseOff+pc.Offset, pc.Size, false, "R10", "AX")
			emitAMD64StoreGPToMem(b, "R10", "SP", pc.StackOff, pc.Size)
		}
	}

	// 3. Load register arguments (FP first, then GP; R11 holds &frame untouched).
	for i, pl := range plan.Params {
		baseOff := fl.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			if !pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tLEAQ %d(SP), %s\n", pl.CopyOff, pl.PtrDest.Reg)
			}
			continue
		}
		signExt := pl.Type.IsSignedSubWord()
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				continue
			}
			if pc.Reg.IsFP() {
				emitAMD64LoadPieceToFP(b, "R11", baseOff+pc.Offset, pc.Size, pc.Reg.String())
			} else {
				emitAMD64LoadPieceToGP(b, "R11", baseOff+pc.Offset, pc.Size, signExt, pc.Reg.String(), "AX")
			}
		}
	}

	// 4. Hidden sret pointer (writes directly into frame.ret).
	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tLEAQ %d(R11), %s\n", fl.RetOff, plan.Result.SRetReg)
	}

	// 5. Load target function address into R10.
	if c.Conv == abi.ConvCOM {
		// Load vtable[slot] directly from self (a0); frame.fn carries slot*8 so all slots share one stub.
		fmt.Fprintf(b, "\tMOVQ %d(R11), R10\n", fl.ParamOffs[0])
		b.WriteString("\tMOVQ (R10), R10\n")
		b.WriteString("\tADDQ 0(R11), R10\n")
		b.WriteString("\tMOVQ (R10), R10\n")
	} else {
		b.WriteString("\tMOVQ 0(R11), R10\n")
	}

	// SysV AMD64 variadic AL = number of XMM argument registers used.
	if !target.IsWindows() {
		if plan.NumXMMRegs == 0 {
			b.WriteString("\tXORL AX, AX\n")
		} else {
			fmt.Fprintf(b, "\tMOVL $%d, AX\n", plan.NumXMMRegs)
		}
	}

	b.WriteString("\tCALL R10\n")

	// 6. Store return value into frame.ret.
	if plan.Result.Mode == abi.RetDirect || plan.CaptureErrno {
		fmt.Fprintf(b, "\tMOVQ %d(SP), R11\n", fl.SavedFrameOff)
	}
	if plan.Result.Mode == abi.RetDirect {
		for _, pc := range plan.Result.Pieces {
			if pc.Reg.IsFP() {
				emitAMD64StoreFPToMem(b, pc.Reg.String(), "R11", fl.RetOff+pc.Offset, pc.Size)
			} else {
				emitAMD64StoreGPToMem(b, pc.Reg.String(), "R11", fl.RetOff+pc.Offset, pc.Size)
			}
		}
	}
	if plan.CaptureErrno {
		if target.IsWindows() {
			// Read Windows TEB->LastErrorValue via canonical TEB self-pointer 0x30(GS) -> 0x68(AX).
			b.WriteString("\tMOVQ 0x30(GS), AX\n")
			b.WriteString("\tMOVL 0x68(AX), AX\n")
			fmt.Fprintf(b, "\tMOVQ AX, %d(R11)\n", fl.ErrnoOff)
		} else {
			// Unix: frame.errno initially carries __errno_location / __error function address.
			fmt.Fprintf(b, "\tMOVQ %d(R11), R10\n", fl.ErrnoOff)
			b.WriteString("\tCALL R10\n")
			fmt.Fprintf(b, "\tMOVQ %d(SP), R11\n", fl.SavedFrameOff)
			b.WriteString("\tMOVL (AX), AX\n")
			fmt.Fprintf(b, "\tMOVQ AX, %d(R11)\n", fl.ErrnoOff)
		}
	}

	b.WriteString("\tXORL AX, AX\n")
	b.WriteString("\tRET\n\n")
}

// emitSysVAMD64CBStub generates a zero-reflection C->Go callback entry point
// calling crosscall2(SB) with a typed stack-allocated cbFrame.
func emitSysVAMD64CBStub(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	callVar := "·_c0_cb_" + cb.Name + "_call"
	fl := plan.Frame

	// On C entry SP % 16 == 8; incoming stack args begin at 8(SP).
	// Reserve:
	//   [0 .. FrameSize)             : cbFrame passed to Go
	//   [savedSretOff .. +8)         : saved DI (sret) if RetIndirect
	// Choose cbStack = alignUp16(savedEnd) + 8 so SP % 16 == 0 before CALL crosscall2!
	savedSretOff := alignUp64(fl.FrameSize, 8)
	used := savedSretOff
	if plan.Result.Mode == abi.RetIndirect {
		used += 8
	}
	cbStack := alignUp64(used, 16) + 8
	inStackBase := cbStack + 8

	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0")
	fmt.Fprintf(b, "\tSUBQ $%d, SP\n", cbStack)

	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tMOVQ DI, %d(SP)\n", savedSretOff)
	}

	// Copy incoming C register & stack parameters into cbFrame at 0(SP).
	for i, pl := range plan.Params {
		dstBase := fl.ParamOffs[i]
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				emitAMD64LoadPieceToGP(b, "SP", inStackBase+pc.StackOff, pc.Size, false, "R10", "R11")
				emitAMD64StoreGPToMem(b, "R10", "SP", dstBase+pc.Offset, pc.Size)
			} else if pc.Reg.IsFP() {
				emitAMD64StoreFPToMem(b, pc.Reg.String(), "SP", dstBase+pc.Offset, pc.Size)
			} else {
				emitAMD64StoreGPToMem(b, pc.Reg.String(), "SP", dstBase+pc.Offset, pc.Size)
			}
		}
	}

	// Invoke crosscall2(fnPC, &cbFrame, 0, 0).
	fmt.Fprintf(b, "\tMOVQ %s(SB), DI\n", callVar)
	b.WriteString("\tMOVQ (DI), DI\n")
	b.WriteString("\tMOVQ SP, SI\n")
	b.WriteString("\tXORL DX, DX\n")
	b.WriteString("\tXORL CX, CX\n")
	b.WriteString("\tCALL crosscall2(SB)\n")

	// Marshal return value back to C ABI.
	switch plan.Result.Mode {
	case abi.RetDirect:
		signExt := plan.Result.Type.IsSignedSubWord()
		for _, pc := range plan.Result.Pieces {
			if pc.Reg.IsFP() {
				emitAMD64LoadPieceToFP(b, "SP", fl.RetOff+pc.Offset, pc.Size, pc.Reg.String())
			} else {
				emitAMD64LoadPieceToGP(b, "SP", fl.RetOff+pc.Offset, pc.Size, signExt, pc.Reg.String(), "R10")
			}
		}
	case abi.RetIndirect:
		fmt.Fprintf(b, "\tMOVQ %d(SP), AX\n", savedSretOff)
		emitAMD64CopyMem(b, "SP", fl.RetOff, "AX", 0, plan.Result.Type.Size)
	}

	fmt.Fprintf(b, "\tADDQ $%d, SP\n", cbStack)
	b.WriteString("\tRET\n\n")
}

// emitWin64SyscallCBThunk emits a tiny register-shuffle thunk over syscall.NewCallback
// that moves Win64 float parameters (XMM0..3) into their positional GP slots and
// optionally moves float returns from AX to XMM0.
func emitWin64SyscallCBThunk(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	goCB := "·_c0_wincb_" + cb.Name + "_go"

	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0")

	gpBySlot := [...]string{"CX", "DX", "R8", "R9"}
	for i, pl := range plan.Params {
		if i >= 4 {
			break
		}
		if len(pl.Pieces) == 1 && pl.Pieces[0].Reg.IsFP() {
			fmt.Fprintf(b, "\tMOVQ %s, %s\n", pl.Pieces[0].Reg, gpBySlot[i])
		}
	}

	if plan.Result.Mode == abi.RetDirect && plan.Result.Pieces[0].Reg.IsFP() {
		// Need to regain control after syscall.NewCallback returns to move AX -> X0.
		// On entry SP % 16 == 8; allocate 40 bytes (32B shadow + 8B alignment) so SP % 16 == 0.
		// If >4 args, copy stack args from 40+40(SP) down to 32(SP).
		extraArgs := 0
		if len(plan.Params) > 4 {
			extraArgs = len(plan.Params) - 4
		}
		frame := alignUp64(int64(32+extraArgs*8), 16) + 8
		fmt.Fprintf(b, "\tSUBQ $%d, SP\n", frame)
		for k := range extraArgs {
			fmt.Fprintf(b, "\tMOVQ %d(SP), R10\n", frame+40+int64(k*8))
			fmt.Fprintf(b, "\tMOVQ R10, %d(SP)\n", 32+k*8)
		}
		fmt.Fprintf(b, "\tMOVQ %s(SB), AX\n", goCB)
		b.WriteString("\tCALL AX\n")
		b.WriteString("\tMOVQ AX, X0\n")
		fmt.Fprintf(b, "\tADDQ $%d, SP\n", frame)
		b.WriteString("\tRET\n\n")
		return
	}

	// Tail-jump directly to syscall.NewCallback (0 extra stack frame).
	fmt.Fprintf(b, "\tMOVQ %s(SB), AX\n", goCB)
	b.WriteString("\tJMP  AX\n\n")
}

// emitWin64GeneralCBStub emits a full Win64 C->Go callback via runtime.cgocallback
// for struct-by-value arguments/returns or >8 arguments.
func emitWin64GeneralCBStub(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	callVar := "·_c0_cb_" + cb.Name + "_call"
	fl := plan.Frame

	// Save Win64 callee-saved GP (8x8=64B: BX,BP,SI,DI,R12..R15) + XMM6..X15 (10x16=160B)
	// + 24B cgocallback args + cbFrame + optional 8B savedSret.
	const (
		cgoArgsSize = 24
		gpSaveSize  = 64
		xmmSaveSize = 160
	)
	cbFrameOff := int64(cgoArgsSize)
	savedSretOff := alignUp64(cbFrameOff+fl.FrameSize, 8)
	gpSaveOff := alignUp64(savedSretOff+8, 16)
	xmmSaveOff := gpSaveOff + gpSaveSize
	cbStack := alignUp64(xmmSaveOff+xmmSaveSize, 16) + 8
	inStackBase := cbStack + 8 // incoming SP+0 is return address, shadow is +8..+39, arg4 at +40

	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0")
	fmt.Fprintf(b, "\tSUBQ $%d, SP\n", cbStack)

	// Save Win64 callee-saved registers.
	for i, reg := range []string{"BX", "BP", "SI", "DI", "R12", "R13", "R14", "R15"} {
		fmt.Fprintf(b, "\tMOVQ %s, %d(SP)\n", reg, gpSaveOff+int64(i*8))
	}
	for i := range 10 {
		fmt.Fprintf(b, "\tMOVUPS X%d, %d(SP)\n", i+6, xmmSaveOff+int64(i*16))
	}

	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tMOVQ %s, %d(SP)\n", plan.Result.SRetReg, savedSretOff)
	}

	// Copy incoming Win64 arguments into cbFrame.
	for i, pl := range plan.Params {
		dstBase := cbFrameOff + fl.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			srcPtr := "R11"
			if pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tMOVQ %d(SP), R11\n", inStackBase+pl.PtrDest.StackOff)
			} else {
				srcPtr = pl.PtrDest.Reg.String()
			}
			emitAMD64CopyMem(b, srcPtr, 0, "SP", dstBase, pl.Type.Size)
			continue
		}
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				emitAMD64LoadPieceToGP(b, "SP", inStackBase+pc.StackOff, pc.Size, false, "R10", "R11")
				emitAMD64StoreGPToMem(b, "R10", "SP", dstBase+pc.Offset, pc.Size)
			} else if pc.Reg.IsFP() {
				emitAMD64StoreFPToMem(b, pc.Reg.String(), "SP", dstBase+pc.Offset, pc.Size)
			} else {
				emitAMD64StoreGPToMem(b, pc.Reg.String(), "SP", dstBase+pc.Offset, pc.Size)
			}
		}
	}

	// Call runtime.cgocallback(fnPC, &cbFrame, 0) via ABI0 stack args at 0(SP)..16(SP).
	fmt.Fprintf(b, "\tMOVQ %s(SB), R10\n", callVar)
	b.WriteString("\tMOVQ (R10), R10\n")
	b.WriteString("\tMOVQ R10, 0(SP)\n")
	fmt.Fprintf(b, "\tLEAQ %d(SP), R10\n", cbFrameOff)
	b.WriteString("\tMOVQ R10, 8(SP)\n")
	b.WriteString("\tMOVQ $0, 16(SP)\n")
	b.WriteString("\tCALL runtime·cgocallback(SB)\n")

	// Return result.
	switch plan.Result.Mode {
	case abi.RetDirect:
		pc := plan.Result.Pieces[0]
		if pc.Reg.IsFP() {
			emitAMD64LoadPieceToFP(b, "SP", cbFrameOff+fl.RetOff, pc.Size, pc.Reg.String())
		} else {
			emitAMD64LoadPieceToGP(b, "SP", cbFrameOff+fl.RetOff, pc.Size, plan.Result.Type.IsSignedSubWord(), pc.Reg.String(), "R10")
		}
	case abi.RetIndirect:
		fmt.Fprintf(b, "\tMOVQ %d(SP), AX\n", savedSretOff)
		emitAMD64CopyMem(b, "SP", cbFrameOff+fl.RetOff, "AX", 0, plan.Result.Type.Size)
	}

	// Restore Win64 callee-saved registers.
	for i := range 10 {
		fmt.Fprintf(b, "\tMOVUPS %d(SP), X%d\n", xmmSaveOff+int64(i*16), i+6)
	}
	for i, reg := range []string{"BX", "BP", "SI", "DI", "R12", "R13", "R14", "R15"} {
		fmt.Fprintf(b, "\tMOVQ %d(SP), %s\n", gpSaveOff+int64(i*8), reg)
	}
	fmt.Fprintf(b, "\tADDQ $%d, SP\n", cbStack)
	b.WriteString("\tRET\n\n")
}

func emitAMD64LeafGetter(b *bytes.Buffer, target abi.Target, lg spec.LeafGetterSpec) {
	sym := "_c0_leaf_" + lg.Name + "<>"
	abi0 := "·_c0_leaf_" + lg.Name + "_abi0"
	baseReg := "DI"
	if target.IsWindows() {
		baseReg = "CX"
	}
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	if lg.Result.ABI.IsFloat() {
		emitAMD64LoadPieceToFP(b, baseReg, lg.FieldOffset, lg.Result.ABI.Size, "X0")
	} else {
		emitAMD64LoadPieceToGP(b, baseReg, lg.FieldOffset, lg.Result.ABI.Size, lg.Result.ABI.IsSignedSubWord(), "AX", "R10")
	}
	b.WriteString("\tRET\n\n")
}

func emitAMD64LeafNoop(b *bytes.Buffer, ln spec.LeafNoopSpec) {
	sym := "_c0_noop_" + ln.Name + "<>"
	abi0 := "·_c0_noop_" + ln.Name + "_abi0"
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	b.WriteString("\tRET\n\n")
}

// --- Low-level AMD64 transfer helpers ---

func emitAMD64LoadPieceToGP(b *bytes.Buffer, base string, off, size int64, signExt bool, dst, tmp string) {
	switch size {
	case 1:
		if signExt {
			fmt.Fprintf(b, "\tMOVBLSX %d(%s), %s\n", off, base, dst)
		} else {
			fmt.Fprintf(b, "\tMOVBLZX %d(%s), %s\n", off, base, dst)
		}
	case 2:
		if signExt {
			fmt.Fprintf(b, "\tMOVWLSX %d(%s), %s\n", off, base, dst)
		} else {
			fmt.Fprintf(b, "\tMOVWLZX %d(%s), %s\n", off, base, dst)
		}
	case 4:
		fmt.Fprintf(b, "\tMOVL %d(%s), %s\n", off, base, dst)
	case 8:
		fmt.Fprintf(b, "\tMOVQ %d(%s), %s\n", off, base, dst)
	default:
		// Odd struct tail width (3, 5, 6, 7 bytes): compose byte-by-byte without over-reading.
		fmt.Fprintf(b, "\tXORL %s, %s\n", dst, dst)
		for k := size - 1; k >= 0; k-- {
			if k < size-1 {
				fmt.Fprintf(b, "\tSHLQ $8, %s\n", dst)
			}
			fmt.Fprintf(b, "\tMOVBLZX %d(%s), %s\n", off+k, base, tmp)
			fmt.Fprintf(b, "\tORQ %s, %s\n", tmp, dst)
		}
	}
}

func emitAMD64StoreGPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	switch size {
	case 1:
		fmt.Fprintf(b, "\tMOVB %s, %d(%s)\n", src, off, base)
	case 2:
		fmt.Fprintf(b, "\tMOVW %s, %d(%s)\n", src, off, base)
	case 4:
		fmt.Fprintf(b, "\tMOVL %s, %d(%s)\n", src, off, base)
	case 8:
		fmt.Fprintf(b, "\tMOVQ %s, %d(%s)\n", src, off, base)
	default:
		// Odd struct tail width (3, 5, 6, 7 bytes): write exact bytes without over-writing.
		for k := range size {
			fmt.Fprintf(b, "\tMOVB %s, %d(%s)\n", src, off+k, base)
			if k < size-1 {
				fmt.Fprintf(b, "\tSHRQ $8, %s\n", src)
			}
		}
	}
}

func emitAMD64LoadPieceToFP(b *bytes.Buffer, base string, off, size int64, dst string) {
	if size <= 4 {
		fmt.Fprintf(b, "\tMOVSS %d(%s), %s\n", off, base, dst)
	} else {
		fmt.Fprintf(b, "\tMOVQ %d(%s), %s\n", off, base, dst)
	}
}

func emitAMD64StoreFPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	if size <= 4 {
		fmt.Fprintf(b, "\tMOVSS %s, %d(%s)\n", src, off, base)
	} else {
		fmt.Fprintf(b, "\tMOVQ %s, %d(%s)\n", src, off, base)
	}
}

func emitAMD64CopyMem(b *bytes.Buffer, srcBase string, srcOff int64, dstBase string, dstOff int64, size int64) {
	var cur int64
	for cur+8 <= size {
		fmt.Fprintf(b, "\tMOVQ %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVQ R10, %d(%s)\n", dstOff+cur, dstBase)
		cur += 8
	}
	if cur+4 <= size {
		fmt.Fprintf(b, "\tMOVL %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVL R10, %d(%s)\n", dstOff+cur, dstBase)
		cur += 4
	}
	if cur+2 <= size {
		fmt.Fprintf(b, "\tMOVWLZX %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVW R10, %d(%s)\n", dstOff+cur, dstBase)
		cur += 2
	}
	if cur < size {
		fmt.Fprintf(b, "\tMOVBLZX %d(%s), R10\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVB R10, %d(%s)\n", dstOff+cur, dstBase)
	}
}
