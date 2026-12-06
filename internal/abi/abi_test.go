package abi

import "testing"

func cgSizeType() *Type {
	return StructType("CGSize", []Field{
		{Name: "Width", Type: Float64Type()},
		{Name: "Height", Type: Float64Type()},
	})
}

func nsRectType() *Type {
	pt := StructType("NSPoint", []Field{
		{Name: "X", Type: Float64Type()},
		{Name: "Y", Type: Float64Type()},
	})
	return StructType("NSRect", []Field{
		{Name: "Origin", Type: pt},
		{Name: "Size", Type: cgSizeType()},
	})
}

func mtlViewportType() *Type {
	return StructType("MTLViewport", []Field{
		{Name: "OriginX", Type: Float64Type()},
		{Name: "OriginY", Type: Float64Type()},
		{Name: "Width", Type: Float64Type()},
		{Name: "Height", Type: Float64Type()},
		{Name: "ZNear", Type: Float64Type()},
		{Name: "ZFar", Type: Float64Type()},
	})
}

func mtlSizeType() *Type {
	return StructType("MTLSize", []Field{
		{Name: "Width", Type: Uint64Type()},
		{Name: "Height", Type: Uint64Type()},
		{Name: "Depth", Type: Uint64Type()},
	})
}

func frameRateRangeType() *Type {
	return StructType("CAFrameRateRange", []Field{
		{Name: "Minimum", Type: Float32Type()},
		{Name: "Maximum", Type: Float32Type()},
		{Name: "Preferred", Type: Float32Type()},
	})
}

func TestStructLayoutAndHFA(t *testing.T) {
	rect := nsRectType()
	if rect.Size != 32 || rect.Align != 8 {
		t.Fatalf("NSRect size/align = %d/%d, want 32/8", rect.Size, rect.Align)
	}
	kind, count, ok := rect.HFA()
	if !ok || kind != Float64 || count != 4 {
		t.Fatalf("NSRect HFA = (%v, %d, %v), want (Float64, 4, true)", kind, count, ok)
	}

	vp := mtlViewportType()
	if vp.Size != 48 {
		t.Fatalf("MTLViewport size = %d, want 48", vp.Size)
	}
	if _, _, ok := vp.HFA(); ok {
		t.Fatalf("MTLViewport (6x float64) must not be an HFA")
	}

	fr := frameRateRangeType()
	if fr.Size != 12 || fr.Align != 4 {
		t.Fatalf("CAFrameRateRange size/align = %d/%d, want 12/4", fr.Size, fr.Align)
	}
	if kind, count, ok := fr.HFA(); !ok || kind != Float32 || count != 3 {
		t.Fatalf("CAFrameRateRange HFA = (%v, %d, %v), want (Float32, 3, true)", kind, count, ok)
	}

	mixed := StructType("Mixed", []Field{
		{Name: "A", Type: Int32Type()},
		{Name: "B", Type: Float64Type()},
	})
	if mixed.Size != 16 || mixed.Fields[1].Offset != 8 {
		t.Fatalf("Mixed size/off = %d/%d, want 16/8", mixed.Size, mixed.Fields[1].Offset)
	}
	if _, _, ok := mixed.HFA(); ok {
		t.Fatalf("Mixed int+float struct must not be HFA")
	}
}

func TestSysVAMD64Lowering(t *testing.T) {
	// 1. Mixed 16B struct {int32, float64} -> eightbyte 0 INTEGER (DI), eightbyte 1 SSE (X0)
	mixed := StructType("Mixed", []Field{
		{Name: "A", Type: Int32Type()},
		{Name: "B", Type: Float64Type()},
	})
	plan, err := LowerCall(LinuxAMD64, ConvC, Signature{
		Params: []*Type{mixed, Float32Type(), Int64Type()},
		Result: mixed,
	})
	if err != nil {
		t.Fatalf("LowerCall: %v", err)
	}
	if got := plan.Params[0].Pieces; len(got) != 2 || got[0].Reg != RegDI || got[1].Reg != RegX0 {
		t.Fatalf("param[0] pieces = %+v, want [DI, X0]", got)
	}
	if got := plan.Params[1].Pieces; len(got) != 1 || got[0].Reg != RegX1 {
		t.Fatalf("param[1] pieces = %+v, want [X1]", got)
	}
	if got := plan.Params[2].Pieces; len(got) != 1 || got[0].Reg != RegSI {
		t.Fatalf("param[2] pieces = %+v, want [SI]", got)
	}
	if plan.Result.Mode != RetDirect || len(plan.Result.Pieces) != 2 ||
		plan.Result.Pieces[0].Reg != RegAX || plan.Result.Pieces[1].Reg != RegX0 {
		t.Fatalf("result = %+v, want direct [AX, X0]", plan.Result)
	}
	if plan.NumXMMRegs != 2 {
		t.Fatalf("NumXMMRegs = %d, want 2", plan.NumXMMRegs)
	}

	// 2. >16B NSRect return + >16B NSRect arg -> sret consumes DI, arg goes to stack
	rect := nsRectType()
	plan, err = LowerCall(DarwinAMD64, ConvObjC, Signature{
		Params: []*Type{UintptrType(), UintptrType(), rect},
		Result: rect,
	})
	if err != nil {
		t.Fatalf("LowerCall objc NSRect: %v", err)
	}
	if plan.Result.Mode != RetIndirect || plan.Result.SRetReg != RegDI {
		t.Fatalf("NSRect return = %+v, want RetIndirect in DI", plan.Result)
	}
	if plan.Params[0].Pieces[0].Reg != RegSI || plan.Params[1].Pieces[0].Reg != RegDX {
		t.Fatalf("receiver/sel regs = %v/%v, want SI/DX (shifted by sret)", plan.Params[0].Pieces[0].Reg, plan.Params[1].Pieces[0].Reg)
	}
	if !plan.Params[2].Pieces[0].OnStack || len(plan.Params[2].Pieces) != 4 || plan.Frame.StackArgBytes != 32 {
		t.Fatalf("NSRect arg = %+v, stackBytes=%d, want 4 stack pieces (32B)", plan.Params[2], plan.Frame.StackArgBytes)
	}

	// 3. All-or-nothing rule: 5 GP regs used, then 16B int struct needs 2 GP regs -> spills wholly to stack,
	// leaving R9 still free for a following single int arg.
	pair := StructType("Pair", []Field{
		{Name: "A", Type: Int64Type()},
		{Name: "B", Type: Int64Type()},
	})
	plan, err = LowerCall(LinuxAMD64, ConvC, Signature{
		Params: []*Type{Int64Type(), Int64Type(), Int64Type(), Int64Type(), Int64Type(), pair, Int64Type()},
		Result: VoidType(),
	})
	if err != nil {
		t.Fatalf("LowerCall all-or-nothing: %v", err)
	}
	if !plan.Params[5].Pieces[0].OnStack || !plan.Params[5].Pieces[1].OnStack {
		t.Fatalf("pair should spill completely to stack: %+v", plan.Params[5])
	}
	if plan.Params[6].Pieces[0].OnStack || plan.Params[6].Pieces[0].Reg != RegR9 {
		t.Fatalf("param[6] should still use remaining R9: %+v", plan.Params[6])
	}
}

func TestAAPCS64Lowering(t *testing.T) {
	// 1. Darwin arm64 ObjC NSRect (4x float64 HFA) -> F0..F3, returned directly in F0..F3 (no sret!)
	rect := nsRectType()
	plan, err := LowerCall(DarwinARM64, ConvObjC, Signature{
		Params: []*Type{UintptrType(), UintptrType(), rect},
		Result: rect,
	})
	if err != nil {
		t.Fatalf("LowerCall darwin/arm64 NSRect: %v", err)
	}
	if plan.Result.Mode != RetDirect || len(plan.Result.Pieces) != 4 || plan.Result.Pieces[3].Reg != RegF3 {
		t.Fatalf("NSRect return on arm64 = %+v, want direct F0..F3", plan.Result)
	}
	if plan.Params[0].Pieces[0].Reg != RegA0 || plan.Params[1].Pieces[0].Reg != RegA1 {
		t.Fatalf("receiver/sel = %v/%v, want R0/R1", plan.Params[0].Pieces[0].Reg, plan.Params[1].Pieces[0].Reg)
	}
	if len(plan.Params[2].Pieces) != 4 || plan.Params[2].Pieces[0].Reg != RegF0 || plan.Params[2].Pieces[3].Reg != RegF3 {
		t.Fatalf("NSRect arg on arm64 = %+v, want F0..F3", plan.Params[2])
	}

	// 2. >16B non-HFA MTLViewport (48B) -> PassIndirect in R2 with caller copy on g0 stack
	vp := mtlViewportType()
	plan, err = LowerCall(DarwinARM64, ConvObjC, Signature{
		Params: []*Type{UintptrType(), UintptrType(), vp},
		Result: mtlSizeType(),
	})
	if err != nil {
		t.Fatalf("LowerCall darwin/arm64 MTLViewport: %v", err)
	}
	if plan.Params[2].Mode != PassIndirect || plan.Params[2].PtrDest.Reg != RegA2 || plan.Params[2].CopySize != 48 {
		t.Fatalf("MTLViewport arg = %+v, want PassIndirect in R2 (48B copy)", plan.Params[2])
	}
	if plan.Result.Mode != RetIndirect || plan.Result.SRetReg != RegA8 {
		t.Fatalf("MTLSize (24B) return = %+v, want RetIndirect in R8", plan.Result)
	}
	if plan.Frame.AsmFrameSize%16 != 0 {
		t.Fatalf("AsmFrameSize %d not 16-byte aligned", plan.Frame.AsmFrameSize)
	}

	// 3. Darwin vs Linux stack packing for sub-word spilled args (9th, 10th int32 args)
	params := make([]*Type, 10)
	for i := range 8 {
		params[i] = Uint64Type()
	}
	params[8] = Int32Type()
	params[9] = Int32Type()

	darwinPlan, err := LowerCall(DarwinARM64, ConvC, Signature{Params: params})
	if err != nil {
		t.Fatalf("darwin stack pack: %v", err)
	}
	linuxPlan, err := LowerCall(LinuxARM64, ConvC, Signature{Params: params})
	if err != nil {
		t.Fatalf("linux stack pack: %v", err)
	}
	if darwinPlan.Params[8].Pieces[0].StackOff != 0 || darwinPlan.Params[9].Pieces[0].StackOff != 4 {
		t.Fatalf("darwin/arm64 int32 stack offs = %d,%d, want 0,4",
			darwinPlan.Params[8].Pieces[0].StackOff, darwinPlan.Params[9].Pieces[0].StackOff)
	}
	if linuxPlan.Params[8].Pieces[0].StackOff != 0 || linuxPlan.Params[9].Pieces[0].StackOff != 8 {
		t.Fatalf("linux/arm64 int32 stack offs = %d,%d, want 0,8",
			linuxPlan.Params[8].Pieces[0].StackOff, linuxPlan.Params[9].Pieces[0].StackOff)
	}

	// 4. DarwinPCS non-HFA composites <= 16B still align to 8B on the stack and occupy
	//    8B-multiple slots, while scalars and HFAs pack to natural alignment.
	s6 := StructType("S6", []Field{
		{Name: "A", Type: Int32Type()},
		{Name: "B", Type: Int16Type()},
	})
	tiny := StructType("Tiny2", []Field{
		{Name: "A", Type: Int8Type()},
		{Name: "B", Type: Int8Type()},
	})
	compParams := make([]*Type, 0, 12)
	for range 8 {
		compParams = append(compParams, Uint64Type())
	}
	compParams = append(compParams, Int32Type(), s6, tiny, Int32Type())
	compPlan, err := LowerCall(DarwinARM64, ConvC, Signature{Params: compParams})
	if err != nil {
		t.Fatalf("darwin composite stack alignment: %v", err)
	}
	if got := []int64{
		compPlan.Params[8].Pieces[0].StackOff,
		compPlan.Params[9].Pieces[0].StackOff,
		compPlan.Params[10].Pieces[0].StackOff,
		compPlan.Params[11].Pieces[0].StackOff,
	}; got[0] != 0 || got[1] != 8 || got[2] != 16 || got[3] != 24 {
		t.Fatalf("darwin/arm64 mixed scalar+composite stack offs = %v, want [0 8 16 24]", got)
	}

	// HFA spilled after a sub-word scalar packs at its natural 4-byte alignment on DarwinPCS.
	hfaParams := make([]*Type, 0, 18)
	for range 8 {
		hfaParams = append(hfaParams, Uint64Type())
	}
	for range 8 {
		hfaParams = append(hfaParams, Float32Type())
	}
	hfaParams = append(hfaParams, Int8Type(), frameRateRangeType(), Int32Type())
	hfaPlan, err := LowerCall(DarwinARM64, ConvC, Signature{Params: hfaParams})
	if err != nil {
		t.Fatalf("darwin HFA stack packing: %v", err)
	}
	if got := []int64{
		hfaPlan.Params[16].Pieces[0].StackOff,
		hfaPlan.Params[17].Pieces[0].StackOff,
		hfaPlan.Params[18].Pieces[0].StackOff,
	}; got[0] != 0 || got[1] != 4 || got[2] != 16 {
		t.Fatalf("darwin/arm64 int8+HFA12+int32 stack offs = %v, want [0 4 16]", got)
	}
}

func TestWin64AMD64Lowering(t *testing.T) {
	// 1. Positional slot sharing: (this, x float64, y float64, out ptr, extra int32)
	//    slot 0 -> CX, slot 1 -> X1, slot 2 -> X2, slot 3 -> R9, slot 4 -> 32(SP)
	plan, err := LowerCall(WindowsAMD64, ConvCOM, Signature{
		Params: []*Type{UintptrType(), Float64Type(), Float64Type(), PointerType("*int32"), Int32Type()},
		Result: Int32Type(),
	})
	if err != nil {
		t.Fatalf("LowerCall win64 COM: %v", err)
	}
	if plan.Params[0].Pieces[0].Reg != RegCX ||
		plan.Params[1].Pieces[0].Reg != RegX1 ||
		plan.Params[2].Pieces[0].Reg != RegX2 ||
		plan.Params[3].Pieces[0].Reg != RegR9 ||
		!plan.Params[4].Pieces[0].OnStack || plan.Params[4].Pieces[0].StackOff != 32 {
		t.Fatalf("win64 slots mismatch: %+v", plan.Params)
	}
	if plan.Frame.ShadowBytes != 32 || plan.Frame.AsmFrameSize%16 != 0 {
		t.Fatalf("win64 frame shadow/size = %d/%d", plan.Frame.ShadowBytes, plan.Frame.AsmFrameSize)
	}

	// 2. MSVC COM sret vs C sret for >8B struct return
	desc := mtlSizeType() // 24B
	cPlan, err := LowerCall(WindowsAMD64, ConvC, Signature{
		Params: []*Type{UintptrType(), Int32Type()},
		Result: desc,
	})
	if err != nil {
		t.Fatalf("win64 C sret: %v", err)
	}
	if cPlan.Result.Mode != RetIndirect || cPlan.Result.SRetReg != RegCX ||
		cPlan.Params[0].Pieces[0].Reg != RegDX || cPlan.Params[1].Pieces[0].Reg != RegR8 {
		t.Fatalf("win64 C sret mismatch: ret=%+v params=%+v", cPlan.Result, cPlan.Params)
	}

	comPlan, err := LowerCall(WindowsAMD64, ConvCOM, Signature{
		Params: []*Type{UintptrType(), Int32Type()},
		Result: desc,
	})
	if err != nil {
		t.Fatalf("win64 COM sret: %v", err)
	}
	if comPlan.Result.Mode != RetIndirect || comPlan.Result.SRetReg != RegDX ||
		comPlan.Params[0].Pieces[0].Reg != RegCX || comPlan.Params[1].Pieces[0].Reg != RegR8 {
		t.Fatalf("win64 COM sret mismatch: ret=%+v params=%+v", comPlan.Result, comPlan.Params)
	}

	// 3. 8-byte struct passes/returns directly in GP reg; 12-byte struct passes indirectly.
	sizeF := StructType("D2D1_SIZE_F", []Field{
		{Name: "Width", Type: Float32Type()},
		{Name: "Height", Type: Float32Type()},
	})
	fr := frameRateRangeType() // 12B
	mixPlan, err := LowerCall(WindowsAMD64, ConvC, Signature{
		Params: []*Type{sizeF, fr},
		Result: sizeF,
	})
	if err != nil {
		t.Fatalf("win64 8B vs 12B struct: %v", err)
	}
	if mixPlan.Params[0].Mode != PassDirect || mixPlan.Params[0].Pieces[0].Reg != RegCX {
		t.Fatalf("8B struct param should pass directly in CX: %+v", mixPlan.Params[0])
	}
	if mixPlan.Params[1].Mode != PassIndirect || mixPlan.Params[1].PtrDest.Reg != RegDX {
		t.Fatalf("12B struct param should pass indirectly via DX: %+v", mixPlan.Params[1])
	}
	if mixPlan.Result.Mode != RetDirect || mixPlan.Result.Pieces[0].Reg != RegAX {
		t.Fatalf("8B struct return should return directly in AX: %+v", mixPlan.Result)
	}

	// 4. MSVC COM methods returning ANY aggregate (including 8B D2D1_SIZE_F) pass hidden sret
	//    in RDX on windows/amd64 and X1 (R1) on windows/arm64, after `this` in RCX / R0.
	com8Amd, err := LowerCall(WindowsAMD64, ConvCOM, Signature{
		Params: []*Type{UintptrType(), Int32Type()},
		Result: sizeF,
	})
	if err != nil {
		t.Fatalf("win64 COM 8B struct return: %v", err)
	}
	if com8Amd.Result.Mode != RetIndirect || com8Amd.Result.SRetReg != RegDX ||
		com8Amd.Params[0].Pieces[0].Reg != RegCX || com8Amd.Params[1].Pieces[0].Reg != RegR8 {
		t.Fatalf("win64 COM 8B struct mismatch: ret=%+v params=%+v", com8Amd.Result, com8Amd.Params)
	}

	com8Arm, err := LowerCall(WindowsARM64, ConvCOM, Signature{
		Params: []*Type{UintptrType(), Int32Type()},
		Result: sizeF,
	})
	if err != nil {
		t.Fatalf("winarm64 COM 8B struct return: %v", err)
	}
	if com8Arm.Result.Mode != RetIndirect || com8Arm.Result.SRetReg != RegA1 ||
		com8Arm.Params[0].Pieces[0].Reg != RegA0 || com8Arm.Params[1].Pieces[0].Reg != RegA2 {
		t.Fatalf("winarm64 COM 8B struct mismatch: ret=%+v params=%+v", com8Arm.Result, com8Arm.Params)
	}
}

func TestMobileTargetLowering(t *testing.T) {
	// Verify all mobile targets parse and validate.
	parsed, err := ParseTargetList("android/amd64,android/arm64,ios/amd64,ios/arm64")
	if err != nil {
		t.Fatalf("ParseTargetList mobile: %v", err)
	}
	if len(parsed) != 4 {
		t.Fatalf("ParseTargetList mobile len = %d, want 4", len(parsed))
	}

	// 1. iOS arm64 matches Darwin arm64 Apple DarwinPCS (ObjC + sub-word stack packing + HFA).
	rect := nsRectType()
	iosObjC, err := LowerCall(IOSARM64, ConvObjC, Signature{
		Params: []*Type{UintptrType(), UintptrType(), rect},
		Result: rect,
	})
	if err != nil {
		t.Fatalf("LowerCall ios/arm64 ObjC NSRect: %v", err)
	}
	if iosObjC.Result.Mode != RetDirect || len(iosObjC.Result.Pieces) != 4 || iosObjC.Result.Pieces[3].Reg != RegF3 {
		t.Fatalf("ios/arm64 NSRect return = %+v, want direct F0..F3", iosObjC.Result)
	}

	// Spilled sub-word scalars pack tightly on ios/arm64 (0, 4) vs 8-byte slots on android/arm64 (0, 8).
	subWordParams := make([]*Type, 10)
	for i := range 8 {
		subWordParams[i] = Uint64Type()
	}
	subWordParams[8] = Int32Type()
	subWordParams[9] = Int32Type()

	iosPack, err := LowerCall(IOSARM64, ConvC, Signature{Params: subWordParams})
	if err != nil {
		t.Fatalf("ios/arm64 stack pack: %v", err)
	}
	androidPack, err := LowerCall(AndroidARM64, ConvC, Signature{Params: subWordParams})
	if err != nil {
		t.Fatalf("android/arm64 stack pack: %v", err)
	}
	if iosPack.Params[8].Pieces[0].StackOff != 0 || iosPack.Params[9].Pieces[0].StackOff != 4 {
		t.Fatalf("ios/arm64 int32 stack offs = %d,%d, want 0,4",
			iosPack.Params[8].Pieces[0].StackOff, iosPack.Params[9].Pieces[0].StackOff)
	}
	if androidPack.Params[8].Pieces[0].StackOff != 0 || androidPack.Params[9].Pieces[0].StackOff != 8 {
		t.Fatalf("android/arm64 int32 stack offs = %d,%d, want 0,8",
			androidPack.Params[8].Pieces[0].StackOff, androidPack.Params[9].Pieces[0].StackOff)
	}

	// 2. iOS amd64 simulator uses SysV AMD64 + ObjC indirect sret for >16B structs.
	iosSim, err := LowerCall(IOSAMD64, ConvObjC, Signature{
		Params: []*Type{UintptrType(), UintptrType(), rect},
		Result: rect,
	})
	if err != nil {
		t.Fatalf("LowerCall ios/amd64 ObjC NSRect: %v", err)
	}
	if iosSim.Result.Mode != RetIndirect || iosSim.Result.SRetReg != RegDI {
		t.Fatalf("ios/amd64 NSRect return = %+v, want RetIndirect in DI", iosSim.Result)
	}
	if iosSim.Params[0].Pieces[0].Reg != RegSI || iosSim.Params[1].Pieces[0].Reg != RegDX {
		t.Fatalf("ios/amd64 receiver/sel regs = %v/%v, want SI/DX",
			iosSim.Params[0].Pieces[0].Reg, iosSim.Params[1].Pieces[0].Reg)
	}

	// 3. Android rejects ObjC calling convention on both architectures.
	for _, tgt := range []Target{AndroidAMD64, AndroidARM64} {
		if _, err := LowerCall(tgt, ConvObjC, Signature{
			Params: []*Type{UintptrType(), UintptrType()},
			Result: VoidType(),
		}); err == nil {
			t.Fatalf("expected ConvObjC to fail on %s", tgt)
		}
	}
}

func TestBSDTargetLowering(t *testing.T) {
	mixed := StructType("Mixed", []Field{
		{Name: "A", Type: Int32Type()},
		{Name: "B", Type: Float64Type()},
	})
	rect := nsRectType()

	for _, tgt := range []Target{FreeBSDAMD64, NetBSDAMD64} {
		if !tgt.NeedsFakeCgo() {
			t.Fatalf("%s must report NeedsFakeCgo() == true", tgt)
		}
		plan, err := LowerCall(tgt, ConvC, Signature{
			Params: []*Type{mixed, rect},
			Result: mixed,
		})
		if err != nil {
			t.Fatalf("LowerCall(%s): %v", tgt, err)
		}
		if got := plan.Params[0].Pieces; len(got) != 2 || got[0].Reg != RegDI || got[1].Reg != RegX0 {
			t.Fatalf("%s mixed param = %+v, want [DI, X0]", tgt, got)
		}
		if plan.Result.Mode != RetDirect || plan.Result.Pieces[0].Reg != RegAX || plan.Result.Pieces[1].Reg != RegX0 {
			t.Fatalf("%s mixed return = %+v, want [AX, X0]", tgt, plan.Result)
		}
	}

	for _, tgt := range []Target{FreeBSDARM64, NetBSDARM64} {
		if !tgt.NeedsFakeCgo() {
			t.Fatalf("%s must report NeedsFakeCgo() == true", tgt)
		}
		plan, err := LowerCall(tgt, ConvC, Signature{
			Params: []*Type{rect},
			Result: rect,
		})
		if err != nil {
			t.Fatalf("LowerCall(%s): %v", tgt, err)
		}
		if len(plan.Params[0].Pieces) != 4 || plan.Params[0].Pieces[3].Reg != RegF3 {
			t.Fatalf("%s NSRect param = %+v, want HFA F0..F3", tgt, plan.Params[0])
		}
		if plan.Result.Mode != RetDirect || len(plan.Result.Pieces) != 4 || plan.Result.Pieces[3].Reg != RegF3 {
			t.Fatalf("%s NSRect return = %+v, want HFA F0..F3", tgt, plan.Result)
		}
	}
}

func TestLP64DLowering(t *testing.T) {
	targets := []struct {
		tgt Target
		gp  [8]Reg
		fp  [8]Reg
	}{
		{LinuxRISCV64, riscv64GPRegs, riscv64FPRegs},
		{LinuxLOONG64, loong64GPRegs, loong64FPRegs},
	}

	mixedIF := StructType("MixedIF", []Field{
		{Name: "A", Type: Int32Type()},
		{Name: "B", Type: Float64Type()},
	})
	mixedFI := StructType("MixedFI", []Field{
		{Name: "A", Type: Float64Type()},
		{Name: "B", Type: Int16Type()},
	})
	pairF32 := StructType("PairF32", []Field{
		{Name: "A", Type: Float32Type()},
		{Name: "B", Type: Float32Type()},
	})
	pairI64 := StructType("PairI64", []Field{
		{Name: "A", Type: Int64Type()},
		{Name: "B", Type: Int64Type()},
	})
	threeF32 := frameRateRangeType()
	rect := nsRectType()

	for _, tc := range targets {
		t.Run(tc.tgt.String(), func(t *testing.T) {
			if !tc.tgt.NeedsFakeCgo() || !tc.tgt.NeedsFloat32NaNBox() {
				t.Fatalf("%s flags mismatch", tc.tgt)
			}

			// 1. Mixed 1I+1F, 1F+1I, 2F, and 3F (integer fallback!) structs.
			plan, err := LowerCall(tc.tgt, ConvC, Signature{
				Params: []*Type{mixedIF, mixedFI, pairF32, threeF32},
				Result: mixedIF,
			})
			if err != nil {
				t.Fatalf("LowerCall: %v", err)
			}
			// mixedIF: int32 -> a0 (SignExt), float64 -> fa0
			if p := plan.Params[0].Pieces; len(p) != 2 || p[0].Reg != tc.gp[0] || !p[0].SignExt || p[1].Reg != tc.fp[0] {
				t.Fatalf("mixedIF = %+v, want [a0(SignExt), fa0]", p)
			}
			// mixedFI: float64 -> fa1, int16 -> a1 (SignExt)
			if p := plan.Params[1].Pieces; len(p) != 2 || p[0].Reg != tc.fp[1] || p[1].Reg != tc.gp[1] || !p[1].SignExt {
				t.Fatalf("mixedFI = %+v, want [fa1, a1(SignExt)]", p)
			}
			// pairF32: 2 float32 -> fa2, fa3
			if p := plan.Params[2].Pieces; len(p) != 2 || p[0].Reg != tc.fp[2] || p[1].Reg != tc.fp[3] {
				t.Fatalf("pairF32 = %+v, want [fa2, fa3]", p)
			}
			// threeF32 (12B, 3 floats): NOT eligible for FP convention -> raw integer words in a2 (8B) and a3 (4B).
			if p := plan.Params[3].Pieces; len(p) != 2 || p[0].Reg != tc.gp[2] || p[0].Size != 8 || p[1].Reg != tc.gp[3] || p[1].Size != 4 {
				t.Fatalf("threeF32 = %+v, want [a2(8B), a3(4B)]", p)
			}
			// mixedIF return: int32 -> a0 (SignExt), float64 -> fa0
			if plan.Result.Mode != RetDirect || len(plan.Result.Pieces) != 2 ||
				plan.Result.Pieces[0].Reg != tc.gp[0] || !plan.Result.Pieces[0].SignExt ||
				plan.Result.Pieces[1].Reg != tc.fp[0] {
				t.Fatalf("mixedIF return = %+v, want [a0(SignExt), fa0]", plan.Result)
			}

			// 2. Scalar float spills to GP registers (a0..a7) after fa0..fa7 before hitting stack.
			var floatParams []*Type
			for range 10 {
				floatParams = append(floatParams, Float64Type())
			}
			plan, err = LowerCall(tc.tgt, ConvC, Signature{Params: floatParams})
			if err != nil {
				t.Fatalf("10 floats: %v", err)
			}
			if plan.Params[7].Pieces[0].Reg != tc.fp[7] {
				t.Fatalf("float[7] = %+v, want fa7", plan.Params[7])
			}
			if plan.Params[8].Pieces[0].Reg != tc.gp[0] || plan.Params[9].Pieces[0].Reg != tc.gp[1] {
				t.Fatalf("float[8..9] = %+v / %+v, want a0 / a1", plan.Params[8], plan.Params[9])
			}

			// 3. >16B struct return consumes a0 for hidden sret; >16B param passes indirectly in a1.
			plan, err = LowerCall(tc.tgt, ConvC, Signature{
				Params: []*Type{rect, Int64Type()},
				Result: rect,
			})
			if err != nil {
				t.Fatalf("rect sret: %v", err)
			}
			if plan.Result.Mode != RetIndirect || plan.Result.SRetReg != tc.gp[0] {
				t.Fatalf("rect result = %+v, want RetIndirect in a0", plan.Result)
			}
			if plan.Params[0].Mode != PassIndirect || plan.Params[0].PtrDest.Reg != tc.gp[1] {
				t.Fatalf("rect param = %+v, want PassIndirect in a1", plan.Params[0])
			}
			if plan.Params[1].Pieces[0].Reg != tc.gp[2] {
				t.Fatalf("int64 param after sret+indirect = %+v, want a2", plan.Params[1])
			}

			// 4. Register-stack split: 7 int64s (a0..a6) + PairI64 (16B) -> first 8B in a7, second 8B at stack[0].
			splitParams := make([]*Type, 8)
			for i := range 7 {
				splitParams[i] = Int64Type()
			}
			splitParams[7] = pairI64
			plan, err = LowerCall(tc.tgt, ConvC, Signature{Params: splitParams})
			if err != nil {
				t.Fatalf("split struct: %v", err)
			}
			if p := plan.Params[7].Pieces; len(p) != 2 ||
				p[0].OnStack || p[0].Reg != tc.gp[7] || p[0].Offset != 0 ||
				!p[1].OnStack || p[1].StackOff != 0 || p[1].Offset != 8 {
				t.Fatalf("split pairI64 = %+v, want [a7@0, stack[0]@8]", p)
			}
		})
	}
}
