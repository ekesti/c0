package abi

import "fmt"

// Reg names a physical ABI register in Plan 9 assembly syntax.
type Reg uint8

const (
	RegNone Reg = iota

	// AMD64 GP registers
	RegAX
	RegCX
	RegDX
	RegSI
	RegDI
	RegR8
	RegR9

	// AMD64 XMM registers
	RegX0
	RegX1
	RegX2
	RegX3
	RegX4
	RegX5
	RegX6
	RegX7

	// ARM64 GP registers
	RegA0
	RegA1
	RegA2
	RegA3
	RegA4
	RegA5
	RegA6
	RegA7
	RegA8 // Indirect result location register (X8 / R8)

	// ARM64 FP/SIMD registers
	RegF0
	RegF1
	RegF2
	RegF3
	RegF4
	RegF5
	RegF6
	RegF7

	// RISC-V 64 GP registers (a0..a7 = X10..X17)
	RegRV_A0
	RegRV_A1
	RegRV_A2
	RegRV_A3
	RegRV_A4
	RegRV_A5
	RegRV_A6
	RegRV_A7

	// RISC-V 64 FP registers (fa0..fa7 = F10..F17)
	RegRV_FA0
	RegRV_FA1
	RegRV_FA2
	RegRV_FA3
	RegRV_FA4
	RegRV_FA5
	RegRV_FA6
	RegRV_FA7

	// LoongArch 64 GP registers (a0..a7 = R4..R11)
	RegLA_A0
	RegLA_A1
	RegLA_A2
	RegLA_A3
	RegLA_A4
	RegLA_A5
	RegLA_A6
	RegLA_A7

	// LoongArch 64 FP registers (fa0..fa7 = F0..F7)
	RegLA_FA0
	RegLA_FA1
	RegLA_FA2
	RegLA_FA3
	RegLA_FA4
	RegLA_FA5
	RegLA_FA6
	RegLA_FA7
)

var regNames = [...]string{
	RegNone:   "<none>",
	RegAX:     "AX",
	RegCX:     "CX",
	RegDX:     "DX",
	RegSI:     "SI",
	RegDI:     "DI",
	RegR8:     "R8",
	RegR9:     "R9",
	RegX0:     "X0",
	RegX1:     "X1",
	RegX2:     "X2",
	RegX3:     "X3",
	RegX4:     "X4",
	RegX5:     "X5",
	RegX6:     "X6",
	RegX7:     "X7",
	RegA0:     "R0",
	RegA1:     "R1",
	RegA2:     "R2",
	RegA3:     "R3",
	RegA4:     "R4",
	RegA5:     "R5",
	RegA6:     "R6",
	RegA7:     "R7",
	RegA8:     "R8",
	RegF0:     "F0",
	RegF1:     "F1",
	RegF2:     "F2",
	RegF3:     "F3",
	RegF4:     "F4",
	RegF5:     "F5",
	RegF6:     "F6",
	RegF7:     "F7",
	RegRV_A0:  "X10",
	RegRV_A1:  "X11",
	RegRV_A2:  "X12",
	RegRV_A3:  "X13",
	RegRV_A4:  "X14",
	RegRV_A5:  "X15",
	RegRV_A6:  "X16",
	RegRV_A7:  "X17",
	RegRV_FA0: "F10",
	RegRV_FA1: "F11",
	RegRV_FA2: "F12",
	RegRV_FA3: "F13",
	RegRV_FA4: "F14",
	RegRV_FA5: "F15",
	RegRV_FA6: "F16",
	RegRV_FA7: "F17",
	RegLA_A0:  "R4",
	RegLA_A1:  "R5",
	RegLA_A2:  "R6",
	RegLA_A3:  "R7",
	RegLA_A4:  "R8",
	RegLA_A5:  "R9",
	RegLA_A6:  "R10",
	RegLA_A7:  "R11",
	RegLA_FA0: "F0",
	RegLA_FA1: "F1",
	RegLA_FA2: "F2",
	RegLA_FA3: "F3",
	RegLA_FA4: "F4",
	RegLA_FA5: "F5",
	RegLA_FA6: "F6",
	RegLA_FA7: "F7",
}

func (r Reg) String() string {
	if int(r) < len(regNames) {
		return regNames[r]
	}
	return fmt.Sprintf("Reg(%d)", r)
}

func (r Reg) IsFP() bool {
	return (r >= RegX0 && r <= RegX7) ||
		(r >= RegF0 && r <= RegF7) ||
		(r >= RegRV_FA0 && r <= RegRV_FA7) ||
		(r >= RegLA_FA0 && r <= RegLA_FA7)
}

// Piece locates one contiguous slice of a parameter or return value in a
// register or stack slot.
type Piece struct {
	Offset   int64 // Byte offset within the Go value
	Size     int64 // Byte width to transfer (1, 2, 4, or 8)
	Reg      Reg   // Target/source register (RegNone if OnStack)
	OnStack  bool
	StackOff int64 // Byte offset from SP at call site (includes Win64 shadow space)
	SignExt  bool  // Sign-extend sub-64-bit integer value into GP register (LP64D)
}

// PassMode specifies whether a parameter value is transferred directly or via a
// caller-allocated indirect copy.
type PassMode uint8

const (
	PassDirect PassMode = iota
	PassIndirect
)

// ParamLoc describes how one parameter is passed across the C ABI boundary.
type ParamLoc struct {
	Type     *Type
	Mode     PassMode
	Pieces   []Piece // Used when Mode == PassDirect
	PtrDest  Piece   // Used when Mode == PassIndirect (where the pointer goes)
	CopyOff  int64   // Caller g0-stack copy offset (for PassIndirect in CallPlan)
	CopySize int64
}

// RetMode specifies how a return value is transferred back from C.
type RetMode uint8

const (
	RetVoid RetMode = iota
	RetDirect
	RetIndirect
)

// RetLoc describes how a return value is returned across the C ABI boundary.
type RetLoc struct {
	Type    *Type
	Mode    RetMode
	Pieces  []Piece // Used when Mode == RetDirect
	SRetReg Reg     // Hidden sret pointer register when Mode == RetIndirect
}

// FrameLayout describes the Go-side call/callback frame struct offsets and the
// assembly stub's stack allocation on the g0/C stack.
type FrameLayout struct {
	ParamOffs     []int64 // Offset of each param in Go frame
	RetOff        int64   // Offset of return value in Go frame (-1 if void)
	ErrnoOff      int64   // Offset of errno uintptr in Go frame (-1 if unused)
	FrameSize     int64   // Total byte size of Go frame struct
	ShadowBytes   int64   // 32 on Win64 amd64, 0 elsewhere
	StackArgBytes int64   // Outbound stack args region size (after shadow space)
	SavedFrameOff int64   // Offset on asm stack storing &frame across CALL
	AsmFrameSize  int64   // 16-byte aligned total asm stack allocation
}

// CallPlan is the complete lowered ABI plan for one Go->C call signature.
type CallPlan struct {
	Target       Target
	Conv         CallConv
	Params       []ParamLoc
	Result       RetLoc
	Frame        FrameLayout
	NumXMMRegs   int // SysV AMD64 variadic AL count
	CaptureErrno bool
}

// CallbackPlan is the complete lowered ABI plan for one C->Go callback.
type CallbackPlan struct {
	Target Target
	Conv   CallConv
	Params []ParamLoc
	Result RetLoc
	Frame  FrameLayout
}

// Signature describes the canonical ABI signature of a foreign function or callback.
type Signature struct {
	Params       []*Type
	Result       *Type
	CaptureErrno bool
}

// LowerCall computes the complete ABI plan for a Go->C call on target.
func LowerCall(target Target, conv CallConv, sig Signature) (*CallPlan, error) {
	params, retLoc, stackBytes, numXMM, res, err := lowerRaw(target, conv, sig)
	if err != nil {
		return nil, err
	}
	frame := computeCallFrame(target, sig.Params, res, sig.CaptureErrno, params, stackBytes)
	return &CallPlan{
		Target:       target,
		Conv:         conv,
		Params:       params,
		Result:       retLoc,
		Frame:        frame,
		NumXMMRegs:   numXMM,
		CaptureErrno: sig.CaptureErrno,
	}, nil
}

// LowerCallback computes the complete ABI plan for a C->Go callback on target.
func LowerCallback(target Target, conv CallConv, sig Signature) (*CallbackPlan, error) {
	params, retLoc, stackBytes, _, res, err := lowerRaw(target, conv, sig)
	if err != nil {
		return nil, err
	}
	frame := layoutGoFrame(0, 1, sig.Params, res, false, stackBytes)
	return &CallbackPlan{
		Target: target,
		Conv:   conv,
		Params: params,
		Result: retLoc,
		Frame:  frame,
	}, nil
}

func lowerRaw(target Target, conv CallConv, sig Signature) (params []ParamLoc, retLoc RetLoc, stackBytes int64, numXMM int, res *Type, err error) {
	if err = target.Validate(); err != nil {
		return nil, RetLoc{}, 0, 0, nil, err
	}
	res = sig.Result
	if res == nil {
		res = VoidType()
	}
	if err = validateSig(target, conv, sig.Params, res); err != nil {
		return nil, RetLoc{}, 0, 0, nil, err
	}
	switch {
	case target.IsAMD64() && !target.IsWindows():
		params, retLoc, stackBytes, numXMM = lowerSysVAMD64(sig.Params, res)
	case target.IsAMD64() && target.IsWindows():
		params, retLoc, stackBytes = lowerWin64AMD64(conv, sig.Params, res)
	case target.IsARM64():
		params, retLoc, stackBytes = lowerAAPCS64(target, conv, sig.Params, res)
	case target.IsLP64D():
		params, retLoc, stackBytes = lowerLP64D(target, sig.Params, res)
	default:
		return nil, RetLoc{}, 0, 0, nil, fmt.Errorf("abi: unsupported target %s", target)
	}
	return params, retLoc, stackBytes, numXMM, res, nil
}

func validateSig(target Target, conv CallConv, params []*Type, res *Type) error {
	for i, p := range params {
		if p == nil || p.IsVoid() {
			return fmt.Errorf("abi: parameter %d cannot be void", i)
		}
		if p.Size == 0 {
			return fmt.Errorf("abi: parameter %d (%s) has zero size", i, p.Name)
		}
	}
	if !res.IsVoid() && res.Size == 0 {
		return fmt.Errorf("abi: result (%s) has zero size", res.Name)
	}
	if conv == ConvCOM && len(params) == 0 {
		return fmt.Errorf("abi: COM method must have at least one parameter (this)")
	}
	if conv == ConvObjC && len(params) < 2 {
		return fmt.Errorf("abi: ObjC method must have at least receiver and selector parameters")
	}
	if conv == ConvObjC && !target.IsApple() {
		return fmt.Errorf("abi: ObjC calling convention is only valid on darwin/ios, got %s", target)
	}
	return nil
}

// layoutGoFrame computes Go structs.HostLayout offsets for a call or callback frame.
func layoutGoFrame(startOff, minAlign int64, params []*Type, res *Type, captureErrno bool, stackArgBytes int64) FrameLayout {
	fl := FrameLayout{
		ParamOffs:     make([]int64, len(params)),
		RetOff:        -1,
		ErrnoOff:      -1,
		StackArgBytes: stackArgBytes,
	}
	off := startOff
	maxAlign := minAlign
	for i, p := range params {
		if p.Align > maxAlign {
			maxAlign = p.Align
		}
		off = alignUp(off, p.Align)
		fl.ParamOffs[i] = off
		off += p.Size
	}
	if !res.IsVoid() {
		if res.Align > maxAlign {
			maxAlign = res.Align
		}
		off = alignUp(off, res.Align)
		fl.RetOff = off
		off += res.Size
	}
	if captureErrno {
		off = alignUp(off, 8)
		fl.ErrnoOff = off
		off += 8
	}
	if off == 0 {
		off = 8
	}
	fl.FrameSize = alignUp(off, maxAlign)
	return fl
}

// computeCallFrame computes the Go call frame offsets (starting after fn uintptr at 0)
// and the g0-stack layout for the generated .s stub.
func computeCallFrame(target Target, params []*Type, res *Type, captureErrno bool, locs []ParamLoc, stackArgBytes int64) FrameLayout {
	fl := layoutGoFrame(8, 8, params, res, captureErrno, stackArgBytes)

	// Outbound g0-stack layout for the .s stub:
	//   [0 .. ShadowBytes)                      : Win64 32B shadow space (0 on Unix/arm64)
	//   [ShadowBytes .. ShadowBytes+StackArgs)  : outbound stack arguments
	//   [copy area]                             : PassIndirect caller copies (16B aligned)
	//   [SavedFrameOff .. SavedFrameOff+8)      : saved &frame across CALL
	//   (ARM64 NOFRAME also reserves top 16B for STP (R29, R30))
	if target.IsAMD64() && target.IsWindows() {
		fl.ShadowBytes = 32
	}
	asmOff := alignUp(fl.ShadowBytes+stackArgBytes, 16)
	for i := range locs {
		if locs[i].Mode != PassIndirect {
			continue
		}
		align := max(locs[i].Type.Align, 8)
		asmOff = alignUp(asmOff, align)
		locs[i].CopyOff = asmOff
		locs[i].CopySize = locs[i].Type.Size
		asmOff += locs[i].Type.Size
	}
	asmOff = alignUp(asmOff, 8)
	fl.SavedFrameOff = asmOff
	asmOff += 8

	if target.IsARM64() || target.IsLP64D() {
		asmOff = alignUp(asmOff, 16) + 16
	}
	fl.AsmFrameSize = alignUp(asmOff, 16)
	return fl
}
