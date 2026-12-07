package emit

import (
	"bytes"
	"fmt"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/spec"
)

func emitRISCV64Asm(pkg *spec.Package, cbPlans []*abi.CallbackPlan) []byte {
	var b bytes.Buffer
	b.WriteString("#include \"textflag.h\"\n\n")
	for i, cb := range pkg.Callbacks {
		emitUnixRISCV64CBStub(&b, cb, cbPlans[i])
	}
	for _, lg := range pkg.LeafGetters {
		emitRISCV64LeafGetter(&b, lg)
	}
	for _, ln := range pkg.LeafNoops {
		emitRISCV64LeafNoop(&b, ln)
	}
	return b.Bytes()
}

// emitUnixRISCV64CBStub generates a zero-reflection C->Go callback entry point
// using crosscall2(SB). Preserves X1 (RA); caller-saved X5/X6/X7 are used as
// scratch registers and X31 is reserved for the Go assembler.
func emitUnixRISCV64CBStub(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	callVar := "·_c0_cb_" + cb.Name + "_call"
	fl := plan.Frame

	// Stack layout:
	//   [0 .. FrameSize)             : cbFrame
	//   [savedSretOff .. +8)         : saved X10 (sret)
	//   [savedRAOff .. +8)           : saved X1 (RA)
	savedSretOff := alignUp64(fl.FrameSize, 8)
	savedRAOff := savedSretOff + 8
	cbStack := alignUp64(savedRAOff+8, 16)

	// Omit NOSPLIT (matching purego/sys_unix_riscv64.s): on riscv64, NOFRAME+$0
	// emits zero stack-split prologue, and C callbacks run on the C thread stack
	// so large cbFrames must not be counted against Go's 800B nosplit chain
	// (crosscall2 alone uses 232B on riscv64).
	emitAsmHeader(b, abi0, sym, "NOFRAME", "$0")
	fmt.Fprintf(b, "\tADD $-%d, X2\n", cbStack)
	fmt.Fprintf(b, "\tMOV X1, %d(X2)\n", savedRAOff)
	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tMOV %s, %d(X2)\n", plan.Result.SRetReg, savedSretOff)
	}

	// Copy incoming LP64D parameters into cbFrame at 0(X2).
	emitRISCV64LoadIncomingArgs(b, plan, 0, cbStack)

	// Call crosscall2(fnPC, &cbFrame, 0, 0).
	fmt.Fprintf(b, "\tMOV %s(SB), X10\n", callVar)
	b.WriteString("\tMOV (X10), X10\n")
	b.WriteString("\tMOV X2, X11\n")
	b.WriteString("\tMOV ZERO, X13\n")
	b.WriteString("\tCALL crosscall2(SB)\n")

	// Marshal return value back to LP64D.
	emitRISCV64MarshalReturn(b, plan, 0, savedSretOff)

	fmt.Fprintf(b, "\tMOV %d(X2), X1\n", savedRAOff)
	fmt.Fprintf(b, "\tADD $%d, X2\n", cbStack)
	b.WriteString("\tRET\n\n")
}

func emitRISCV64LeafGetter(b *bytes.Buffer, lg spec.LeafGetterSpec) {
	sym := "_c0_leaf_" + lg.Name + "<>"
	abi0 := "·_c0_leaf_" + lg.Name + "_abi0"
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	if lg.Result.ABI.IsFloat() {
		emitRISCV64LoadPieceToFP(b, "X10", lg.FieldOffset, lg.Result.ABI.Size, "F10")
	} else {
		signExt := lg.Result.ABI.IsSignedSubWord() || lg.Result.ABI.Kind == abi.Int32 || lg.Result.ABI.Kind == abi.Uint32
		emitRISCV64LoadPieceToGP(b, "X10", lg.FieldOffset, lg.Result.ABI.Size, signExt, "X10", "X5")
	}
	b.WriteString("\tRET\n\n")
}

func emitRISCV64LeafNoop(b *bytes.Buffer, ln spec.LeafNoopSpec) {
	sym := "_c0_noop_" + ln.Name + "<>"
	abi0 := "·_c0_noop_" + ln.Name + "_abi0"
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	b.WriteString("\tRET\n\n")
}

// --- Low-level RISC-V 64 transfer helpers ---

func emitRISCV64LoadIncomingArgs(b *bytes.Buffer, plan *abi.CallbackPlan, cbFrameOff, inStackOff int64) {
	for i, pl := range plan.Params {
		dstBase := cbFrameOff + plan.Frame.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			srcPtr := "X6"
			if pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tMOV %d(X2), X6\n", inStackOff+pl.PtrDest.StackOff)
			} else {
				srcPtr = pl.PtrDest.Reg.String()
			}
			emitRISCV64CopyMem(b, srcPtr, 0, "X2", dstBase, pl.Type.Size)
			continue
		}
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				emitRISCV64LoadPieceToGP(b, "X2", inStackOff+pc.StackOff, pc.Size, false, "X5", "X6")
				emitRISCV64StoreGPToMem(b, "X5", "X2", dstBase+pc.Offset, pc.Size)
			} else if pc.Reg.IsFP() {
				emitRISCV64StoreFPToMem(b, pc.Reg.String(), "X2", dstBase+pc.Offset, pc.Size)
			} else {
				emitRISCV64StoreGPToMem(b, pc.Reg.String(), "X2", dstBase+pc.Offset, pc.Size)
			}
		}
	}
}

func emitRISCV64MarshalReturn(b *bytes.Buffer, plan *abi.CallbackPlan, cbFrameOff, savedSretOff int64) {
	switch plan.Result.Mode {
	case abi.RetDirect:
		for _, pc := range plan.Result.Pieces {
			if pc.Reg.IsFP() {
				emitRISCV64LoadPieceToFP(b, "X2", cbFrameOff+plan.Frame.RetOff+pc.Offset, pc.Size, pc.Reg.String())
			} else {
				emitRISCV64LoadPieceToGP(b, "X2", cbFrameOff+plan.Frame.RetOff+pc.Offset, pc.Size, pc.SignExt, pc.Reg.String(), "X5")
			}
		}
	case abi.RetIndirect:
		fmt.Fprintf(b, "\tMOV %d(X2), X10\n", savedSretOff)
		emitRISCV64CopyMem(b, "X2", cbFrameOff+plan.Frame.RetOff, "X10", 0, plan.Result.Type.Size)
	}
}

func emitRISCV64LoadPieceToGP(b *bytes.Buffer, base string, off, size int64, signExt bool, dst, tmp string) {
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
		if signExt {
			fmt.Fprintf(b, "\tMOVW %d(%s), %s\n", off, base, dst)
		} else {
			fmt.Fprintf(b, "\tMOVWU %d(%s), %s\n", off, base, dst)
		}
	case 8:
		fmt.Fprintf(b, "\tMOV %d(%s), %s\n", off, base, dst)
	default:
		fmt.Fprintf(b, "\tMOV ZERO, %s\n", dst)
		for k := size - 1; k >= 0; k-- {
			if k < size-1 {
				fmt.Fprintf(b, "\tSLL $8, %s, %s\n", dst, dst)
			}
			fmt.Fprintf(b, "\tMOVBU %d(%s), %s\n", off+k, base, tmp)
			fmt.Fprintf(b, "\tOR %s, %s, %s\n", tmp, dst, dst)
		}
	}
}

func emitRISCV64StoreGPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	switch size {
	case 1:
		fmt.Fprintf(b, "\tMOVB %s, %d(%s)\n", src, off, base)
	case 2:
		fmt.Fprintf(b, "\tMOVH %s, %d(%s)\n", src, off, base)
	case 4:
		fmt.Fprintf(b, "\tMOVW %s, %d(%s)\n", src, off, base)
	case 8:
		fmt.Fprintf(b, "\tMOV %s, %d(%s)\n", src, off, base)
	default:
		if src != "X5" {
			fmt.Fprintf(b, "\tMOV %s, X5\n", src)
		}
		for k := range size {
			fmt.Fprintf(b, "\tMOVB X5, %d(%s)\n", off+k, base)
			if k < size-1 {
				b.WriteString("\tSRL $8, X5, X5\n")
			}
		}
	}
}

func emitRISCV64LoadPieceToFP(b *bytes.Buffer, base string, off, size int64, dst string) {
	if size <= 4 {
		// MOVF (FLW) automatically NaN-boxes single-precision floats into 64-bit FP regs.
		fmt.Fprintf(b, "\tMOVF %d(%s), %s\n", off, base, dst)
	} else {
		fmt.Fprintf(b, "\tMOVD %d(%s), %s\n", off, base, dst)
	}
}

func emitRISCV64StoreFPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	if size <= 4 {
		fmt.Fprintf(b, "\tMOVF %s, %d(%s)\n", src, off, base)
	} else {
		fmt.Fprintf(b, "\tMOVD %s, %d(%s)\n", src, off, base)
	}
}

func emitRISCV64CopyMem(b *bytes.Buffer, srcBase string, srcOff int64, dstBase string, dstOff int64, size int64) {
	var cur int64
	for cur+8 <= size {
		fmt.Fprintf(b, "\tMOV %d(%s), X5\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOV X5, %d(%s)\n", dstOff+cur, dstBase)
		cur += 8
	}
	if cur+4 <= size {
		fmt.Fprintf(b, "\tMOVWU %d(%s), X5\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVW X5, %d(%s)\n", dstOff+cur, dstBase)
		cur += 4
	}
	if cur+2 <= size {
		fmt.Fprintf(b, "\tMOVHU %d(%s), X5\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVH X5, %d(%s)\n", dstOff+cur, dstBase)
		cur += 2
	}
	if cur < size {
		fmt.Fprintf(b, "\tMOVBU %d(%s), X5\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVB X5, %d(%s)\n", dstOff+cur, dstBase)
	}
}
