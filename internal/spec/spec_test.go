package spec

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ekesti/c0/internal/abi"
)

func TestParseDirectives(t *testing.T) {
	dir := t.TempDir()
	src := `//go:build darwin

package sample

import (
	"structs"
	"unsafe"
)

type id uintptr
type sel uintptr

type nsPoint struct {
	_ structs.HostLayout
	X float64
	Y float64
}

type nsRect struct {
	_ structs.HostLayout
	Origin nsPoint
	Size   nsPoint
}

type runMetrics struct {
	_       structs.HostLayout
	Ascent  float64
	Descent float64
	Width   float64
}

var msgSendAddr uintptr
var sinAddr uintptr

//c0:c noreenter
type cFuncs interface {
	//c0:fn sinAddr
	callSin(x float64) float64
	callDynamic(fn uintptr, a int32, p unsafe.Pointer) int64
}

//c0:objc msgSend=msgSendAddr noreenter
type metalAPI interface {
	//c0:sel setFrame:
	setFrame(obj id, r nsRect)
	//c0:opt reenter
	msgRect(obj id, s sel) nsRect
}

//c0:leaf_getter field=Descent
type runDelegateDescentCB func(refCon *runMetrics) float64

//c0:leaf_noop
type runDelegateDeallocCB func(refCon *runMetrics)

//c0:callback target=myHandler
type sampleCB func(a int32, b float64) float64

func myHandler(a int32, b float64) float64 { return float64(a) + b }
`
	if err := os.WriteFile(filepath.Join(dir, "sample.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	targets, err := DiscoverTargets(dir)
	if err != nil {
		t.Fatalf("DiscoverTargets: %v", err)
	}
	wantTargets := []abi.Target{abi.DarwinAMD64, abi.DarwinARM64, abi.IOSAMD64, abi.IOSARM64}
	if len(targets) != len(wantTargets) {
		t.Fatalf("DiscoverTargets = %v, want %v", targets, wantTargets)
	}
	for i, w := range wantTargets {
		if targets[i] != w {
			t.Fatalf("DiscoverTargets[%d] = %v, want %v (full: %v)", i, targets[i], w, targets)
		}
	}

	pkg, err := ParsePackage(dir, abi.DarwinARM64)
	if err != nil {
		t.Fatalf("ParsePackage darwin/arm64: %v", err)
	}
	iosPkg, err := ParsePackage(dir, abi.IOSARM64)
	if err != nil {
		t.Fatalf("ParsePackage ios/arm64: %v", err)
	}
	if len(iosPkg.Calls) != len(pkg.Calls) {
		t.Fatalf("ios/arm64 len(Calls) = %d, want %d", len(iosPkg.Calls), len(pkg.Calls))
	}
	if pkg.Name != "sample" {
		t.Fatalf("pkg.Name = %q, want sample", pkg.Name)
	}
	if len(pkg.Calls) != 4 {
		t.Fatalf("len(Calls) = %d, want 4", len(pkg.Calls))
	}

	// Verify C static fn
	c0 := pkg.Calls[0]
	if c0.Name != "callSin" || c0.FnExpr != "sinAddr" || c0.ExplicitFn || !c0.NoReenter {
		t.Fatalf("callSin = %+v", c0)
	}
	// Verify C dynamic fn
	c1 := pkg.Calls[1]
	if c1.Name != "callDynamic" || !c1.ExplicitFn || len(c1.Params) != 2 || len(c1.GoParams) != 3 {
		t.Fatalf("callDynamic = %+v", c1)
	}
	// Verify ObjC fixed sel
	o0 := pkg.Calls[2]
	if o0.Name != "setFrame" || o0.ObjCSel != "setFrame:" || len(o0.Params) != 3 || len(o0.GoParams) != 2 || o0.Params[2].ABI.Size != 32 {
		t.Fatalf("setFrame = %+v", o0)
	}
	// Verify ObjC explicit sel + reenter override
	o1 := pkg.Calls[3]
	if o1.Name != "msgRect" || o1.ObjCSel != "" || o1.NoReenter || o1.Result.ABI.Size != 32 {
		t.Fatalf("msgRect = %+v", o1)
	}

	// Verify leaf getter offset
	if len(pkg.LeafGetters) != 1 || pkg.LeafGetters[0].FieldOffset != 8 || pkg.LeafGetters[0].Result.ABI.Kind != abi.Float64 {
		t.Fatalf("LeafGetters = %+v", pkg.LeafGetters)
	}
	if len(pkg.LeafNoops) != 1 || pkg.LeafNoops[0].Name != "runDelegateDeallocCB" {
		t.Fatalf("LeafNoops = %+v", pkg.LeafNoops)
	}
	if len(pkg.Callbacks) != 1 || pkg.Callbacks[0].TargetFunc != "myHandler" {
		t.Fatalf("Callbacks = %+v", pkg.Callbacks)
	}
}

func TestParseCOMSpec(t *testing.T) {
	dir := t.TempDir()
	src := `//go:build windows

package d3d

import "structs"

type viewport struct {
	_ structs.HostLayout
	X, Y, W, H, MinZ, MaxZ float32
}

//c0:com noreenter
type deviceContext interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
	//c0:slot 44
	rsSetViewports(self uintptr, num uint32, vp *viewport)
}
`
	if err := os.WriteFile(filepath.Join(dir, "d3d.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, err := ParsePackage(dir, abi.WindowsAMD64)
	if err != nil {
		t.Fatalf("ParsePackage: %v", err)
	}
	if len(pkg.Calls) != 2 || pkg.Calls[0].COMSlot != 13 || pkg.Calls[1].COMSlot != 44 {
		t.Fatalf("COM calls = %+v", pkg.Calls)
	}
	if pkg.Calls[0].Conv != abi.ConvCOM || len(pkg.Calls[0].Params) != 4 {
		t.Fatalf("drawIndexed = %+v", pkg.Calls[0])
	}
}

func TestParseVarDecls(t *testing.T) {
	dir := t.TempDir()
	src := `//go:build darwin

package vtest

import "structs"

type id uintptr
type sel uintptr
type nsRect struct {
	_          structs.HostLayout
	X, Y, W, H float64
}

var (
	msgSendAddr      uintptr
	msgSendStretAddr uintptr
	symHypot         uintptr
	symErrno         uintptr
)

//c0:fn symHypot noreenter
var cHypot func(x, y float64) float64

//c0:fn symHypot noreenter errno=symErrno
var cHypotErr func(x, y float64) (float64, uintptr)

//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
var (
	msgRect    func(obj id, s sel) nsRect
	msgSetRect func(obj id, s sel, r nsRect)
	//c0:sel setFrame:
	setFrame func(obj id, r nsRect)
	//c0:opt reenter
	msgNextEvent func(obj id, s sel, mask uint64) id
)
`
	if err := os.WriteFile(filepath.Join(dir, "vtest.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, err := ParsePackage(dir, abi.DarwinAMD64)
	if err != nil {
		t.Fatalf("ParsePackage: %v", err)
	}
	if len(pkg.Calls) != 6 {
		t.Fatalf("len(Calls) = %d, want 6", len(pkg.Calls))
	}
	for _, c := range pkg.Calls {
		if !c.AssignVar {
			t.Fatalf("call %s: AssignVar = false, want true", c.Name)
		}
	}
	if pkg.Calls[0].Name != "cHypot" || pkg.Calls[0].FnExpr != "symHypot" || !pkg.Calls[0].NoReenter {
		t.Fatalf("cHypot = %+v", pkg.Calls[0])
	}
	if pkg.Calls[1].Name != "cHypotErr" || !pkg.Calls[1].CaptureErrno || pkg.Calls[1].Result.ABI.Kind != abi.Float64 {
		t.Fatalf("cHypotErr = %+v", pkg.Calls[1])
	}
	if pkg.Calls[2].Name != "msgRect" || pkg.Calls[2].Conv != abi.ConvObjC || pkg.Calls[2].FnStretExpr != "msgSendStretAddr" {
		t.Fatalf("msgRect = %+v", pkg.Calls[2])
	}
	if pkg.Calls[4].Name != "setFrame" || pkg.Calls[4].ObjCSel != "setFrame:" || len(pkg.Calls[4].Params) != 3 {
		t.Fatalf("setFrame = %+v", pkg.Calls[4])
	}
	if pkg.Calls[5].Name != "msgNextEvent" || pkg.Calls[5].NoReenter {
		t.Fatalf("msgNextEvent should override to reenter: %+v", pkg.Calls[5])
	}
}

func TestDiscoverMobileTargetsAndFilenameImplications(t *testing.T) {
	cases := []struct {
		name     string
		fileName string
		src      string
		want     []abi.Target
	}{
		{
			name:     "darwin excludes ios",
			fileName: "macos.go",
			src:      "//go:build darwin && !ios\n\npackage p\nvar fn uintptr\n//c0:fn fn\nvar f func()\n",
			want:     []abi.Target{abi.DarwinAMD64, abi.DarwinARM64},
		},
		{
			name:     "ios only",
			fileName: "uikit.go",
			src:      "//go:build ios\n\npackage p\nvar ms uintptr\n//c0:objc msgSend=ms\nvar f func(obj, sel uintptr)\n",
			want:     []abi.Target{abi.IOSAMD64, abi.IOSARM64},
		},
		{
			name:     "linux includes android",
			fileName: "posix_linux.go",
			src:      "package p\nvar fn uintptr\n//c0:fn fn\nvar f func()\n",
			want: []abi.Target{
				abi.LinuxAMD64, abi.LinuxARM64, abi.LinuxRISCV64, abi.LinuxLOONG64,
				abi.AndroidAMD64, abi.AndroidARM64,
			},
		},
		{
			name:     "linux excludes android",
			fileName: "desktop.go",
			src:      "//go:build linux && !android\n\npackage p\nvar fn uintptr\n//c0:fn fn\nvar f func()\n",
			want:     []abi.Target{abi.LinuxAMD64, abi.LinuxARM64, abi.LinuxRISCV64, abi.LinuxLOONG64},
		},
		{
			name:     "freebsd and netbsd",
			fileName: "bsd.go",
			src:      "//go:build freebsd || netbsd\n\npackage p\nvar fn uintptr\n//c0:fn fn\nvar f func()\n",
			want:     []abi.Target{abi.FreeBSDAMD64, abi.FreeBSDARM64, abi.NetBSDAMD64, abi.NetBSDARM64},
		},
		{
			name:     "android filename only",
			fileName: "ndk_android.go",
			src:      "package p\nvar fn uintptr\n//c0:fn fn\nvar f func()\n",
			want:     []abi.Target{abi.AndroidAMD64, abi.AndroidARM64},
		},
		{
			name:     "darwin filename includes ios",
			fileName: "metal_darwin.go",
			src:      "package p\nvar ms uintptr\n//c0:objc msgSend=ms\nvar f func(obj, sel uintptr)\n",
			want:     []abi.Target{abi.DarwinAMD64, abi.DarwinARM64, abi.IOSAMD64, abi.IOSARM64},
		},
		{
			name:     "unix build tag",
			fileName: "posix.go",
			src:      "//go:build unix\n\npackage p\nvar fn uintptr\n//c0:fn fn\nvar f func()\n",
			want: []abi.Target{
				abi.LinuxAMD64, abi.LinuxARM64, abi.LinuxRISCV64, abi.LinuxLOONG64,
				abi.AndroidAMD64, abi.AndroidARM64,
				abi.DarwinAMD64, abi.DarwinARM64,
				abi.IOSAMD64, abi.IOSARM64,
				abi.FreeBSDAMD64, abi.FreeBSDARM64,
				abi.NetBSDAMD64, abi.NetBSDARM64,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.fileName), []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := DiscoverTargets(dir)
			if err != nil {
				t.Fatalf("DiscoverTargets: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("DiscoverTargets = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("DiscoverTargets = %v, want %v", got, tc.want)
				}
			}
		})
	}

	// Android rejects //c0:objc.
	dir := t.TempDir()
	badSrc := "//go:build android\n\npackage bad\nvar ms uintptr\n//c0:objc msgSend=ms\nvar f func(obj, sel uintptr)\n"
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(badSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePackage(dir, abi.AndroidARM64); err == nil {
		t.Fatalf("expected //c0:objc to fail on android/arm64")
	}

	// cgo && android tag is discovered on android targets.
	cgoDir := t.TempDir()
	cgoSrc := "//go:build cgo && android\n\npackage cgopkg\nvar fn uintptr\n//c0:fn fn\nvar native func()\n"
	if err := os.WriteFile(filepath.Join(cgoDir, "cgo.go"), []byte(cgoSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	cgoTargets, err := DiscoverTargets(cgoDir)
	if err != nil {
		t.Fatalf("DiscoverTargets(cgo && android): %v", err)
	}
	if len(cgoTargets) != 2 || cgoTargets[0] != abi.AndroidAMD64 || cgoTargets[1] != abi.AndroidARM64 {
		t.Fatalf("DiscoverTargets(cgo && android) = %v, want [android/amd64 android/arm64]", cgoTargets)
	}

	// Mixing a targets=android/arm64 decl with an unrestricted decl in one file discovers all targets.
	mixDir := t.TempDir()
	mixSrc := `package mix
var f1, f2 uintptr
//c0:fn f1 targets=android/arm64
var onlyAndroid func()
//c0:fn f2
var portable func()
`
	if err := os.WriteFile(filepath.Join(mixDir, "mix.go"), []byte(mixSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mixTargets, err := DiscoverTargets(mixDir)
	if err != nil {
		t.Fatalf("DiscoverTargets(mixed): %v", err)
	}
	if len(mixTargets) != len(abi.AllTargets) {
		t.Fatalf("DiscoverTargets(mixed) len = %d (%v), want all %d targets", len(mixTargets), mixTargets, len(abi.AllTargets))
	}

	// Leaf getter returning unsafe.Pointer must not add unused "unsafe" import.
	leafDir := t.TempDir()
	leafSrc := `package leaf
import "unsafe"
type Rec struct { Data unsafe.Pointer }
//c0:leaf_getter field=Data
type DataCB func(*Rec) unsafe.Pointer
`
	if err := os.WriteFile(filepath.Join(leafDir, "leaf.go"), []byte(leafSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	leafPkg, err := ParsePackage(leafDir, abi.LinuxAMD64)
	if err != nil {
		t.Fatalf("ParsePackage(leaf): %v", err)
	}
	if len(leafPkg.Imports) != 0 {
		t.Fatalf("leaf getter should not carry unused imports, got %+v", leafPkg.Imports)
	}
}
