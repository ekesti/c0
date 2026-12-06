package emit

import (
	"bytes"
	"fmt"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/spec"
)

func emitLOONG64Asm(pkg *spec.Package, cbPlans []*abi.CallbackPlan) []byte {
	var b bytes.Buffer
	b.WriteString("#include \"textflag.h\"\n\n")
	for i, cb := range pkg.Callbacks {
		emitUnixLOONG64CBStub(&b, cb, cbPlans[i])
	}
	for _, lg := range pkg.LeafGetters {
		emitLOONG64LeafGetter(&b, lg)
	}
	for _, ln := range pkg.LeafNoops {
		emitLOONG64LeafNoop(&b, ln)
	}
	return b.Bytes()
}

// emitUnixLOONG64CBStub generates a zero-reflection C->Go callback entry point
// using crosscall2(SB). Preserves R1 (RA) and R30 (callee-saved s7, clobbered
// by the Go loong64 assembler when loading global symbols).
func emitUnixLOONG64CBStub(b *bytes.Buffer, cb spec.CallbackSpec, plan *abi.CallbackPlan) {
	sym := "_c0_cb_" + cb.Name + "<>"
	abi0 := "·_c0_cb_" + cb.Name + "_abi0"
	callVar := "·_c0_cb_" + cb.Name + "_call"
	fl := plan.Frame

	// Stack layout:
	//   [0 .. FrameSize)             : cbFrame
	//   [savedSretOff .. +8)         : saved R4 (sret)
	//   [savedR30Off .. +8)          : saved R30 (assembler REGTMP, callee-saved)
	//   [savedRAOff .. +8)           : saved R1 (RA)
	savedSretOff := alignUp64(fl.FrameSize, 8)
	savedR30Off := savedSretOff + 8
	savedRAOff := savedR30Off + 8
	cbStack := alignUp64(savedRAOff+8, 16)

	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0")
	fmt.Fprintf(b, "\tSUBV $%d, R3\n", cbStack)
	fmt.Fprintf(b, "\tMOVV R30, %d(R3)\n", savedR30Off)
	fmt.Fprintf(b, "\tMOVV R1, %d(R3)\n", savedRAOff)
	if plan.Result.Mode == abi.RetIndirect {
		fmt.Fprintf(b, "\tMOVV %s, %d(R3)\n", plan.Result.SRetReg, savedSretOff)
	}

	// Copy incoming LP64D parameters into cbFrame at 0(R3).
	emitLOONG64LoadIncomingArgs(b, plan, 0, cbStack)

	// Call crosscall2(fnPC, &cbFrame, 0, 0).
	fmt.Fprintf(b, "\tMOVV %s(SB), R4\n", callVar)
	b.WriteString("\tMOVV (R4), R4\n")
	b.WriteString("\tMOVV R3, R5\n")
	b.WriteString("\tMOVV R0, R7\n")
	b.WriteString("\tJAL crosscall2(SB)\n")

	// Marshal return value back to LP64D.
	emitLOONG64MarshalReturn(b, plan, 0, savedSretOff)

	fmt.Fprintf(b, "\tMOVV %d(R3), R1\n", savedRAOff)
	fmt.Fprintf(b, "\tMOVV %d(R3), R30\n", savedR30Off)
	fmt.Fprintf(b, "\tADDV $%d, R3\n", cbStack)
	b.WriteString("\tRET\n\n")
}

func emitLOONG64LeafGetter(b *bytes.Buffer, lg spec.LeafGetterSpec) {
	sym := "_c0_leaf_" + lg.Name + "<>"
	abi0 := "·_c0_leaf_" + lg.Name + "_abi0"
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	if lg.Result.ABI.IsFloat() {
		emitLOONG64LoadPieceToFP(b, "R4", lg.FieldOffset, lg.Result.ABI.Size, "F0")
	} else {
		signExt := lg.Result.ABI.IsSignedSubWord() || lg.Result.ABI.Kind == abi.Int32 || lg.Result.ABI.Kind == abi.Uint32
		emitLOONG64LoadPieceToGP(b, "R4", lg.FieldOffset, lg.Result.ABI.Size, signExt, "R4", "R12")
	}
	b.WriteString("\tRET\n\n")
}

func emitLOONG64LeafNoop(b *bytes.Buffer, ln spec.LeafNoopSpec) {
	sym := "_c0_noop_" + ln.Name + "<>"
	abi0 := "·_c0_noop_" + ln.Name + "_abi0"
	emitAsmHeader(b, abi0, sym, "NOSPLIT|NOFRAME", "$0-0")
	b.WriteString("\tRET\n\n")
}

// --- Low-level LoongArch 64 transfer helpers ---

func emitLOONG64LoadIncomingArgs(b *bytes.Buffer, plan *abi.CallbackPlan, cbFrameOff, inStackOff int64) {
	for i, pl := range plan.Params {
		dstBase := cbFrameOff + plan.Frame.ParamOffs[i]
		if pl.Mode == abi.PassIndirect {
			srcPtr := "R13"
			if pl.PtrDest.OnStack {
				fmt.Fprintf(b, "\tMOVV %d(R3), R13\n", inStackOff+pl.PtrDest.StackOff)
			} else {
				srcPtr = pl.PtrDest.Reg.String()
			}
			emitLOONG64CopyMem(b, srcPtr, 0, "R3", dstBase, pl.Type.Size)
			continue
		}
		for _, pc := range pl.Pieces {
			if pc.OnStack {
				emitLOONG64LoadPieceToGP(b, "R3", inStackOff+pc.StackOff, pc.Size, false, "R12", "R13")
				emitLOONG64StoreGPToMem(b, "R12", "R3", dstBase+pc.Offset, pc.Size)
			} else if pc.Reg.IsFP() {
				emitLOONG64StoreFPToMem(b, pc.Reg.String(), "R3", dstBase+pc.Offset, pc.Size)
			} else {
				emitLOONG64StoreGPToMem(b, pc.Reg.String(), "R3", dstBase+pc.Offset, pc.Size)
			}
		}
	}
}

func emitLOONG64MarshalReturn(b *bytes.Buffer, plan *abi.CallbackPlan, cbFrameOff, savedSretOff int64) {
	switch plan.Result.Mode {
	case abi.RetDirect:
		for _, pc := range plan.Result.Pieces {
			if pc.Reg.IsFP() {
				emitLOONG64LoadPieceToFP(b, "R3", cbFrameOff+plan.Frame.RetOff+pc.Offset, pc.Size, pc.Reg.String())
			} else {
				emitLOONG64LoadPieceToGP(b, "R3", cbFrameOff+plan.Frame.RetOff+pc.Offset, pc.Size, pc.SignExt, pc.Reg.String(), "R12")
			}
		}
	case abi.RetIndirect:
		fmt.Fprintf(b, "\tMOVV %d(R3), R4\n", savedSretOff)
		emitLOONG64CopyMem(b, "R3", cbFrameOff+plan.Frame.RetOff, "R4", 0, plan.Result.Type.Size)
	}
}

func emitLOONG64LoadPieceToGP(b *bytes.Buffer, base string, off, size int64, signExt bool, dst, tmp string) {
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
		fmt.Fprintf(b, "\tMOVV %d(%s), %s\n", off, base, dst)
	default:
		fmt.Fprintf(b, "\tMOVV R0, %s\n", dst)
		for k := size - 1; k >= 0; k-- {
			if k < size-1 {
				fmt.Fprintf(b, "\tSLLV $8, %s, %s\n", dst, dst)
			}
			fmt.Fprintf(b, "\tMOVBU %d(%s), %s\n", off+k, base, tmp)
			fmt.Fprintf(b, "\tOR %s, %s, %s\n", tmp, dst, dst)
		}
	}
}

func emitLOONG64StoreGPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	switch size {
	case 1:
		fmt.Fprintf(b, "\tMOVB %s, %d(%s)\n", src, off, base)
	case 2:
		fmt.Fprintf(b, "\tMOVH %s, %d(%s)\n", src, off, base)
	case 4:
		fmt.Fprintf(b, "\tMOVW %s, %d(%s)\n", src, off, base)
	case 8:
		fmt.Fprintf(b, "\tMOVV %s, %d(%s)\n", src, off, base)
	default:
		if src != "R12" {
			fmt.Fprintf(b, "\tMOVV %s, R12\n", src)
		}
		for k := range size {
			fmt.Fprintf(b, "\tMOVB R12, %d(%s)\n", off+k, base)
			if k < size-1 {
				b.WriteString("\tSRLV $8, R12, R12\n")
			}
		}
	}
}

func emitLOONG64LoadPieceToFP(b *bytes.Buffer, base string, off, size int64, dst string) {
	if size <= 4 {
		fmt.Fprintf(b, "\tMOVF %d(%s), %s\n", off, base, dst)
	} else {
		fmt.Fprintf(b, "\tMOVD %d(%s), %s\n", off, base, dst)
	}
}

func emitLOONG64StoreFPToMem(b *bytes.Buffer, src, base string, off, size int64) {
	if size <= 4 {
		fmt.Fprintf(b, "\tMOVF %s, %d(%s)\n", src, off, base)
	} else {
		fmt.Fprintf(b, "\tMOVD %s, %d(%s)\n", src, off, base)
	}
}

func emitLOONG64CopyMem(b *bytes.Buffer, srcBase string, srcOff int64, dstBase string, dstOff int64, size int64) {
	var cur int64
	for cur+8 <= size {
		fmt.Fprintf(b, "\tMOVV %d(%s), R12\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVV R12, %d(%s)\n", dstOff+cur, dstBase)
		cur += 8
	}
	if cur+4 <= size {
		fmt.Fprintf(b, "\tMOVWU %d(%s), R12\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVW R12, %d(%s)\n", dstOff+cur, dstBase)
		cur += 4
	}
	if cur+2 <= size {
		fmt.Fprintf(b, "\tMOVHU %d(%s), R12\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVH R12, %d(%s)\n", dstOff+cur, dstBase)
		cur += 2
	}
	if cur < size {
		fmt.Fprintf(b, "\tMOVBU %d(%s), R12\n", srcOff+cur, srcBase)
		fmt.Fprintf(b, "\tMOVB R12, %d(%s)\n", dstOff+cur, dstBase)
	}
}
