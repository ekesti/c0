package abi

// System V AMD64 ABI lowering (Linux/macOS amd64).

type sysvClass uint8

const (
	sysvNoClass sysvClass = iota
	sysvSSE
	sysvInteger
	sysvMemory
)

var (
	sysvGPRegs  = [...]Reg{RegDI, RegSI, RegDX, RegCX, RegR8, RegR9}
	sysvFPRegs  = [...]Reg{RegX0, RegX1, RegX2, RegX3, RegX4, RegX5, RegX6, RegX7}
	sysvRetGP   = [...]Reg{RegAX, RegDX}
	sysvRetFP   = [...]Reg{RegX0, RegX1}
)

func lowerSysVAMD64(params []*Type, res *Type) (locs []ParamLoc, ret RetLoc, stackBytes int64, numXMM int) {
	gpIdx := 0
	fpIdx := 0
	var stackOff int64

	// Classify return value first: hidden sret consumes DI (gpIdx = 0).
	ret = classifySysVReturn(res)
	if ret.Mode == RetIndirect {
		gpIdx++
	}

	locs = make([]ParamLoc, len(params))
	for i, p := range params {
		classes := classifySysVType(p)
		if len(classes) == 1 && classes[0] == sysvMemory {
			locs[i] = passSysVOnStack(p, &stackOff)
			continue
		}

		needGP, needFP := 0, 0
		for _, c := range classes {
			if c == sysvInteger {
				needGP++
			} else if c == sysvSSE {
				needFP++
			}
		}

		// SysV ABI §3.2.3: all-or-nothing register allocation for multi-eightbyte values.
		if gpIdx+needGP > len(sysvGPRegs) || fpIdx+needFP > len(sysvFPRegs) {
			locs[i] = passSysVOnStack(p, &stackOff)
			continue
		}

		pieces := make([]Piece, 0, len(classes))
		for eb, c := range classes {
			off := int64(eb * 8)
			sz := pieceWidth(p.Size, off)
			var r Reg
			if c == sysvInteger {
				r = sysvGPRegs[gpIdx]
				gpIdx++
			} else {
				r = sysvFPRegs[fpIdx]
				fpIdx++
			}
			pieces = append(pieces, Piece{
				Offset: off,
				Size:   sz,
				Reg:    r,
			})
		}
		locs[i] = ParamLoc{
			Type:   p,
			Mode:   PassDirect,
			Pieces: pieces,
		}
	}

	return locs, ret, stackOff, fpIdx
}

func classifySysVReturn(res *Type) RetLoc {
	if res.IsVoid() {
		return RetLoc{Type: res, Mode: RetVoid}
	}
	classes := classifySysVType(res)
	if len(classes) == 1 && classes[0] == sysvMemory {
		return RetLoc{
			Type:    res,
			Mode:    RetIndirect,
			SRetReg: RegDI,
		}
	}
	gp, fp := 0, 0
	pieces := make([]Piece, 0, len(classes))
	for eb, c := range classes {
		off := int64(eb * 8)
		sz := pieceWidth(res.Size, off)
		var r Reg
		if c == sysvInteger {
			r = sysvRetGP[gp]
			gp++
		} else {
			r = sysvRetFP[fp]
			fp++
		}
		pieces = append(pieces, Piece{
			Offset: off,
			Size:   sz,
			Reg:    r,
		})
	}
	return RetLoc{
		Type:   res,
		Mode:   RetDirect,
		Pieces: pieces,
	}
}

func passSysVOnStack(t *Type, stackOff *int64) ParamLoc {
	align := t.Align
	if align < 8 {
		align = 8
	}
	*stackOff = alignUp(*stackOff, align)
	base := *stackOff
	nSlots := (t.Size + 7) / 8
	pieces := make([]Piece, 0, nSlots)
	for off := int64(0); off < t.Size; off += 8 {
		sz := pieceWidth(t.Size, off)
		pieces = append(pieces, Piece{
			Offset:   off,
			Size:     sz,
			OnStack:  true,
			StackOff: base + off,
		})
	}
	*stackOff += alignUp(t.Size, 8)
	return ParamLoc{
		Type:   t,
		Mode:   PassDirect,
		Pieces: pieces,
	}
}

// classifySysVType classifies t into 1 or 2 eightbytes, or [sysvMemory].
func classifySysVType(t *Type) []sysvClass {
	if t.Size > 16 {
		return []sysvClass{sysvMemory}
	}
	switch t.Kind {
	case Float32, Float64:
		return []sysvClass{sysvSSE}
	case Bool, Int8, Uint8, Int16, Uint16, Int32, Uint32, Int64, Uint64, Uintptr, Pointer:
		return []sysvClass{sysvInteger}
	}

	nEightbytes := int((t.Size + 7) / 8)
	classes := make([]sysvClass, nEightbytes)
	if !classifySysVComposite(t, 0, classes) {
		return []sysvClass{sysvMemory}
	}
	for _, c := range classes {
		if c == sysvMemory {
			return []sysvClass{sysvMemory}
		}
	}
	// If an eightbyte contained only padding (NO_CLASS), treat as INTEGER.
	for i, c := range classes {
		if c == sysvNoClass {
			classes[i] = sysvInteger
		}
	}
	return classes
}

func classifySysVComposite(t *Type, baseOff int64, classes []sysvClass) bool {
	switch t.Kind {
	case Bool, Int8, Uint8, Int16, Uint16, Int32, Uint32, Int64, Uint64, Uintptr, Pointer:
		if baseOff%t.Align != 0 {
			return false
		}
		eb := int(baseOff / 8)
		classes[eb] = mergeSysVClass(classes[eb], sysvInteger)
		return true
	case Float32, Float64:
		if baseOff%t.Align != 0 {
			return false
		}
		eb := int(baseOff / 8)
		classes[eb] = mergeSysVClass(classes[eb], sysvSSE)
		return true
	case Array:
		for i := range t.Len {
			if !classifySysVComposite(t.Elem, baseOff+i*t.Elem.Size, classes) {
				return false
			}
		}
		return true
	case Struct:
		for _, f := range t.Fields {
			if !classifySysVComposite(f.Type, baseOff+f.Offset, classes) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func mergeSysVClass(a, b sysvClass) sysvClass {
	if a == b {
		return a
	}
	if a == sysvNoClass {
		return b
	}
	if b == sysvNoClass {
		return a
	}
	if a == sysvMemory || b == sysvMemory {
		return sysvMemory
	}
	if a == sysvInteger || b == sysvInteger {
		return sysvInteger
	}
	return sysvSSE
}

// pieceWidth returns the exact transfer width (1, 2, 4, or 8) for a chunk
// starting at offset off within a value of totalSize bytes.
func pieceWidth(totalSize, off int64) int64 {
	rem := totalSize - off
	if rem >= 8 {
		return 8
	}
	switch rem {
	case 1, 2, 4:
		return rem
	case 3:
		// 3-byte remainder: caller/emitter handles via 2+1 or 4 within aligned struct;
		// round up to 4 when totalSize >= 4, or handle byte-by-byte via exact rem.
		return 3
	default:
		return rem
	}
}
