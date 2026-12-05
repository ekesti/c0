package abi

// AAPCS64 lowering (Linux, Android, Darwin, iOS, and Windows arm64).
// Handles Apple DarwinPCS (darwin/arm64 and ios/arm64) sub-word stack-packing
// and 16-byte register-alignment deviations explicitly.

var (
	arm64GPRegs = [...]Reg{RegA0, RegA1, RegA2, RegA3, RegA4, RegA5, RegA6, RegA7}
	arm64FPRegs = [...]Reg{RegF0, RegF1, RegF2, RegF3, RegF4, RegF5, RegF6, RegF7}
)

func lowerAAPCS64(target Target, conv CallConv, params []*Type, res *Type) (locs []ParamLoc, ret RetLoc, stackBytes int64) {
	ret = classifyAAPCS64Return(target, conv, res)

	gpIdx := 0
	fpIdx := 0
	var stackOff int64
	locs = make([]ParamLoc, len(params))

	for i, p := range params {
		// On Windows ARM64, MSVC COM/C++ member functions returning an aggregate
		// keep `this` in X0 (R0) and pass hidden `sret` in X1 (R1).
		if ret.Mode == RetIndirect && ret.SRetReg == RegA1 && i == 1 {
			gpIdx++
		}
		// 1. Scalar floating-point
		if p.IsFloat() {
			if fpIdx < len(arm64FPRegs) {
				locs[i] = ParamLoc{
					Type:   p,
					Mode:   PassDirect,
					Pieces: []Piece{{Offset: 0, Size: p.Size, Reg: arm64FPRegs[fpIdx]}},
				}
				fpIdx++
			} else {
				locs[i] = passAAPCS64OnStack(p, &stackOff, target.IsApple())
			}
			continue
		}

		// 2. Scalar integer / pointer / bool
		if p.IsInteger() {
			if gpIdx < len(arm64GPRegs) {
				locs[i] = ParamLoc{
					Type:   p,
					Mode:   PassDirect,
					Pieces: []Piece{{Offset: 0, Size: p.Size, Reg: arm64GPRegs[gpIdx]}},
				}
				gpIdx++
			} else {
				locs[i] = passAAPCS64OnStack(p, &stackOff, target.IsApple())
			}
			continue
		}

		// 3. HFA (1..4 homogeneous float32 or float64 fields)
		if elemKind, count, ok := p.HFA(); ok {
			elemSize := int64(4)
			if elemKind == Float64 {
				elemSize = 8
			}
			if fpIdx+count <= len(arm64FPRegs) {
				pieces := make([]Piece, count)
				for k := range count {
					pieces[k] = Piece{
						Offset: int64(k) * elemSize,
						Size:   elemSize,
						Reg:    arm64FPRegs[fpIdx],
					}
					fpIdx++
				}
				locs[i] = ParamLoc{
					Type:   p,
					Mode:   PassDirect,
					Pieces: pieces,
				}
			} else {
				// AAPCS64 C.3: exhaust remaining FP regs when an HFA spills to stack.
				fpIdx = len(arm64FPRegs)
				locs[i] = passAAPCS64OnStack(p, &stackOff, target.IsApple())
			}
			continue
		}

		// 4. Non-HFA composite > 16 bytes: pass by hidden pointer to caller copy.
		if p.Size > 16 {
			var ptrDest Piece
			if gpIdx < len(arm64GPRegs) {
				ptrDest = Piece{Offset: 0, Size: 8, Reg: arm64GPRegs[gpIdx]}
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

		// 5. Non-HFA composite <= 16 bytes: pass in 1 or 2 GP registers.
		nRegs := int((p.Size + 7) / 8)
		if !target.IsApple() && p.Align == 16 && gpIdx%2 == 1 {
			// Standard AAPCS64 C.10 aligns 16B-aligned composites to an even register.
			gpIdx++
		}
		if gpIdx+nRegs <= len(arm64GPRegs) {
			pieces := make([]Piece, 0, nRegs)
			for off := int64(0); off < p.Size; off += 8 {
				pieces = append(pieces, Piece{
					Offset: off,
					Size:   pieceWidth(p.Size, off),
					Reg:    arm64GPRegs[gpIdx],
				})
				gpIdx++
			}
			locs[i] = ParamLoc{
				Type:   p,
				Mode:   PassDirect,
				Pieces: pieces,
			}
		} else {
			gpIdx = len(arm64GPRegs)
			// Even on DarwinPCS, non-HFA composites <= 16B are coerced to i64/[2 x i64]/i128
			// and take 8-byte aligned, 8-byte-multiple stack slots.
			locs[i] = passAAPCS64OnStack(p, &stackOff, false)
		}
	}

	return locs, ret, alignUp(stackOff, 8)
}

func classifyAAPCS64Return(target Target, conv CallConv, res *Type) RetLoc {
	if res.IsVoid() {
		return RetLoc{Type: res, Mode: RetVoid}
	}
	if res.IsFloat() {
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: []Piece{{Offset: 0, Size: res.Size, Reg: RegF0}},
		}
	}
	if res.IsInteger() {
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: []Piece{{Offset: 0, Size: res.Size, Reg: RegA0}},
		}
	}
	// Microsoft ARM64 ABI: C++/COM instance methods returning any UDT/aggregate
	// pass a hidden sret pointer in X1 (after `this` in X0) and return it in X0.
	if target.IsWindows() && conv == ConvCOM {
		return RetLoc{
			Type:    res,
			Mode:    RetIndirect,
			SRetReg: RegA1,
		}
	}
	if elemKind, count, ok := res.HFA(); ok {
		elemSize := int64(4)
		if elemKind == Float64 {
			elemSize = 8
		}
		pieces := make([]Piece, count)
		for k := range count {
			pieces[k] = Piece{
				Offset: int64(k) * elemSize,
				Size:   elemSize,
				Reg:    arm64FPRegs[k],
			}
		}
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: pieces,
		}
	}
	if res.Size > 16 {
		return RetLoc{
			Type:    res,
			Mode:    RetIndirect,
			SRetReg: RegA8,
		}
	}
	pieces := make([]Piece, 0, 2)
	for off := int64(0); off < res.Size; off += 8 {
		pieces = append(pieces, Piece{
			Offset: off,
			Size:   pieceWidth(res.Size, off),
			Reg:    arm64GPRegs[off/8],
		})
	}
	return RetLoc{
		Type:   res,
		Mode:   RetDirect,
		Pieces: pieces,
	}
}

func passAAPCS64OnStack(t *Type, stackOff *int64, packSubWord bool) ParamLoc {
	align := t.Align
	slotSize := t.Size
	if !packSubWord {
		// Standard AAPCS64 (and non-HFA composites on DarwinPCS) widen stack slots
		// to at least 8 bytes.
		if align < 8 {
			align = 8
		}
		slotSize = alignUp(t.Size, 8)
	}
	*stackOff = alignUp(*stackOff, align)
	base := *stackOff
	pieces := make([]Piece, 0, (t.Size+7)/8)
	for off := int64(0); off < t.Size; off += 8 {
		pieces = append(pieces, Piece{
			Offset:   off,
			Size:     pieceWidth(t.Size, off),
			OnStack:  true,
			StackOff: base + off,
		})
	}
	*stackOff += slotSize
	return ParamLoc{
		Type:   t,
		Mode:   PassDirect,
		Pieces: pieces,
	}
}
