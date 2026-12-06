package emit

import (
	"bytes"
	"go/build/constraint"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ekesti/c0/internal/abi"
)

func TestGenerateAndCrossCompileAllTargets(t *testing.T) {
	// Place the temporary test package inside a temp dir that shares the module
	// cache (purego v0.11.1) so we can cross-compile all 6 targets with CGO_ENABLED=0.
	dir := t.TempDir()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	goMod := "module example.com/c0test\n\ngo 1.27.3\n\nrequire (\n\tgithub.com/ebitengine/purego v0.11.1\n\tgithub.com/ekesti/c0 v0.0.0\n)\n\nreplace github.com/ekesti/c0 => " + filepath.ToSlash(repoRoot) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	const puregoSum = `github.com/ebitengine/purego v0.11.1 h1:2zpWRSQNVKN4eKsKO9eM1ILDgWfYMY9GwqRmK6XeQ/0=
github.com/ebitengine/purego v0.11.1/go.mod h1:DCHPP08djqhNSoTfImcnHYQRZmd0qhakvrozqaEYhGQ=
`
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), []byte(puregoSum), 0o644); err != nil {
		t.Fatal(err)
	}

	// Common cross-platform C spec (all 6 targets)
	commonSrc := `package c0test

import (
	"structs"
	"unsafe"
)

type Point2D struct {
	_ structs.HostLayout
	X float64
	Y float64
}

type Rect4D struct {
	_      structs.HostLayout
	Origin Point2D
	Size   Point2D
}

type Viewport struct {
	_                                      structs.HostLayout
	OriginX, OriginY, Width, Height, Z0, Z1 float64
}

type Mixed16 struct {
	_ structs.HostLayout
	A int32
	B float64
}

type RunMetrics struct {
	_       structs.HostLayout
	Ascent  float64
	Descent float64
	Width   float64
}

var fnStatic uintptr

//c0:c noreenter
type cFast interface {
	//c0:fn fnStatic
	callScalar(a int32, b float64, p unsafe.Pointer) int64
	callDynamic(fn uintptr, r Rect4D, vp Viewport, m Mixed16) Rect4D
	callManyArgs(fn uintptr, a0, a1, a2, a3, a4, a5, a6, a7, a8 int64, f0, f1, f2, f3, f4, f5, f6, f7, f8 float64) float64
	//c0:opt reenter
	callReentrant(fn uintptr, x float64) Mixed16
}

//c0:callback target=onSimpleCB
type SimpleCB func(a uintptr, x, y float64, out uintptr) uintptr

func onSimpleCB(a uintptr, x, y float64, out uintptr) uintptr { return a }

//c0:callback target=onFloatRetCB
type FloatRetCB func(a int32, b float64) float64

func onFloatRetCB(a int32, b float64) float64 { return float64(a) + b }

//c0:callback target=onStructCB
type StructCB func(r Rect4D, m Mixed16) Rect4D

func onStructCB(r Rect4D, m Mixed16) Rect4D { return r }

//c0:leaf_getter field=Ascent
type RunAscentCB func(refCon *RunMetrics) float64

//c0:leaf_getter index=2
type RunWidthArrCB func(refCon *[3]float64) float64

//c0:leaf_noop
type RunDeallocCB func(refCon *RunMetrics)
`
	if err := os.WriteFile(filepath.Join(dir, "common.go"), []byte(commonSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// macOS-only ObjC spec (uses purego/objc which requires cgo on iOS)
	darwinSrc := `//go:build darwin && !ios

package c0test

import "github.com/ebitengine/purego/objc"

type id = objc.ID

var (
	msgSendAddr      uintptr
	msgSendStretAddr uintptr
)

//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
type darwinObjC interface {
	//c0:sel setViewport:
	setViewport(enc id, vp Viewport)
	//c0:sel frame
	getFrame(view id) Rect4D
	msgExplicitSel(view id, s objc.SEL, r Rect4D) Rect4D
}

//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
var (
	varMsgRect    func(obj id, s objc.SEL) Rect4D
	varMsgSetRect func(obj id, s objc.SEL, r Rect4D)
)
`
	if err := os.WriteFile(filepath.Join(dir, "darwin_objc.go"), []byte(darwinSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// iOS-only ObjC spec (no purego/objc import: uses selVar + explicit sel,
	// cross-compiles under CGO_ENABLED=0 for both ios/arm64 and ios/amd64).
	iosSrc := `//go:build ios

package c0test

var (
	iosMsgSendAddr      uintptr
	iosMsgSendStretAddr uintptr
	iosSelFrame         uintptr
	iosSelSetViewport   uintptr
)

//c0:objc msgSend=iosMsgSendAddr msgSendStret=iosMsgSendStretAddr noreenter
type iosObjC interface {
	//c0:sel selVar=iosSelSetViewport
	iosSetViewport(enc uintptr, vp Viewport)
	//c0:sel selVar=iosSelFrame
	iosGetFrame(view uintptr) Rect4D
	iosMsgExplicitSel(view, sel uintptr, r Rect4D) Rect4D
}
`
	if err := os.WriteFile(filepath.Join(dir, "ios_objc.go"), []byte(iosSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Android-only Bionic errno spec.
	androidSrc := `//go:build android

package c0test

var (
	symAndroidOpen  uintptr
	symAndroidErrno uintptr
)

//c0:fn symAndroidOpen noreenter errno=symAndroidErrno
var androidOpen func(path *byte, flags int32) (int32, uintptr)
`
	if err := os.WriteFile(filepath.Join(dir, "android_bionic.go"), []byte(androidSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Windows-only COM spec (including COM >8B struct return -> sret in RDX!)
	winSrc := `//go:build windows

package c0test

type Desc24 struct {
	W, H, D uint64
}

//c0:com noreenter
type d3dContext interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
	//c0:slot 10
	getDesc(self uintptr) Desc24
}
`
	if err := os.WriteFile(filepath.Join(dir, "win_com.go"), []byte(winSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	written, err := GenerateDir(dir, nil, Options{})
	if err != nil {
		t.Fatalf("GenerateDir: %v", err)
	}
	// 6 arch-lowered .go files + 6 callback/leaf .s files (or merged where identical)
	if len(written) == 0 {
		t.Fatalf("wrote 0 files")
	}

	// Cross-compile AND assemble every target.
	for _, target := range abi.AllTargets {
		t.Run(target.String(), func(t *testing.T) {
			buildArgs := []string{"build"}
			if target.OS == "freebsd" {
				// purego/internal/fakecgo/freebsd.go requires -std for //go:cgo_export_dynamic under CGO_ENABLED=0.
				buildArgs = append(buildArgs, "-gcflags=github.com/ebitengine/purego/internal/fakecgo=-std")
			}
			buildArgs = append(buildArgs, ".")
			cmd := exec.Command("go", buildArgs...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GOOS="+target.OS,
				"GOARCH="+target.Arch,
				"CGO_ENABLED=0",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("cross-compile %s failed: %v\n%s", target, err, out)
			}

			if target.OS != "ios" && target.OS != "freebsd" && target != abi.AndroidAMD64 {
				vet := exec.Command("go", "vet", ".")
				vet.Dir = dir
				vet.Env = append(os.Environ(),
					"GOOS="+target.OS,
					"GOARCH="+target.Arch,
					"CGO_ENABLED=0",
				)
				if out, err := vet.CombinedOutput(); err != nil {
					t.Fatalf("go vet %s failed: %v\n%s", target, err, out)
				}
			}
		})
	}

	// Verify merged darwin Go file excludes ios and dispatches >16B Rect4D return via msgSendStretAddr on amd64.
	darwinGo, err := os.ReadFile(filepath.Join(dir, "c0_gen_darwin.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(darwinGo, []byte("//go:build darwin && !ios && (amd64 || arm64)")) {
		t.Fatalf("c0_gen_darwin.go should exclude ios:\n%s", darwinGo[:min(len(darwinGo), 200)])
	}
	if !bytes.Contains(darwinGo, []byte("runtime.GOARCH == \"arm64\"")) {
		t.Fatalf("expected merged c0_gen_darwin.go with runtime.GOARCH branch")
	}
	if !bytes.Contains(darwinGo, []byte("uintptr(msgSendStretAddr)")) {
		t.Fatalf("darwin/amd64 branch should dispatch >16B ObjC struct return via msgSendStretAddr")
	}

	// Verify merged ios Go file targets ios and dispatches >16B Rect4D return via iosMsgSendStretAddr on ios/amd64.
	iosGo, err := os.ReadFile(filepath.Join(dir, "c0_gen_ios.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(iosGo, []byte("//go:build ios && (amd64 || arm64)")) {
		t.Fatalf("c0_gen_ios.go build tag mismatch:\n%s", iosGo[:min(len(iosGo), 200)])
	}
	if !bytes.Contains(iosGo, []byte("uintptr(iosMsgSendStretAddr)")) {
		t.Fatalf("ios/amd64 branch should dispatch >16B ObjC struct return via iosMsgSendStretAddr")
	}

	// Verify android Go file targets android and linux Go file excludes android.
	androidGo, err := os.ReadFile(filepath.Join(dir, "c0_gen_android.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(androidGo, []byte("//go:build android && (amd64 || arm64)")) {
		t.Fatalf("c0_gen_android.go build tag mismatch:\n%s", androidGo[:min(len(androidGo), 200)])
	}
	linuxGo, err := os.ReadFile(filepath.Join(dir, "c0_gen_linux.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(linuxGo, []byte("//go:build linux && !android && (amd64 || arm64 || riscv64 || loong64)")) {
		t.Fatalf("c0_gen_linux.go should cover all 4 linux arches and exclude android:\n%s", linuxGo[:min(len(linuxGo), 220)])
	}

	// Verify fakecgo import is isolated to desktop Unix !cgo builds.
	fakeCgo, err := os.ReadFile(filepath.Join(dir, "c0_gen_fakecgo.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(fakeCgo, []byte("//go:build !cgo && ((linux && !android) || (darwin && !ios) || freebsd || netbsd)")) {
		t.Fatalf("c0_gen_fakecgo.go build tag mismatch:\n%s", fakeCgo)
	}
}

func TestObjCMissingStretFailsOnAppleAMD64(t *testing.T) {
	for _, tgt := range []abi.Target{abi.DarwinAMD64, abi.IOSAMD64} {
		t.Run(tgt.String(), func(t *testing.T) {
			dir := t.TempDir()
			src := `//go:build darwin

package badobjc

type Rect struct{ X, Y, W, H float64 }
var msgSendAddr uintptr

//c0:objc msgSend=msgSendAddr noreenter
type api interface {
	//c0:sel frame
	frame(obj uintptr) Rect
}
`
			if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := GenerateDir(dir, []abi.Target{tgt}, Options{}); err == nil {
				t.Fatalf("expected error when msgSendStret is missing for >16B ObjC return on %s", tgt)
			}
		})
	}
}

func TestDedupCrossTargetMergeAndStaleCleanup(t *testing.T) {
	dir := t.TempDir()
	src := `//go:build linux || darwin

package dedup

var (
	symA uintptr
	symB uintptr
	symC uintptr
)

//c0:c noreenter
var (
	//c0:fn symA
	fnA func(a uintptr) uintptr
	//c0:fn symB
	fnB func(a uintptr) uintptr
	//c0:fn symC
	//c0:opt reenter
	fnC func(a uintptr) uintptr
)
`
	if err := os.WriteFile(filepath.Join(dir, "api.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// Plant a stale c0-generated file and an unrelated user file to verify safe cleanup.
	stale := filepath.Join(dir, "zz_c0_linux_amd64.go")
	if err := os.WriteFile(stale, []byte("// Code generated by c0 for linux/amd64. DO NOT EDIT.\npackage dedup\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(dir, "zz_c0_user_note.go")
	if err := os.WriteFile(userFile, []byte("// hand-written\npackage dedup\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	written, err := GenerateDir(dir, nil, Options{})
	if err != nil {
		t.Fatalf("GenerateDir: %v", err)
	}
	// Pure scalar GP calls use c0/rt with zero package-local .s files -> 1 merged c0_gen.go + c0_gen_fakecgo.go.
	if len(written) != 2 {
		t.Fatalf("wrote %d files (%v), want 2", len(written), written)
	}
	if _, err := os.Stat(filepath.Join(dir, "c0_gen.go")); err != nil {
		t.Fatalf("expected merged file c0_gen.go: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "c0_gen_fakecgo.go")); err != nil {
		t.Fatalf("expected fakecgo file c0_gen_fakecgo.go: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale generated file %s should have been removed", stale)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("non-c0 file %s must not be removed: %v", userFile, err)
	}

	// All 3 functions dispatch via c0rt.GP1 with zero local frame structs or stub tables.
	goBytes, err := os.ReadFile(filepath.Join(dir, "c0_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(goBytes, []byte("//go:build ((linux || darwin) && (amd64 || arm64)) || (linux && !android && (riscv64 || loong64))")) {
		t.Fatalf("unexpected build tag in c0_gen.go:\n%s", goBytes[:min(len(goBytes), 240)])
	}
	if bytes.Contains(goBytes, []byte("type _c0_")) || bytes.Contains(goBytes, []byte("var _c0_s")) {
		t.Fatalf("unexpected local frame/stub in pure c0/rt Go output:\n%s", goBytes)
	}
	if got := bytes.Count(goBytes, []byte("c0rt.GP1(")); got != 3 {
		t.Fatalf("expected 3 c0rt.GP1 calls:\n%s", goBytes)
	}
}

func TestMobileOnlyOmitsFakeCgoFile(t *testing.T) {
	dir := t.TempDir()
	src := `//go:build android || ios

package mobileonly

var symFn uintptr

//c0:fn symFn noreenter
var callFn func(a uintptr) uintptr
`
	if err := os.WriteFile(filepath.Join(dir, "api.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	written, err := GenerateDir(dir, nil, Options{})
	if err != nil {
		t.Fatalf("GenerateDir: %v", err)
	}
	if len(written) != 1 || filepath.Base(written[0]) != "c0_gen.go" {
		t.Fatalf("wrote %v, want only [c0_gen.go]", written)
	}
	goBytes, err := os.ReadFile(written[0])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(goBytes, []byte("ebitengine/purego")) {
		t.Fatalf("mobile-only generated code must not import purego:\n%s", goBytes)
	}
	if !bytes.Contains(goBytes, []byte("//go:build (android || ios) && (amd64 || arm64)")) {
		t.Fatalf("unexpected build tag:\n%s", goBytes)
	}
}

func TestFormatBuildTagMatchesExactTargets(t *testing.T) {
	cases := [][]abi.Target{
		{abi.LinuxAMD64, abi.LinuxARM64, abi.AndroidAMD64, abi.AndroidARM64},
		{abi.LinuxAMD64, abi.LinuxARM64},
		{abi.AndroidAMD64, abi.AndroidARM64},
		{abi.DarwinAMD64, abi.DarwinARM64, abi.IOSAMD64, abi.IOSARM64},
		{abi.DarwinAMD64, abi.DarwinARM64},
		{abi.IOSAMD64, abi.IOSARM64},
		abi.AllTargets,
		{abi.LinuxAMD64, abi.LinuxARM64, abi.AndroidAMD64, abi.AndroidARM64, abi.DarwinAMD64, abi.DarwinARM64},
		{abi.LinuxAMD64, abi.LinuxARM64, abi.LinuxRISCV64, abi.LinuxLOONG64},
		{abi.FreeBSDAMD64, abi.FreeBSDARM64, abi.NetBSDAMD64, abi.NetBSDARM64},
		{abi.LinuxAMD64, abi.LinuxARM64, abi.AndroidARM64},
		{abi.IOSARM64},
	}

	evalTarget := func(expr constraint.Expr, tgt abi.Target) bool {
		return expr.Eval(func(tag string) bool {
			switch tag {
			case tgt.OS, tgt.Arch:
				return true
			case "linux":
				return tgt.OS == "android"
			case "darwin":
				return tgt.OS == "ios"
			default:
				return false
			}
		})
	}

	for _, wantList := range cases {
		tag := formatBuildTag(wantList)
		expr, err := constraint.Parse("//go:build " + tag)
		if err != nil {
			t.Fatalf("formatBuildTag(%v) = %q failed to parse: %v", wantList, tag, err)
		}
		wantSet := make(map[abi.Target]bool, len(wantList))
		for _, w := range wantList {
			wantSet[w] = true
		}
		for _, cand := range abi.AllTargets {
			got := evalTarget(expr, cand)
			if got != wantSet[cand] {
				t.Errorf("tag %q for %v: eval(%s) = %v, want %v", tag, wantList, cand, got, wantSet[cand])
			}
		}
	}
}

func TestCodegenRegressions(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	writeMod := func(dir string) {
		mod := "module example.com/c0reg\n\ngo 1.27.3\n\nrequire (\n\tgithub.com/ebitengine/purego v0.11.1\n\tgithub.com/ekesti/c0 v0.0.0\n)\n\nreplace github.com/ekesti/c0 => " + filepath.ToSlash(repoRoot) + "\n"
		const sum = "github.com/ebitengine/purego v0.11.1 h1:2zpWRSQNVKN4eKsKO9eM1ILDgWfYMY9GwqRmK6XeQ/0=\ngithub.com/ebitengine/purego v0.11.1/go.mod h1:DCHPP08djqhNSoTfImcnHYQRZmd0qhakvrozqaEYhGQ=\n"
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.sum"), []byte(sum), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Amd64-only msgSendStret var must not break ios/arm64 build.
	t.Run("Amd64OnlyStretSplitsIOSArch", func(t *testing.T) {
		dir := t.TempDir()
		writeMod(dir)
		common := `//go:build ios

package iosstret

import "structs"

type Rect struct { _ structs.HostLayout; X, Y, W, H float64 }

var msgSend uintptr
var selFrame uintptr

//c0:objc msgSend=msgSend msgSendStret=msgSendStret noreenter
type api interface {
	//c0:sel selVar=selFrame
	frame(obj uintptr) Rect
}
`
		amdOnly := `//go:build ios && amd64

package iosstret

var msgSendStret uintptr
`
		if err := os.WriteFile(filepath.Join(dir, "api.go"), []byte(common), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stret_amd64.go"), []byte(amdOnly), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := GenerateDir(dir, nil, Options{}); err != nil {
			t.Fatalf("GenerateDir: %v", err)
		}
		for _, tgt := range []abi.Target{abi.IOSAMD64, abi.IOSARM64} {
			cmd := exec.Command("go", "build", ".")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOOS="+tgt.OS, "GOARCH="+tgt.Arch, "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build %s failed: %v\n%s", tgt, err, out)
			}
		}
	})

	// 2. Param names (buf, f, hf, ret, errno), defined uintptr fn type, 9 pointers + large buf,
	//    bool narrowing, pointer-bearing aggregate pinning, and leaf_getter unsafe.Pointer.
	t.Run("LocalsBoolPinsAndDefinedFn", func(t *testing.T) {
		dir := t.TempDir()
		writeMod(dir)
		src := `package reg

import (
	"structs"
	"unsafe"
)

type FuncAddr uintptr

type SliceView struct {
	_    structs.HostLayout
	Data *byte
	Len  uintptr
}

type Big300 struct {
	_    structs.HostLayout
	Data [300]byte
}

type Rec struct {
	_    structs.HostLayout
	Data unsafe.Pointer
}

var symFn, symErrno uintptr

//c0:c reenter
type api interface {
	//c0:fn symFn
	//c0:opt errno=symErrno
	readLike(f uintptr, buf *byte, n uint32, ret *uint32, errno uintptr) bool
	callDefinedFn(fn FuncAddr, x int32) bool
	callNinePtrs(fn uintptr, p0, p1, p2, p3, p4, p5, p6, p7, p8 *byte, big Big300) int32
	callPtrStruct(fn uintptr, v SliceView) int32
}

//c0:leaf_getter field=Data
type recDataCB func(*Rec) unsafe.Pointer
`
		if err := os.WriteFile(filepath.Join(dir, "api.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := GenerateDir(dir, []abi.Target{abi.LinuxAMD64, abi.LinuxARM64, abi.WindowsAMD64}, Options{}); err != nil {
			t.Fatalf("GenerateDir: %v", err)
		}
		linuxGo, err := os.ReadFile(filepath.Join(dir, "c0_gen_linux.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(linuxGo, []byte("uint8(")) {
			t.Fatalf("expected bool return to narrow via uint8(...):\n%s", linuxGo)
		}
		if !bytes.Contains(linuxGo, []byte("ExtraPins")) || !bytes.Contains(linuxGo, []byte("LargeBuf")) {
			t.Fatalf("expected 9+ pointers and >256B buffer to use ExtraPins and LargeBuf:\n%s", linuxGo)
		}
		if !bytes.Contains(linuxGo, []byte("unsafe.Pointer(&v)")) {
			t.Fatalf("expected reentrant pointer-bearing struct to pin &v:\n%s", linuxGo)
		}
		for _, tgt := range []abi.Target{abi.LinuxAMD64, abi.LinuxARM64, abi.WindowsAMD64} {
			cmd := exec.Command("go", "build", ".")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOOS="+tgt.OS, "GOARCH="+tgt.Arch, "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build %s failed: %v\n%s", tgt, err, out)
			}
		}
	})

	// 3. Callback-only package links cleanly under CGO_ENABLED=1 (blank-imports c0/rt).
	t.Run("CallbackOnlyLinksWithCgo", func(t *testing.T) {
		dir := t.TempDir()
		writeMod(dir)
		src := `package main

import "fmt"

//c0:callback target=onCB
type MyCB func(x int32) int32

func onCB(x int32) int32 { return x + 1 }

func main() { fmt.Println(MyCBAddr()) }
`
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		target := abi.LinuxAMD64
		if host, err := abi.ParseTarget(runtime.GOOS + "/" + runtime.GOARCH); err == nil && !host.IsWindows() {
			target = host
		}
		if _, err := GenerateDir(dir, []abi.Target{target}, Options{}); err != nil {
			t.Fatalf("GenerateDir: %v", err)
		}
		goFile := filepath.Join(dir, "c0_gen_"+target.OS+"_"+target.Arch+".go")
		goBytes, err := os.ReadFile(goFile)
		if err != nil {
			t.Fatalf("read %s: %v", goFile, err)
		}
		if !bytes.Contains(goBytes, []byte(`_ "github.com/ekesti/c0/rt"`)) {
			t.Fatalf("expected callback-only Unix file to blank-import c0/rt:\n%s", goBytes)
		}
		if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
			return
		}
		cmd := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(dir, "cb.bin"), ".")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CGO_ENABLED=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("CGO_ENABLED=1 build of callback-only package failed: %v\n%s", err, out)
		}
	})
}
