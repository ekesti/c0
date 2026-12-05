package abi

// Microsoft x64 (Win64 AMD64) ABI lowering, including the MSVC COM rule where
// member functions returning any aggregate keep `this` in RCX and place `sret` in RDX.

var (
	win64GPRegs = [...]Reg{RegCX, RegDX, RegR8, RegR9}
	win64FPRegs = [...]Reg{RegX0, RegX1, RegX2, RegX3}
)

const win64ShadowBytes = int64(32)

func lowerWin64AMD64(conv CallConv, params []*Type, res *Type) (locs []ParamLoc, ret RetLoc, stackBytes int64) {
	ret = classifyWin64Return(conv, res)

	slot := 0
	// For free C functions returning via sret, sret occupies slot 0 (RCX).
	if ret.Mode == RetIndirect && conv != ConvCOM {
		slot++
	}

	locs = make([]ParamLoc, len(params))
	for i, p := range params {
		// For COM methods returning via sret:
		//   param 0 (`this`) -> slot 0 (RCX)
		//   hidden `sret`    -> slot 1 (RDX)
		//   param 1..        -> slot 2.. (R8, R9, stack...)
		if conv == ConvCOM && ret.Mode == RetIndirect && i == 1 {
			slot++ // skip slot 1 (RDX) reserved for COM sret
		}

		isFloat := p.IsFloat()
		if p.Kind == Struct || p.Kind == Array {
			if !isWin64RegStructSize(p.Size) {
				locs[i] = ParamLoc{
					Type:     p,
					Mode:     PassIndirect,
					PtrDest:  win64SlotPiece(slot, 8, false),
					CopySize: p.Size,
				}
				slot++
				continue
			}
		}

		locs[i] = ParamLoc{
			Type:   p,
			Mode:   PassDirect,
			Pieces: []Piece{win64SlotPiece(slot, p.Size, isFloat)},
		}
		slot++
	}

	if slot > 4 {
		stackBytes = int64(slot-4) * 8
	}
	return locs, ret, stackBytes
}

func classifyWin64Return(conv CallConv, res *Type) RetLoc {
	if res.IsVoid() {
		return RetLoc{Type: res, Mode: RetVoid}
	}
	if res.IsFloat() {
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: []Piece{{Offset: 0, Size: res.Size, Reg: RegX0}},
		}
	}
	if res.IsInteger() {
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: []Piece{{Offset: 0, Size: res.Size, Reg: RegAX}},
		}
	}
	if conv != ConvCOM && isWin64RegStructSize(res.Size) {
		return RetLoc{
			Type:   res,
			Mode:   RetDirect,
			Pieces: []Piece{{Offset: 0, Size: res.Size, Reg: RegAX}},
		}
	}
	sretReg := RegCX
	if conv == ConvCOM {
		sretReg = RegDX
	}
	return RetLoc{
		Type:    res,
		Mode:    RetIndirect,
		SRetReg: sretReg,
	}
}

func win64SlotPiece(slot int, size int64, isFloat bool) Piece {
	if slot < 4 {
		r := win64GPRegs[slot]
		if isFloat {
			r = win64FPRegs[slot]
		}
		return Piece{
			Offset: 0,
			Size:   size,
			Reg:    r,
		}
	}
	return Piece{
		Offset:   0,
		Size:     size,
		OnStack:  true,
		StackOff: win64ShadowBytes + int64(slot-4)*8,
	}
}

func isWin64RegStructSize(sz int64) bool {
	return sz == 1 || sz == 2 || sz == 4 || sz == 8
}
