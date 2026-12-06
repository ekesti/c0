package abi

// LP64D calling convention lowering shared by RISC-V 64 (linux/riscv64) and
// LoongArch 64 (linux/loong64).
//
// Both psABIs define XLEN=64, FLEN=64, 8 integer argument registers (a0..a7),
// 8 floating-point argument registers (fa0..fa7), 2 integer return registers
// (a0..a1), 2 floating-point return registers (fa0..fa1), indirect return via
// hidden pointer in a0, scalar float spill to GP registers before stack,
// flattened struct/array hardware-FP classification (1F, 2F, or 1F+1I),
// 16-byte even-register alignment, and register-stack splitting when only a7
// remains for a 2-eightbyte integer aggregate.

var (
	riscv64GPRegs = [8]Reg{RegRV_A0, RegRV_A1, RegRV_A2, RegRV_A3, RegRV_A4, RegRV_A5, RegRV_A6, RegRV_A7}
	riscv64FPRegs = [8]Reg{RegRV_FA0, RegRV_FA1, RegRV_FA2, RegRV_FA3, RegRV_FA4, RegRV_FA5, RegRV_FA6, RegRV_FA7}

	loong64GPRegs = [8]Reg{RegLA_A0, RegLA_A1, RegLA_A2, RegLA_A3, RegLA_A4, RegLA_A5, RegLA_A6, RegLA_A7}
	loong64FPRegs = [8]Reg{RegLA_FA0, RegLA_FA1, RegLA_FA2, RegLA_FA3, RegLA_FA4, RegLA_FA5, RegLA_FA6, RegLA_FA7}
)

type lp64dLeaf struct {
	kind   Kind
	offset int64
	size   int64
}

func (l lp64dLeaf) isFloat() bool {
	return l.kind == Float32 || l.kind == Float64
}

// lp64dNeedsSignExt reports whether a scalar integer narrower than 64 bits
// must be sign-extended to 64 bits in GP registers under LP64D (both RISC-V
// and LoongArch sign-extend int8, int16, int32, and uint32 to XLEN).
func lp64dNeedsSignExt(k Kind) bool {
	return k == Int8 || k == Int16 || k == Int32 || k == Uint32
}

// flattenLP64D recursively flattens nested structs and arrays into scalar
// leaves, ignoring zero-size fields, and returns ok=false once more than 2
// leaves are found (since hardware FP passing only applies to <= 2 leaves).
func flattenLP64D(t *Type, base int64, leaves *[]lp64dLeaf) bool {
	if t == nil || t.Size == 0 {
		return true
	}
	switch t.Kind {
	case Struct:
		for _, f := range t.Fields {
			if !flattenLP64D(f.Type, base+f.Offset, leaves) {
				return false
			}
		}
		return true
	case Array:
		if t.Len == 0 {
			return true
		}
		for i := range t.Len {
			if !flattenLP64D(t.Elem, base+i*t.Elem.Size, leaves) {
				return false
			}
		}
		return true
	default:
		if len(*leaves) >= 2 {
			return false
		}
		*leaves = append(*leaves, lp64dLeaf{
			kind:   t.Kind,
			offset: base,
			size:   t.Size,
		})
		return true
	}
}

// classifyLP64DFP returns the flattened leaves and counts of float and integer
// leaves if t qualifies for the LP64D hardware floating-point calling convention
// (1 float, 2 floats, or 1 float + 1 integer in either order).
func classifyLP64DFP(t *Type) (leaves []lp64dLeaf, nFloat, nInt int, ok bool) {
	if t == nil || (t.Kind != Struct && t.Kind != Array) || t.Size == 0 || t.Size > 16 {
		return nil, 0, 0, false
	}
	leaves = make([]lp64dLeaf, 0, 2)
	if !flattenLP64D(t, 0, &leaves) || len(leaves) == 0 {
		return nil, 0, 0, false
	}
	for _, l := range leaves {
		if l.isFloat() {
			nFloat++
		} else {
			nInt++
		}
	}
	switch {
	case nInt == 0 && (nFloat == 1 || nFloat == 2):
		return leaves, nFloat, 0, true
	case nInt == 1 && nFloat == 1:
		return leaves, 1, 1, true
	default:
		return nil, 0, 0, false
	}
}

func lp64dRegsFor(target Target) (gpRegs, fpRegs [8]Reg) {
	if target.IsLOONG64() {
		return loong64GPRegs, loong64FPRegs
	}
	return riscv64GPRegs, riscv64FPRegs
}

func lowerLP64D(target Target, params []*Type, res *Type) (locs []ParamLoc, ret RetLoc, stackBytes int64) {
	gpRegs, fpRegs := lp64dRegsFor(target)
	ret = classifyLP64DReturn(gpRegs, fpRegs, res)

	gpIdx := 0
	fpIdx := 0
	if ret.Mode == RetIndirect {
		// Hidden sret pointer occupies a0.
		gpIdx = 1
	}

	var stackOff int64
	locs = make([]ParamLoc, len(params))

	for i, p := range params {
		// 1. Scalar floating-point: fa0..fa7 -> a0..a7 -> stack.
		if p.IsFloat() {
			switch {
			case fpIdx < len(fpRegs):
				locs[i] = ParamLoc{
					Type:   p,
					Mode:   PassDirect,
					Pieces: []Piece{{Offset: 0, Size: p.Size, Reg: fpRegs[fpIdx]}},
				}
				fpIdx++
			case gpIdx < len(gpRegs):
				locs[i] = ParamLoc{
					Type:   p,
					Mode:   PassDirect,
					Pieces: []Piece{{Offset: 0, Size: p.Size, Reg: gpRegs[gpIdx]}},
				}
				gpIdx++
			default:
				locs[i] = passLP64DScalarOnStack(p, &stackOff)
			}
			continue
		}

		// 2. Scalar integer / pointer / bool: a0..a7 -> stack.
		if p.IsInteger() {
			if gpIdx < len(gpRegs) {
				locs[i] = ParamLoc{
					Type: p,
					Mode: PassDirect,
					Pieces: []Piece{{
						Offset:  0,
						Size:    p.Size,
						Reg:     gpRegs[gpIdx],
						SignExt: lp64dNeedsSignExt(p.Kind),
					}},
				}
				gpIdx++
			} else {
				locs[i] = passLP64DScalarOnStack(p, &stackOff)
			}
			continue
		}

		// 3. Composite > 16 bytes: pass by reference (pointer in a0..a7 or stack).
		if p.Size > 16 {
			var ptrDest Piece
			if gpIdx < len(gpRegs) {
				ptrDest = Piece{Offset: 0, Size: 8, Reg: gpRegs[gpIdx]}
				gpIdx++
			} else {
				stackOff = alignUp(stackOff, 8)
				ptrDest = Piece{Offset: 0, Size: 8, OnStack: true, StackOff: stackOff}
				stackOff += 8
			}
			locs[i] = ParamLoc{
				Type:     p,
				Mode:     PassIndirect,
				PtrDest:  ptrDest,
				CopySize: p.Size,
			}
			continue
		}

		// 4. Composite <= 16 bytes: try LP64D hardware FP flattening first.
		if leaves, nFloat, nInt, ok := classifyLP64DFP(p); ok &&
			fpIdx+nFloat <= len(fpRegs) && gpIdx+nInt <= len(gpRegs) {
			pieces := make([]Piece, len(leaves))
			for k, l := range leaves {
				if l.isFloat() {
					pieces[k] = Piece{Offset: l.offset, Size: l.size, Reg: fpRegs[fpIdx]}
					fpIdx++
				} else {
					pieces[k] = Piece{
						Offset:  l.offset,
						Size:    l.size,
						Reg:     gpRegs[gpIdx],
						SignExt: lp64dNeedsSignExt(l.kind),
					}
					gpIdx++
				}
			}
			locs[i] = ParamLoc{
				Type:   p,
				Mode:   PassDirect,
				Pieces: pieces,
			}
			continue
		}

		// 5. Composite <= 16 bytes: integer calling convention (1 or 2 eightbytes,
		// with 16B-aligned even-register alignment and a7+stack splitting).
		if p.Align == 16 && gpIdx%2 == 1 {
			gpIdx++
		}
		nWords := int((p.Size + 7) / 8)
		pieces := make([]Piece, 0, nWords)
		if gpIdx == len(gpRegs) {
			// Entire aggregate goes on stack (align to max(Align, 8)).
			align := max(p.Align, 8)
			stackOff = alignUp(stackOff, align)
			for off := int64(0); off < p.Size; off += 8 {
				pieces = append(pieces, Piece{
					Offset:   off,
					Size:     pieceWidth(p.Size, off),
					OnStack:  true,
					StackOff: stackOff,
				})
				stackOff += 8
			}
		} else {
			for off := int64(0); off < p.Size; off += 8 {
				w := pieceWidth(p.Size, off)
				if gpIdx < len(gpRegs) {
					pieces = append(pieces, Piece{
						Offset: off,
						Size:   w,
						Reg:    gpRegs[gpIdx],
					})
					gpIdx++
				} else {
					stackOff = alignUp(stackOff, 8)
					pieces = append(pieces, Piece{
						Offset:   off,
						Size:     w,
						OnStack:  true,
						StackOff: stackOff,
					})
					stackOff += 8
				}
			}
		}
		locs[i] = ParamLoc{
			Type:   p,
			Mode:   PassDirect,
			Pieces: pieces,
		}
	}

	return locs, ret, alignUp(stackOff, 8)
}

func classifyLP64DReturn(gpRegs, fpRegs [8]Reg, res *Type) RetLoc {
	if res.IsVoid() {
		return RetLoc{Type: res, Mode: RetVoid}
	}
	if res.IsFloat() {
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: []Piece{{Offset: 0, Size: res.Size, Reg: fpRegs[0]}},
		}
	}
	if res.IsInteger() {
		return RetLoc{
			Type: res,
			Mode: RetDirect,
			Pieces: []Piece{{
				Offset:  0,
				Size:    res.Size,
				Reg:     gpRegs[0],
				SignExt: lp64dNeedsSignExt(res.Kind),
			}},
		}
	}
	if res.Size > 16 {
		return RetLoc{
			Type:    res,
			Mode:    RetIndirect,
			SRetReg: gpRegs[0],
		}
	}
	if leaves, _, _, ok := classifyLP64DFP(res); ok {
		pieces := make([]Piece, len(leaves))
		fi, gi := 0, 0
		for k, l := range leaves {
			if l.isFloat() {
				pieces[k] = Piece{Offset: l.offset, Size: l.size, Reg: fpRegs[fi]}
				fi++
			} else {
				pieces[k] = Piece{
					Offset:  l.offset,
					Size:    l.size,
					Reg:     gpRegs[gi],
					SignExt: lp64dNeedsSignExt(l.kind),
				}
				gi++
			}
		}
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: pieces,
		}
	}
	pieces := make([]Piece, 0, 2)
	for off := int64(0); off < res.Size; off += 8 {
		pieces = append(pieces, Piece{
			Offset: off,
			Size:   pieceWidth(res.Size, off),
			Reg:    gpRegs[off/8],
		})
	}
	return RetLoc{
		Type:   res,
		Mode:   RetDirect,
		Pieces: pieces,
	}
}

func passLP64DScalarOnStack(t *Type, stackOff *int64) ParamLoc {
	*stackOff = alignUp(*stackOff, 8)
	base := *stackOff
	*stackOff += 8
	return ParamLoc{
		Type: t,
		Mode: PassDirect,
		Pieces: []Piece{{
			Offset:   0,
			Size:     t.Size,
			OnStack:  true,
			StackOff: base,
			SignExt:  lp64dNeedsSignExt(t.Kind),
		}},
	}
}
