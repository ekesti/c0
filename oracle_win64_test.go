package c0_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/emit"
)

// TestOracleWin64Live builds a real GOOS=windows GOARCH=amd64 CGO_ENABLED=0
// test binary and executes it natively on Windows (or under Wine on Linux) to verify:
//   - Win64 float & mixed-slot calls into msvcrt.dll (hypot, atan2, qsort)
//   - Win64 TEB LastErrorValue capture via 0x30(GS) -> 0x68(AX) (kernel32.dll CloseHandle)
//   - Win64 COM vtable dispatch (including >4 stack args)
//   - Win64 syscall.NewCallback float-arg & float-return thunks (UIA pattern)
//   - Win64 COM sret-in-RDX + PassIndirect struct copies via runtime.cgocallback
//   - Win64 leaf_getter (CX base) and leaf_noop
func TestOracleWin64UnderWine(t *testing.T) {
	nativeWin := runtime.GOOS == "windows" && runtime.GOARCH == "amd64"
	var winePath string
	if !nativeWin {
		var err error
		winePath, err = exec.LookPath("wine")
		if err != nil {
			t.Skip("not on windows/amd64 and wine not in PATH; skipping live Win64 execution test")
		}
	}

	dir := t.TempDir()
	repoRoot, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	winMod := "module example.com/c0win\n\ngo 1.27.3\n\nrequire github.com/ekesti/c0 v0.0.0\n\nreplace github.com/ekesti/c0 => " + filepath.ToSlash(repoRoot) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(winMod), 0o644); err != nil {
		t.Fatal(err)
	}

	specGo := `//go:build windows

package c0win

import (
	"structs"
	"unsafe"
)

type Desc24 struct {
	_ structs.HostLayout
	W uint64
	H uint64
	D uint64
}

type RunMetrics struct {
	_       structs.HostLayout
	Ascent  float64
	Descent float64
	Width   float64
}

//c0:c noreenter
type winDLL interface {
	cHypot(fn uintptr, x, y float64) float64
	cAtan2(fn uintptr, y, x float64) float64
	//c0:opt errno
	cCloseHandle(fn uintptr, handle uintptr) uint32
	//c0:opt reenter
	cQsort(fn uintptr, base unsafe.Pointer, num, size uintptr, cmp uintptr)
	cCallLeafFloat(fn uintptr, m *RunMetrics) float64
	cCallLeafNoop(fn uintptr, m *RunMetrics)
}

//c0:com reenter
type fakeCOM interface {
	//c0:slot 0
	comUIAFromPoint(self uintptr, x, y float64, out *float64) uintptr
	//c0:slot 1
	comComputeFloat(self uintptr, a int32, b float64, c int32, d float64, e int64) float64
	//c0:slot 2
	comGetDesc(self uintptr, scale float64, extra uint64) Desc24
	//c0:slot 3
	comTransformDesc(self uintptr, in Desc24, add uint64) Desc24
}

//c0:callback target=goQsortCmp
type QsortCmpCB func(a, b *int32) int32

//c0:callback conv=com target=goUIAFromPoint
type UIAFromPointCB func(self uintptr, x, y float64, out *float64) uintptr

//c0:callback conv=com target=goComputeFloat
type ComputeFloatCB func(self uintptr, a int32, b float64, c int32, d float64, e int64) float64

//c0:callback conv=com target=goGetDesc
type GetDescCB func(self uintptr, scale float64, extra uint64) Desc24

//c0:callback conv=com target=goTransformDesc
type TransformDescCB func(self uintptr, in Desc24, add uint64) Desc24

//c0:leaf_getter field=Width
type WinLeafWidth func(m *RunMetrics) float64

//c0:leaf_noop
type WinLeafNoop func(m *RunMetrics)

func goQsortCmp(a, b *int32) int32 {
	if *a < *b {
		return -1
	}
	if *a > *b {
		return 1
	}
	return 0
}

func goUIAFromPoint(self uintptr, x, y float64, out *float64) uintptr {
	*out = x*10.0 + y
	return self ^ 0x55
}

func goComputeFloat(self uintptr, a int32, b float64, c int32, d float64, e int64) float64 {
	_ = self
	return float64(a) + b*2.0 + float64(c)*3.0 + d*4.0 + float64(e)*5.0
}

func goGetDesc(self uintptr, scale float64, extra uint64) Desc24 {
	return Desc24{
		W: uint64(scale * 10.0),
		H: extra + 7,
		D: uint64(self & 0xFFFF),
	}
}

func goTransformDesc(self uintptr, in Desc24, add uint64) Desc24 {
	_ = self
	return Desc24{
		W: in.W + add,
		H: in.H * 2,
		D: in.D + add*3,
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "win_spec.go"), []byte(specGo), 0o644); err != nil {
		t.Fatal(err)
	}

	testGo := `//go:build windows

package c0win

import (
	"math"
	"syscall"
	"testing"
	"unsafe"
)

func TestWin64LiveABI(t *testing.T) {
	msvcrt := syscall.NewLazyDLL("msvcrt.dll")
	kernel32 := syscall.NewLazyDLL("kernel32.dll")

	// 1. Real Win64 DLL floating-point calls
	fnHypot := msvcrt.NewProc("_hypot").Addr()
	if got := cHypot(fnHypot, 3.0, 4.0); math.Abs(got-5.0) > 1e-12 {
		t.Fatalf("_hypot(3, 4) = %v, want 5", got)
	}
	fnAtan2 := msvcrt.NewProc("atan2").Addr()
	if got := cAtan2(fnAtan2, 1.0, 1.0); math.Abs(got-math.Pi/4) > 1e-12 {
		t.Fatalf("atan2(1, 1) = %v, want pi/4", got)
	}
	if allocs := testing.AllocsPerRun(1000, func() { _ = cHypot(fnHypot, 3.0, 4.0) }); allocs != 0 {
		t.Fatalf("cHypot allocs = %v, want 0", allocs)
	}

	// 2. Win64 TEB LastErrorValue (0x30(GS) -> 0x68(AX)) capture via CloseHandle(invalid) -> ERROR_INVALID_HANDLE (6)
	ok, lastErr := cCloseHandle(kernel32.NewProc("CloseHandle").Addr(), 0xDEADBEEF)
	if ok != 0 || lastErr != 6 {
		t.Fatalf("CloseHandle(invalid) = (ok=%d, err=%d), want (0, 6)", ok, lastErr)
	}

	// 3. Real Win64 DLL -> Go callback via qsort
	vals := []int32{42, -7, 19, 0, 100, -99, 5}
	cQsort(msvcrt.NewProc("qsort").Addr(), unsafe.Pointer(&vals[0]), uintptr(len(vals)), 4, QsortCmpCBAddr())
	want := []int32{-99, -7, 0, 5, 19, 42, 100}
	for i := range want {
		if vals[i] != want[i] {
			t.Fatalf("qsort result = %v, want %v", vals, want)
		}
	}

	// 4. In-memory COM object exercising vtable slots, float-arg thunk, float-return thunk,
	//    COM sret-in-RDX, and PassIndirect 24-byte struct copy!
	vtbl := [4]uintptr{
		UIAFromPointCBAddr(),
		ComputeFloatCBAddr(),
		GetDescCBAddr(),
		TransformDescCBAddr(),
	}
	type comObj struct{ vtbl *[4]uintptr }
	obj := comObj{vtbl: &vtbl}
	self := uintptr(unsafe.Pointer(&obj))

	var ptOut float64
	if hr := comUIAFromPoint(self, 12.5, 3.25, &ptOut); hr != (self^0x55) || ptOut != 128.25 {
		t.Fatalf("comUIAFromPoint = (0x%x, out=%v), want (0x%x, 128.25)", hr, ptOut, self^0x55)
	}

	if got := comComputeFloat(self, 2, 1.5, 4, 2.5, 6); got != 2+3+12+10+30 {
		t.Fatalf("comComputeFloat = %v, want 57", got)
	}

	gotDesc := comGetDesc(self, 8.0, 100)
	wantDesc := Desc24{W: 80, H: 107, D: uint64(self & 0xFFFF)}
	if gotDesc != wantDesc {
		t.Fatalf("comGetDesc (COM sret in RDX) = %+v, want %+v", gotDesc, wantDesc)
	}

	gotTrans := comTransformDesc(self, Desc24{W: 10, H: 20, D: 30}, 5)
	wantTrans := Desc24{W: 15, H: 40, D: 45}
	if gotTrans != wantTrans {
		t.Fatalf("comTransformDesc (PassIndirect + COM sret) = %+v, want %+v", gotTrans, wantTrans)
	}

	// 5. Win64 leaf_getter (CX base) and leaf_noop
	m := RunMetrics{Ascent: 1.5, Descent: 2.5, Width: 9.75}
	if got := cCallLeafFloat(WinLeafWidthAddr(), &m); got != 9.75 {
		t.Fatalf("WinLeafWidth = %v, want 9.75", got)
	}
	cCallLeafNoop(WinLeafNoopAddr(), &m)
}
`
	if err := os.WriteFile(filepath.Join(dir, "win_test.go"), []byte(testGo), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := emit.GenerateDir(dir, []abi.Target{abi.WindowsAMD64}, emit.Options{Prefix: "zz"}); err != nil {
		t.Fatalf("GenerateDir: %v", err)
	}

	exePath := filepath.Join(dir, "c0win.test.exe")
	build := exec.Command("go", "test", "-c", "-o", exePath, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("cross-compile windows/amd64 test exe failed: %v\n%s", err, out)
	}

	var run *exec.Cmd
	if nativeWin {
		run = exec.Command(exePath, "-test.v")
		run.Dir = dir
	} else {
		run = exec.Command(winePath, exePath, "-test.v")
		run.Dir = dir
		run.Env = append(os.Environ(), "WINEDEBUG=-all", "WINEPREFIX="+filepath.Join(dir, "wineprefix"))
	}
	out, err := run.CombinedOutput()
	t.Logf("\n%s", out)
	if err != nil {
		t.Fatalf("Win64 execution failed: %v", err)
	}
}
