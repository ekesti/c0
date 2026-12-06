package emit

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ekesti/c0/internal/abi"
)

// TestAssemblyInvariantsAndCLI verifies strict register-safety invariants across
// all 6 targets and exercises the cmd/c0 CLI end-to-end.
func TestAssemblyInvariantsAndCLI(t *testing.T) {
	dir := t.TempDir()

	// Exact replicas of etch's hardest ABI files:
	// 1. gfx/text/rundelegate_darwin.go (*[3]float64 leaf getters + leaf noop)
	// 2. internal/os/windows/uia_*.s (Win64 & WinARM64 float callbacks)
	// 3. internal/gpu/metal/objc_darwin*.go + internal/os/darwin/objc.go (ObjC + stret + HFA + 48B viewport)
	// 4. internal/gpu/d3d11/com_windows.go (COM vtable + COM sret)
	darwinSrc := `//go:build darwin

package etchpat

import (
	"structs"
	"github.com/ebitengine/purego/objc"
)

type id = objc.ID
type cgSize struct { _ structs.HostLayout; W, H float64 }
type nsRect struct { _ structs.HostLayout; X, Y, W, H float64 }
type mtlViewport struct { _ structs.HostLayout; OX, OY, W, H, Z0, Z1 float64 }

var (
	msgSendAddr      uintptr
	msgSendStretAddr uintptr
)

//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
type metalEtch interface {
	//c0:sel setDrawableSize:
	setDrawableSize(layer id, sz cgSize)
	//c0:sel setViewport:
	setViewport(enc id, vp mtlViewport)
	//c0:sel frame
	viewFrame(v id) nsRect
}

//c0:leaf_noop
type runDelegateDealloc func(refCon *[3]float64)
//c0:leaf_getter index=0
type runDelegateAscent func(refCon *[3]float64) float64
//c0:leaf_getter index=1
type runDelegateDescent func(refCon *[3]float64) float64
//c0:leaf_getter index=2
type runDelegateWidth func(refCon *[3]float64) float64
`
	winSrc := `//go:build windows

package etchpat

import "structs"

type d3dViewport struct { _ structs.HostLayout; X, Y, W, H, MinZ, MaxZ float32 }
type d2dMetrics struct { _ structs.HostLayout; A, B, C, D float64 }

//c0:com noreenter
type d3dCtx interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
	//c0:slot 44
	rsSetViewports(self uintptr, num uint32, vp *d3dViewport)
	//c0:slot 50
	getMetrics(self uintptr) d2dMetrics
}

//c0:callback conv=com target=uiaFromPointImpl
type uiaFromPointCB func(this uintptr, x, y float64, out uintptr) uintptr
//c0:callback conv=com target=uiaSetValueImpl
type uiaSetValueCB func(this uintptr, value float64) uintptr

func uiaFromPointImpl(this uintptr, x, y float64, out uintptr) uintptr { return 0 }
func uiaSetValueImpl(this uintptr, value float64) uintptr                { return 0 }
`
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mod := "module example.com/etchpat\n\ngo 1.27.3\n\nrequire (\n\tgithub.com/ebitengine/purego v0.11.1\n\tgithub.com/ekesti/c0 v0.0.0\n)\n\nreplace github.com/ekesti/c0 => " + filepath.ToSlash(repoRoot) + "\n"
	const sum = "github.com/ebitengine/purego v0.11.1 h1:2zpWRSQNVKN4eKsKO9eM1ILDgWfYMY9GwqRmK6XeQ/0=\ngithub.com/ebitengine/purego v0.11.1/go.mod h1:DCHPP08djqhNSoTfImcnHYQRZmd0qhakvrozqaEYhGQ=\n"

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), []byte(sum), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "darwin.go"), []byte(darwinSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "win.go"), []byte(winSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Exercise the actual CLI binary (`go run ./cmd/c0`).
	cliCmd := exec.Command("go", "run", "github.com/ekesti/c0/cmd/c0", "-v", dir)
	cliCmd.Dir = filepath.Join("..", "..")
	if out, err := cliCmd.CombinedOutput(); err != nil {
		t.Fatalf("cmd/c0 failed: %v\n%s", err, out)
	}

	// 1. Apple (darwin/ios) arm64 & rt/rt_unix_arm64.s invariants: never touch R18
	//    (Apple platform register & Android ShadowCallStack register), exact 2-instruction leaf getters.
	darwinARM64Asm, err := os.ReadFile(filepath.Join(dir, "c0_gen_darwin_arm64.s"))
	if err != nil {
		t.Fatal(err)
	}
	asmStr := string(darwinARM64Asm)
	if regexp.MustCompile(`\bR18\b`).MatchString(asmStr) {
		t.Fatalf("darwin/ios arm64 assembly must never touch platform register R18")
	}
	rtUnixARM64, err := os.ReadFile(filepath.Join(repoRoot, "rt", "rt_unix_arm64.s"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`\bR18\b`).MatchString(string(rtUnixARM64)) {
		t.Fatalf("rt/rt_unix_arm64.s must never touch platform register R18 (reserved on darwin/ios/android)")
	}
	for _, want := range []string{"FMOVD 0(R0), F0", "FMOVD 8(R0), F0", "FMOVD 16(R0), F0"} {
		if !strings.Contains(asmStr, want) {
			t.Fatalf("darwin/arm64 leaf getter missing %q:\n%s", want, asmStr)
		}
	}

	// 2. Win64 AMD64 invariants: call stubs must NEVER clobber callee-saved BX/SI/DI/R12..R15.
	winAMD64Asm, err := os.ReadFile(filepath.Join(dir, "c0_gen_windows_amd64.s"))
	if err != nil {
		t.Fatal(err)
	}
	winAsmStr := string(winAMD64Asm)
	if regexp.MustCompile(`\b(BX|SI|DI|R12|R13|R14|R15)\b`).MatchString(winAsmStr) {
		t.Fatalf("windows/amd64 call/thunk stubs must never clobber Win64 callee-saved regs:\n%s", winAsmStr)
	}
	// Verify Win64 COM sret-in-RDX (GP[1]) for getMetrics(self) d2dMetrics!
	winGo, err := os.ReadFile(filepath.Join(dir, "c0_gen_windows.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(winGo), "GP: [8]uintptr{self, uintptr(unsafe.Pointer(&_c0_ret))}") {
		t.Fatalf("windows/amd64 COM getMetrics should pass sret in GP[1] (DX):\n%s", winGo)
	}

	// 3. Win64 ARM64 invariants: UIA thunk preserves R27 & R30 and shifts R1 -> R3 before moving F0/F1!
	winARM64Asm, err := os.ReadFile(filepath.Join(dir, "c0_gen_windows_arm64.s"))
	if err != nil {
		t.Fatal(err)
	}
	winARM64Str := string(winARM64Asm)
	for _, want := range []string{"MOVD R1, R3", "FMOVD F0, R1", "FMOVD F1, R2", "STP (R27, R30), 0(RSP)"} {
		if !strings.Contains(winARM64Str, want) {
			t.Fatalf("windows/arm64 UIA thunk missing %q:\n%s", want, winARM64Str)
		}
	}

	// 4. Cross-compile all 4 generated targets (darwin/windows x amd64/arm64).
	for _, tgt := range []abi.Target{abi.DarwinAMD64, abi.DarwinARM64, abi.WindowsAMD64, abi.WindowsARM64} {
		cmd := exec.Command("go", "build", ".")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOOS="+tgt.OS, "GOARCH="+tgt.Arch, "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build etchpat (%s) failed: %v\n%s", tgt, err, out)
		}
	}

	// 5. RISC-V 64 and LoongArch 64 invariants:
	//    - rt/rt_unix_loong64.s must never touch callee-saved R30
	//    - rt/rt_unix_riscv64.s must never reference assembler temp X31
	//    - generated callbacks save/restore R30 (loong64) and X1 (riscv64), and NaN-box float32.
	rtLA64, err := os.ReadFile(filepath.Join(repoRoot, "rt", "rt_unix_loong64.s"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`\bR30\b`).MatchString(string(rtLA64)) {
		t.Fatalf("rt/rt_unix_loong64.s must never touch callee-saved R30")
	}
	rtRV64, err := os.ReadFile(filepath.Join(repoRoot, "rt", "rt_unix_riscv64.s"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`\bX31\b`).MatchString(string(rtRV64)) {
		t.Fatalf("rt/rt_unix_riscv64.s must never touch assembler temp X31")
	}

	lpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(lpDir, "go.mod"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lpDir, "go.sum"), []byte(sum), 0o644); err != nil {
		t.Fatal(err)
	}
	lpSrc := `//go:build linux && !android

package lp64dpat

import "structs"

type Mixed struct {
	_ structs.HostLayout
	A int32
	B float32
}

var symFn uintptr

//c0:fn symFn noreenter
var callMixed func(m Mixed, x float32, u uint32) float32

//c0:callback target=cbImpl
type floatCB func(a int32, b float32) float32

func cbImpl(a int32, b float32) float32 { return float32(a) + b }
`
	if err := os.WriteFile(filepath.Join(lpDir, "api.go"), []byte(lpSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateDir(lpDir, []abi.Target{abi.LinuxRISCV64, abi.LinuxLOONG64}, Options{}); err != nil {
		t.Fatalf("GenerateDir LP64D: %v", err)
	}
	lpGo, err := os.ReadFile(filepath.Join(lpDir, "c0_gen_linux.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lpGo), "| 0xffffffff00000000") {
		t.Fatalf("LP64D Go lowering must NaN-box float32 register args:\n%s", lpGo)
	}
	if !strings.Contains(string(lpGo), "int64(int32(") {
		t.Fatalf("LP64D Go lowering must sign-extend int32/uint32 register args:\n%s", lpGo)
	}
	rvAsm, err := os.ReadFile(filepath.Join(lpDir, "c0_gen_linux_riscv64.s"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`\bX31\b`).MatchString(string(rvAsm)) {
		t.Fatalf("riscv64 callback asm must never touch X31:\n%s", rvAsm)
	}
	if !strings.Contains(string(rvAsm), "MOVF ") {
		t.Fatalf("riscv64 float32 callback must use MOVF for automatic NaN-boxing:\n%s", rvAsm)
	}
	laAsm, err := os.ReadFile(filepath.Join(lpDir, "c0_gen_linux_loong64.s"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(laAsm), "MOVV R30,") || !strings.Contains(string(laAsm), ", R30") {
		t.Fatalf("loong64 callback asm must save and restore R30:\n%s", laAsm)
	}
	for _, tgt := range []abi.Target{abi.LinuxRISCV64, abi.LinuxLOONG64} {
		cmd := exec.Command("go", "build", ".")
		cmd.Dir = lpDir
		cmd.Env = append(os.Environ(), "GOOS="+tgt.OS, "GOARCH="+tgt.Arch, "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build lp64dpat (%s) failed: %v\n%s", tgt, err, out)
		}
	}
}
