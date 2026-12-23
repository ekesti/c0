package c0_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ekesti.dev/c0/internal/abi"
	"ekesti.dev/c0/internal/emit"
)

func oracleGoMod(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	return "module example.com/c0oracle\n\ngo 1.27.3\n\nrequire (\n\tgithub.com/ebitengine/purego v0.11.1\n\tekesti.dev/c0 v0.0.0\n)\n\nreplace ekesti.dev/c0 => " + filepath.ToSlash(repoRoot) + "\n"
}

const puregoSum = `github.com/ebitengine/purego v0.11.1 h1:2zpWRSQNVKN4eKsKO9eM1ILDgWfYMY9GwqRmK6XeQ/0=
github.com/ebitengine/purego v0.11.1/go.mod h1:DCHPP08djqhNSoTfImcnHYQRZmd0qhakvrozqaEYhGQ=
`

func oracleTarget(t *testing.T) abi.Target {
	t.Helper()
	if raw := os.Getenv("C0_ORACLE_TARGET"); raw != "" {
		tgt, err := abi.ParseTarget(raw)
		if err != nil {
			t.Fatalf("invalid C0_ORACLE_TARGET %q: %v", raw, err)
		}
		return tgt
	}
	tgt := abi.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if err := tgt.Validate(); err != nil {
		t.Skipf("host target %s not supported: %v", tgt, err)
	}
	return tgt
}

func oracleTestCmd(dir string, tgt abi.Target, extraArgs ...string) *exec.Cmd {
	args := []string{"test", "-v", "-count=1"}
	if tgt.OS == "freebsd" {
		args = append(args, "-gcflags=github.com/ebitengine/purego/internal/fakecgo=-std")
	}
	if execWrapper := os.Getenv("C0_ORACLE_EXEC"); execWrapper != "" {
		args = append(args, "-exec="+execWrapper)
	}
	args = append(args, extraArgs...)
	args = append(args, ".")
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+tgt.OS, "GOARCH="+tgt.Arch)
	return cmd
}

func compileCSharedLib(t *testing.T, dir string, tgt abi.Target, cSrc string) string {
	t.Helper()
	cc := os.Getenv("C0_ORACLE_CC")
	if cc == "" {
		var err error
		cc, err = exec.LookPath("cc")
		if err != nil {
			cc, err = exec.LookPath("gcc")
			if err != nil {
				cc, err = exec.LookPath("clang")
				if err != nil {
					t.Skip("no C compiler (cc/gcc/clang) in PATH")
				}
			}
		}
	}
	cPath := filepath.Join(dir, "oracle.c")
	if err := os.WriteFile(cPath, []byte(cSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	var (
		soPath string
		args   []string
	)
	if tgt.OS == "darwin" {
		soPath = filepath.Join(dir, "liboracle.dylib")
		args = []string{"-O2", "-Wall", "-Wextra", "-Werror", "-dynamiclib", cPath, "-o", soPath}
	} else {
		soPath = filepath.Join(dir, "liboracle.so")
		args = []string{"-O2", "-Wall", "-Wextra", "-Werror", "-shared", "-fPIC", cPath, "-o", soPath}
	}
	cmd := exec.Command(cc, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile C oracle failed: %v\n%s\n--- C source ---\n%s", err, out, cSrc)
	}
	return soPath
}

func isUnixOracleOS(goos string) bool {
	return goos == "linux" || goos == "darwin" || goos == "freebsd" || goos == "netbsd"
}

func TestOracleCallsCallbacksAndBenchmarks(t *testing.T) {
	tgt := oracleTarget(t)
	if !isUnixOracleOS(tgt.OS) {
		t.Skipf("Unix C oracle skipped on %s", tgt)
	}
	dir := t.TempDir()

	cSrc := `#include <stdint.h>
#include <stdbool.h>
#include <stddef.h>
#include <errno.h>
#if defined(__x86_64__)
#include <emmintrin.h>
#endif

typedef struct { int64_t a; int64_t b; } PairInt;
typedef struct { double x; double y; } PairFloat;
typedef struct { int32_t a; double b; } MixedIntFloat;
typedef struct { double a; int32_t b; } MixedFloatInt;
typedef struct { float a; float b; float c; } ThreeFloats;
typedef struct { int32_t a; int16_t b; } Odd6;
typedef struct { double x, y, w, h; } Rect4D;
typedef struct { double ox, oy, w, h, z0, z1; } Viewport48;
typedef struct { double ascent, descent, width; } RunMetrics;

// Explicit 16-byte aligned check: on x86_64 crashes with SIGSEGV if SP % 16 != 0 at CALL.
double check_stack_align(double a, double b) {
#if defined(__x86_64__)
    __m128d v __attribute__((aligned(16)));
    double buf[2] __attribute__((aligned(16))) = {a, b};
    __asm__ volatile ("movapd %1, %0" : "=x"(v) : "m"(buf));
    double out[2] __attribute__((aligned(16)));
    __asm__ volatile ("movapd %1, %0" : "=m"(out) : "x"(v));
    return out[0] + out[1] * 2.0;
#else
    double buf[2] __attribute__((aligned(16))) = {a, b};
    if (((uintptr_t)&buf & 15) != 0) return -1.0;
    return buf[0] + buf[1] * 2.0;
#endif
}

double mix_scalars(bool flag, int8_t i8, uint16_t u16, int32_t i32, int64_t i64, float f32, double f64, int32_t *out) {
    if (out) *out = i32 + (flag ? 100 : -100);
    return (double)i8 + (double)u16 + (double)i32 + (double)i64 + (double)f32 + f64;
}

double many_args(
    int64_t a0, int64_t a1, int64_t a2, int64_t a3, int64_t a4,
    int64_t a5, int64_t a6, int64_t a7, int64_t a8,
    double f0, double f1, double f2, double f3, double f4,
    double f5, double f6, double f7, double f8
) {
    double s = 0;
    s += (double)(a0*1 + a1*2 + a2*3 + a3*4 + a4*5 + a5*6 + a6*7 + a7*8 + a8*9);
    s += f0*10 + f1*20 + f2*30 + f3*40 + f4*50 + f5*60 + f6*70 + f7*80 + f8*90;
    return s;
}

PairInt pair_int_op(PairInt p, int64_t delta) {
    PairInt r = { p.a + delta, p.b - delta };
    return r;
}

PairFloat pair_float_op(PairFloat p, double scale) {
    PairFloat r = { p.x * scale, p.y + scale };
    return r;
}

MixedIntFloat mixed_if_op(MixedIntFloat m, int32_t da, double db) {
    MixedIntFloat r = { m.a + da, m.b + db };
    return r;
}

MixedFloatInt mixed_fi_op(MixedFloatInt m, double da, int32_t db) {
    MixedFloatInt r = { m.a + da, m.b + db };
    return r;
}

ThreeFloats three_floats_op(ThreeFloats t, float k) {
    ThreeFloats r = { t.a + k, t.b + 2*k, t.c + 3*k };
    return r;
}

Odd6 odd6_op(Odd6 o, int32_t da, int16_t db) {
    Odd6 r = { o.a + da, (int16_t)(o.b + db) };
    return r;
}

Rect4D rect_make(double x, double y, double w, double h) {
    Rect4D out = { x, y, w, h };
    return out;
}

Rect4D rect_transform(Rect4D r, double dx, double dy) {
    Rect4D out = { r.x + dx, r.y + dy, r.w * 2.0, r.h * 3.0 };
    return out;
}

Viewport48 viewport_shift(Viewport48 v, double d) {
    Viewport48 out = { v.ox + d, v.oy + d, v.w, v.h, v.z0 + d, v.z1 + d };
    return out;
}

// SysV all-or-nothing spill: 5 GP regs + 16B PairInt (spills wholly) + trailing int64 (in R9).
int64_t all_or_nothing(int64_t a0, int64_t a1, int64_t a2, int64_t a3, int64_t a4, PairInt p, int64_t tail) {
    return a0 + a1*2 + a2*3 + a3*4 + a4*5 + p.a*10 + p.b*20 + tail*100;
}

// Callbacks
typedef double (*float_cb_t)(int32_t a, double b, MixedIntFloat m, Rect4D r);
double invoke_float_cb(float_cb_t cb, int32_t a, double b, MixedIntFloat m, Rect4D r) {
    return cb(a, b, m, r) + 0.5;
}

typedef Rect4D (*rect_cb_t)(Rect4D r, MixedFloatInt m, int32_t depth);
Rect4D invoke_rect_cb(rect_cb_t cb, Rect4D r, MixedFloatInt m, int32_t depth) {
    Rect4D res = cb(r, m, depth);
    res.x += 1.0;
    res.h += 2.0;
    return res;
}

typedef double (*many_cb_t)(
    int64_t a0, int64_t a1, int64_t a2, int64_t a3, int64_t a4,
    int64_t a5, int64_t a6, int64_t a7,
    double f0, double f1, double f2, double f3, double f4,
    double f5, double f6, double f7, double f8
);
double invoke_many_cb(many_cb_t cb) {
    return cb(1, 2, 3, 4, 5, 6, 7, 8, 1.5, 2.5, 3.5, 4.5, 5.5, 6.5, 7.5, 8.5, 9.5);
}

typedef double (*getter_fn_t)(const RunMetrics *m);
typedef void (*dealloc_fn_t)(const RunMetrics *m);
double invoke_leaf_getters(const RunMetrics *m, getter_fn_t ga, getter_fn_t gd, getter_fn_t gw, dealloc_fn_t df) {
    double s = ga(m) + gd(m)*10.0 + gw(m)*100.0;
    df(m);
    return s;
}

// Minimal fast scalar call for benchmarking.
int64_t bench_add2(int64_t a, int64_t b) { return a + b; }
double bench_mix4(int64_t a, double b, int64_t c, double d) { return (double)a + b + (double)c + d; }

int32_t fail_with_errno(int32_t code) {
    errno = code;
    return -1;
}
int *get_errno_ptr(void) { return &errno; }

typedef void (*grow_cb_t)(int32_t depth);
int32_t write_out_after_cb(grow_cb_t cb, int32_t depth, int32_t val, int32_t *out) {
    if (cb) cb(depth);
    *out = val;
    return val + 1;
}
`
	soPath := compileCSharedLib(t, dir, tgt, cSrc)

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(oracleGoMod(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), []byte(puregoSum), 0o644); err != nil {
		t.Fatal(err)
	}

	specGo := `package c0oracle

import "structs"

type PairInt struct {
	_ structs.HostLayout
	A int64
	B int64
}

type PairFloat struct {
	_ structs.HostLayout
	X float64
	Y float64
}

type MixedIntFloat struct {
	_ structs.HostLayout
	A int32
	B float64
}

type MixedFloatInt struct {
	_ structs.HostLayout
	A float64
	B int32
}

type ThreeFloats struct {
	_ structs.HostLayout
	A float32
	B float32
	C float32
}

type Odd6 struct {
	_ structs.HostLayout
	A int32
	B int16
}

type Rect4D struct {
	_ structs.HostLayout
	X float64
	Y float64
	W float64
	H float64
}

type Viewport48 struct {
	_  structs.HostLayout
	OX float64
	OY float64
	W  float64
	H  float64
	Z0 float64
	Z1 float64
}

type RunMetrics struct {
	_       structs.HostLayout
	Ascent  float64
	Descent float64
	Width   float64
}

var (
	errnoLocFn   uintptr
	symBenchAdd2 uintptr
	symFailErrno uintptr
)

//c0:fn symBenchAdd2 noreenter
var varBenchAdd2 func(a, b int64) int64

//c0:fn symFailErrno noreenter errno=errnoLocFn
var varFailErrno func(code int32) (int32, uintptr)

//c0:c noreenter
type oracleAPI interface {
	//c0:opt errno=errnoLocFn
	cFailWithErrno(fn uintptr, code int32) int32
	cCheckStackAlign(fn uintptr, a, b float64) float64
	cMixScalars(fn uintptr, flag bool, i8 int8, u16 uint16, i32 int32, i64 int64, f32 float32, f64 float64, out *int32) float64
	cManyArgs(fn uintptr, a0, a1, a2, a3, a4, a5, a6, a7, a8 int64, f0, f1, f2, f3, f4, f5, f6, f7, f8 float64) float64
	cPairIntOp(fn uintptr, p PairInt, delta int64) PairInt
	cPairFloatOp(fn uintptr, p PairFloat, scale float64) PairFloat
	cMixedIFOp(fn uintptr, m MixedIntFloat, da int32, db float64) MixedIntFloat
	cMixedFIOp(fn uintptr, m MixedFloatInt, da float64, db int32) MixedFloatInt
	cThreeFloatsOp(fn uintptr, t ThreeFloats, k float32) ThreeFloats
	cOdd6Op(fn uintptr, o Odd6, da int32, db int16) Odd6
	cRectMake(fn uintptr, x, y, w, h float64) Rect4D
	cRectTransform(fn uintptr, r Rect4D, dx, dy float64) Rect4D
	cViewportShift(fn uintptr, v Viewport48, d float64) Viewport48
	cAllOrNothing(fn uintptr, a0, a1, a2, a3, a4 int64, p PairInt, tail int64) int64
	cInvokeLeafGetters(fn uintptr, m *RunMetrics, ga, gd, gw, df uintptr) float64
	cBenchAdd2(fn uintptr, a, b int64) int64
	cBenchMix4(fn uintptr, a int64, b float64, c int64, d float64) float64

	//c0:opt reenter
	cInvokeFloatCB(fn uintptr, cb uintptr, a int32, b float64, m MixedIntFloat, r Rect4D) float64
	//c0:opt reenter
	cInvokeRectCB(fn uintptr, cb uintptr, r Rect4D, m MixedFloatInt, depth int32) Rect4D
	//c0:opt reenter
	cInvokeManyCB(fn uintptr, cb uintptr) float64
	//c0:opt reenter
	cBenchAdd2Reenter(fn uintptr, a, b int64) int64
}

//c0:callback target=goFloatCB
type FloatCB func(a int32, b float64, m MixedIntFloat, r Rect4D) float64

//c0:callback target=goRectCB
type RectCB func(r Rect4D, m MixedFloatInt, depth int32) Rect4D

//c0:callback target=goManyCB
type ManyCB func(a0, a1, a2, a3, a4, a5, a6, a7 int64, f0, f1, f2, f3, f4, f5, f6, f7, f8 float64) float64

//c0:callback target=goGrowOnlyCB
type GrowOnlyCB func(depth int32)

//c0:leaf_getter field=Ascent
type LeafAscent func(m *RunMetrics) float64

//c0:leaf_getter field=Descent
type LeafDescent func(m *RunMetrics) float64

//c0:leaf_getter field=Width
type LeafWidth func(m *RunMetrics) float64

//c0:leaf_noop
type LeafDealloc func(m *RunMetrics)

func goFloatCB(a int32, b float64, m MixedIntFloat, r Rect4D) float64 {
	return float64(a) + b + float64(m.A) + m.B + r.X + r.Y + r.W + r.H
}

// Force significant Go goroutine stack growth inside a synchronous C->Go callback
// to prove reenter frames survive stack relocation with zero use-after-free.
func growStack(depth int32) float64 {
	var buf [512]byte
	buf[0] = byte(depth)
	if depth <= 0 {
		return float64(buf[0])
	}
	return growStack(depth-1) + float64(buf[0]&1)
}

func goRectCB(r Rect4D, m MixedFloatInt, depth int32) Rect4D {
	extra := growStack(depth)
	return Rect4D{
		X: r.X + m.A + extra,
		Y: r.Y + float64(m.B),
		W: r.W * 2,
		H: r.H + 5,
	}
}

func goManyCB(a0, a1, a2, a3, a4, a5, a6, a7 int64, f0, f1, f2, f3, f4, f5, f6, f7, f8 float64) float64 {
	return float64(a0+a1+a2+a3+a4+a5+a6+a7) + f0 + f1 + f2 + f3 + f4 + f5 + f6 + f7 + f8
}

func goGrowOnlyCB(depth int32) {
	_ = growStack(depth)
}
`
	if err := os.WriteFile(filepath.Join(dir, "oracle.go"), []byte(specGo), 0o644); err != nil {
		t.Fatal(err)
	}

	testGo := fmt.Sprintf(`package c0oracle

import (
	"fmt"
	"math"
	"runtime"
	"testing"
	"unsafe"

	c0rt "ekesti.dev/c0/rt"
	"github.com/ebitengine/purego"
)

func openOracle(tb testing.TB) uintptr {
	tb.Helper()
	h, err := purego.Dlopen(%q, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		tb.Fatalf("dlopen: %%v", err)
	}
	return h
}

func sym(tb testing.TB, h uintptr, name string) uintptr {
	tb.Helper()
	p, err := purego.Dlsym(h, name)
	if err != nil {
		tb.Fatalf("dlsym %%s: %%v", name, err)
	}
	return p
}

func TestAllABIPaths(t *testing.T) {
	h := openOracle(t)
	errnoLocFn = sym(t, h, "get_errno_ptr")
	symBenchAdd2 = sym(t, h, "bench_add2")
	symFailErrno = sym(t, h, "fail_with_errno")

	if r, e := cFailWithErrno(symFailErrno, 22); r != -1 || e != 22 {
		t.Fatalf("fail_with_errno(22) = (%%d, %%d), want (-1, 22)", r, e)
	}
	if got := varBenchAdd2(19, 23); got != 42 {
		t.Fatalf("varBenchAdd2(19, 23) = %%d, want 42", got)
	}
	if allocs := testing.AllocsPerRun(1000, func() { _ = varBenchAdd2(1, 2) }); allocs != 0 {
		t.Fatalf("varBenchAdd2 allocs = %%v, want 0", allocs)
	}
	if r, e := varFailErrno(13); r != -1 || e != 13 {
		t.Fatalf("varFailErrno(13) = (%%d, %%d), want (-1, 13)", r, e)
	}

	if got := cCheckStackAlign(sym(t, h, "check_stack_align"), 3.25, 4.5); got != 12.25 {
		t.Fatalf("check_stack_align = %%v, want 12.25", got)
	}

	var out int32
	if got := cMixScalars(sym(t, h, "mix_scalars"), true, -5, 1000, 42, -99, 1.5, 2.25, &out); got != 941.75 || out != 142 {
		t.Fatalf("mix_scalars = (%%v, out=%%d), want (941.75, 142)", got, out)
	}

	if got := cManyArgs(sym(t, h, "many_args"), 1, 2, 3, 4, 5, 6, 7, 8, 9, 1, 2, 3, 4, 5, 6, 7, 8, 9); got != 285+2850 {
		t.Fatalf("many_args = %%v, want 3135", got)
	}

	if got := cPairIntOp(sym(t, h, "pair_int_op"), PairInt{A: 10, B: 20}, 7); got != (PairInt{A: 17, B: 13}) {
		t.Fatalf("pair_int_op = %%+v", got)
	}
	if got := cPairFloatOp(sym(t, h, "pair_float_op"), PairFloat{X: 3, Y: 4}, 2.5); got != (PairFloat{X: 7.5, Y: 6.5}) {
		t.Fatalf("pair_float_op = %%+v", got)
	}
	if got := cMixedIFOp(sym(t, h, "mixed_if_op"), MixedIntFloat{A: 11, B: 2.5}, 4, 1.25); got != (MixedIntFloat{A: 15, B: 3.75}) {
		t.Fatalf("mixed_if_op = %%+v", got)
	}
	if got := cMixedFIOp(sym(t, h, "mixed_fi_op"), MixedFloatInt{A: 5.5, B: -3}, 0.5, 10); got != (MixedFloatInt{A: 6.0, B: 7}) {
		t.Fatalf("mixed_fi_op = %%+v", got)
	}
	if got := cThreeFloatsOp(sym(t, h, "three_floats_op"), ThreeFloats{A: 1, B: 2, C: 3}, 0.5); got != (ThreeFloats{A: 1.5, B: 3.0, C: 4.5}) {
		t.Fatalf("three_floats_op = %%+v", got)
	}
	if got := cOdd6Op(sym(t, h, "odd6_op"), Odd6{A: 100000, B: -300}, 23, 50); got != (Odd6{A: 100023, B: -250}) {
		t.Fatalf("odd6_op = %%+v", got)
	}
	if got := cRectTransform(sym(t, h, "rect_transform"), Rect4D{X: 1, Y: 2, W: 3, H: 4}, 10, 20); got != (Rect4D{X: 11, Y: 22, W: 6, H: 12}) {
		t.Fatalf("rect_transform = %%+v", got)
	}
	if got := cViewportShift(sym(t, h, "viewport_shift"), Viewport48{OX: 1, OY: 2, W: 800, H: 600, Z0: 0, Z1: 1}, 0.5); got != (Viewport48{OX: 1.5, OY: 2.5, W: 800, H: 600, Z0: 0.5, Z1: 1.5}) {
		t.Fatalf("viewport_shift = %%+v", got)
	}
	if got := cAllOrNothing(sym(t, h, "all_or_nothing"), 1, 2, 3, 4, 5, PairInt{A: 6, B: 7}, 8); got != 1+4+9+16+25+60+140+800 {
		t.Fatalf("all_or_nothing = %%d", got)
	}

	// Unix crosscall2 callback returning float64
	gotFloatCB := cInvokeFloatCB(sym(t, h, "invoke_float_cb"), FloatCBAddr(), 3, 1.5, MixedIntFloat{A: 4, B: 2.5}, Rect4D{X: 1, Y: 2, W: 3, H: 4})
	if gotFloatCB != 21.5 {
		t.Fatalf("invoke_float_cb = %%v, want 21.5", gotFloatCB)
	}

	// Reentrant callback forcing ~100KB Go stack growth + >16B sret Rect4D return!
	gotRectCB := cInvokeRectCB(sym(t, h, "invoke_rect_cb"), RectCBAddr(), Rect4D{X: 10, Y: 20, W: 30, H: 40}, MixedFloatInt{A: 2.5, B: 7}, 200)
	// growStack(200) sums 100 odd numbers -> 100.0; C adds x+=1, h+=2
	wantRect := Rect4D{X: 113.5, Y: 27, W: 60, H: 47}
	if gotRectCB != wantRect {
		t.Fatalf("invoke_rect_cb = %%+v, want %%+v", gotRectCB, wantRect)
	}

	// Callback receiving spilled GP + XMM stack args
	if gotMany := cInvokeManyCB(sym(t, h, "invoke_many_cb"), ManyCBAddr()); math.Abs(gotMany-85.5) > 1e-9 {
		t.Fatalf("invoke_many_cb = %%v, want 85.5", gotMany)
	}

	// Leaf getters + leaf noop
	metrics := RunMetrics{Ascent: 12.5, Descent: 3.25, Width: 8.75}
	gotLeaf := cInvokeLeafGetters(sym(t, h, "invoke_leaf_getters"), &metrics, LeafAscentAddr(), LeafDescentAddr(), LeafWidthAddr(), LeafDeallocAddr())
	if gotLeaf != 12.5+32.5+875.0 {
		t.Fatalf("invoke_leaf_getters = %%v, want 920", gotLeaf)
	}

	// Stack-growth pointer-escape regression tests:
	// 1) Direct c0rt.ReenterGP4 with a stack-growing C->Go callback writing back to &local.
	fnWriteOut := sym(t, h, "write_out_after_cb")
	var cbOut int32
	if got := int32(c0rt.ReenterGP4(fnWriteOut, GrowOnlyCBAddr(), 200, 777, uintptr(unsafe.Pointer(&cbOut)))); got != 778 || cbOut != 777 {
		t.Fatalf("ReenterGP4 stack-growth out-param = (ret=%%d, out=%%d), want (778, 777)", got, cbOut)
	}
	// 2) Sweep fresh-goroutine stack depths to trigger stack splits right on cgocall entry
	//    across direct c0rt.GP4, GPFP (cMixScalars), and noreenter RetIndirect (cRectTransform).
	fnMixScalars := sym(t, h, "mix_scalars")
	fnRectSRet := sym(t, h, "rect_transform")
	errCh := make(chan error, 1)
	for depth := 0; depth < 96; depth++ {
		d := depth
		go func() {
			var recurse func(n int)
			recurse = func(n int) {
				var pad [24]byte
				pad[0] = byte(n)
				if n > 0 {
					recurse(n - 1)
					return
				}
				var gpOut int32
				if got := int32(c0rt.GP4(fnWriteOut, 0, 0, uintptr(500+d)+uintptr(pad[0])*0, uintptr(unsafe.Pointer(&gpOut)))); got != int32(501+d) || gpOut != int32(500+d) {
					errCh <- fmt.Errorf("GP4 depth %%d: got (%%d, %%d)", d, got, gpOut)
					return
				}
				var mixOut int32
				if got := cMixScalars(fnMixScalars, true, -5, 1000, int32(42+d), -99, 1.5, 2.25, &mixOut); got != float64(941.75+float64(d)) || mixOut != int32(142+d) {
					errCh <- fmt.Errorf("GPFP depth %%d: got (%%v, %%d)", d, got, mixOut)
					return
				}
				gotRect := cRectTransform(fnRectSRet, Rect4D{X: float64(d), Y: 2, W: 3, H: 4}, 10, 20)
				wantRect := Rect4D{X: float64(d) + 10, Y: 22, W: 6, H: 12}
				if gotRect != wantRect {
					errCh <- fmt.Errorf("RetIndirect depth %%d: got %%+v, want %%+v", d, gotRect, wantRect)
					return
				}
				errCh <- nil
			}
			recurse(d)
		}()
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}

	// Zero-allocation gate for noreenter calls!
	fnAdd := sym(t, h, "bench_add2")
	fnMix := sym(t, h, "bench_mix4")
	fnRectMake := sym(t, h, "rect_make")
	fnRect := sym(t, h, "rect_transform")
	if allocs := testing.AllocsPerRun(1000, func() { _ = cBenchAdd2(fnAdd, 1, 2) }); allocs != 0 {
		t.Fatalf("cBenchAdd2 allocs = %%v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(1000, func() { _ = cBenchMix4(fnMix, 1, 2.5, 3, 4.5) }); allocs != 0 {
		t.Fatalf("cBenchMix4 allocs = %%v, want 0", allocs)
	}
	// Pure scalar-input RetIndirect (Frame.SRet) must stay 0-alloc on every arch (including riscv64/loong64).
	if allocs := testing.AllocsPerRun(1000, func() { _ = cRectMake(fnRectMake, 1, 2, 3, 4) }); allocs != 0 {
		t.Fatalf("cRectMake allocs = %%v, want 0", allocs)
	}
	// On LP64D (riscv64/loong64), >16B Rect4D argument uses PassIndirect via GP reg,
	// whose buffer intentionally escapes via c0rt.Ptr for stack-growth safety (1 alloc).
	maxRectTransformAllocs := 0.0
	if runtime.GOARCH == "riscv64" || runtime.GOARCH == "loong64" {
		maxRectTransformAllocs = 1.0
	}
	if allocs := testing.AllocsPerRun(1000, func() { _ = cRectTransform(fnRect, Rect4D{X: 1, Y: 2, W: 3, H: 4}, 1, 2) }); allocs > maxRectTransformAllocs {
		t.Fatalf("cRectTransform allocs = %%v, want <= %%v", allocs, maxRectTransformAllocs)
	}
}

func BenchmarkComparePurego(b *testing.B) {
	h := openOracle(b)
	fnAdd := sym(b, h, "bench_add2")
	fnMix := sym(b, h, "bench_mix4")
	fnRect := sym(b, h, "rect_transform")

	var pgAdd func(int64, int64) int64
	var pgMix func(int64, float64, int64, float64) float64
	var pgRect func(Rect4D, float64, float64) Rect4D
	purego.RegisterFunc(&pgAdd, fnAdd)
	purego.RegisterFunc(&pgMix, fnMix)
	purego.RegisterFunc(&pgRect, fnRect)

	b.Run("Add2/c0_noreenter", func(b *testing.B) {
		b.ReportAllocs()
		var s int64
		for b.Loop() {
			s += cBenchAdd2(fnAdd, 1, 2)
		}
		_ = s
	})
	b.Run("Add2/c0_reenter", func(b *testing.B) {
		b.ReportAllocs()
		var s int64
		for b.Loop() {
			s += cBenchAdd2Reenter(fnAdd, 1, 2)
		}
		_ = s
	})
	b.Run("Add2/purego_SyscallN", func(b *testing.B) {
		b.ReportAllocs()
		var s uintptr
		for b.Loop() {
			r, _, _ := purego.SyscallN(fnAdd, 1, 2)
			s += r
		}
		_ = s
	})
	b.Run("Add2/purego_RegisterFunc", func(b *testing.B) {
		b.ReportAllocs()
		var s int64
		for b.Loop() {
			s += pgAdd(1, 2)
		}
		_ = s
	})
	b.Run("Mix4/c0_noreenter", func(b *testing.B) {
		b.ReportAllocs()
		var s float64
		for b.Loop() {
			s += cBenchMix4(fnMix, 1, 2.5, 3, 4.5)
		}
		_ = s
	})
	b.Run("Mix4/purego_RegisterFunc", func(b *testing.B) {
		b.ReportAllocs()
		var s float64
		for b.Loop() {
			s += pgMix(1, 2.5, 3, 4.5)
		}
		_ = s
	})
	b.Run("Rect32B/c0_noreenter", func(b *testing.B) {
		b.ReportAllocs()
		var r Rect4D
		for b.Loop() {
			r = cRectTransform(fnRect, Rect4D{X: 1, Y: 2, W: 3, H: 4}, 1, 2)
		}
		_ = r
	})
	b.Run("Rect32B/purego_RegisterFunc", func(b *testing.B) {
		b.ReportAllocs()
		var r Rect4D
		for b.Loop() {
			r = pgRect(Rect4D{X: 1, Y: 2, W: 3, H: 4}, 1, 2)
		}
		_ = r
	})
}
`, soPath)
	if err := os.WriteFile(filepath.Join(dir, "oracle_test.go"), []byte(testGo), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := emit.GenerateDir(dir, []abi.Target{tgt}, emit.Options{Prefix: "zz"}); err != nil {
		t.Fatalf("GenerateDir: %v", err)
	}

	var extra []string
	if os.Getenv("C0_ORACLE_EXEC") == "" {
		extra = []string{"-bench=.", "-benchtime=100ms"}
	}
	cmd := oracleTestCmd(dir, tgt, extra...)
	out, err := cmd.CombinedOutput()
	t.Logf("\n%s", out)
	if err != nil {
		t.Fatalf("oracle test failed: %v", err)
	}
}

// TestOracleDifferentialFuzzer generates 80 random C signatures (covering ints,
// floats, mixed 6B..48B structs, stack spilling, and sret returns), compiles C
// with host gcc -O2, generates c0 stubs, and verifies bit-exact roundtrip.
func TestOracleDifferentialFuzzer(t *testing.T) {
	tgt := oracleTarget(t)
	if !isUnixOracleOS(tgt.OS) {
		t.Skipf("Unix differential fuzzer skipped on %s", tgt)
	}
	dir := t.TempDir()

	type fuzzType struct {
		goName string
		cName  string
		cExpr  func(v string) string // C uint64 contribution
		goExpr func(v string) string // Go uint64 contribution
		cMake  func(seed uint64) string
		goMake func(seed uint64) string
	}

	pool := []fuzzType{
		{
			goName: "int8", cName: "int8_t",
			cExpr:  func(v string) string { return fmt.Sprintf("(uint64_t)(int64_t)(%s)", v) },
			goExpr: func(v string) string { return fmt.Sprintf("uint64(int64(%s))", v) },
			cMake:  func(s uint64) string { return fmt.Sprintf("(int8_t)(%d)", int8(s)) },
			goMake: func(s uint64) string { return fmt.Sprintf("int8(%d)", int8(s)) },
		},
		{
			goName: "uint16", cName: "uint16_t",
			cExpr:  func(v string) string { return fmt.Sprintf("(uint64_t)(%s)", v) },
			goExpr: func(v string) string { return fmt.Sprintf("uint64(%s)", v) },
			cMake:  func(s uint64) string { return fmt.Sprintf("(uint16_t)(%dU)", uint16(s)) },
			goMake: func(s uint64) string { return fmt.Sprintf("uint16(%d)", uint16(s)) },
		},
		{
			goName: "int32", cName: "int32_t",
			cExpr:  func(v string) string { return fmt.Sprintf("(uint64_t)(uint32_t)(%s)", v) },
			goExpr: func(v string) string { return fmt.Sprintf("uint64(uint32(%s))", v) },
			cMake:  func(s uint64) string { return fmt.Sprintf("(int32_t)(%d)", int32(s)) },
			goMake: func(s uint64) string { return fmt.Sprintf("int32(%d)", int32(s)) },
		},
		{
			goName: "uint64", cName: "uint64_t",
			cExpr:  func(v string) string { return v },
			goExpr: func(v string) string { return v },
			cMake:  func(s uint64) string { return fmt.Sprintf("%dULL", s) },
			goMake: func(s uint64) string { return fmt.Sprintf("uint64(%d)", s) },
		},
		{
			goName: "float32", cName: "float",
			cExpr:  func(v string) string { return fmt.Sprintf("(uint64_t)(int64_t)(%s)", v) },
			goExpr: func(v string) string { return fmt.Sprintf("uint64(int64(%s))", v) },
			cMake:  func(s uint64) string { return fmt.Sprintf("(float)(%d)", int(s%251)-120) },
			goMake: func(s uint64) string { return fmt.Sprintf("float32(%d)", int(s%251)-120) },
		},
		{
			goName: "float64", cName: "double",
			cExpr:  func(v string) string { return fmt.Sprintf("(uint64_t)(int64_t)(%s)", v) },
			goExpr: func(v string) string { return fmt.Sprintf("uint64(int64(%s))", v) },
			cMake:  func(s uint64) string { return fmt.Sprintf("(double)(%d)", int(s%4093)-2000) },
			goMake: func(s uint64) string { return fmt.Sprintf("float64(%d)", int(s%4093)-2000) },
		},
		{
			goName: "S6", cName: "S6",
			cExpr: func(v string) string {
				return fmt.Sprintf("((uint64_t)(uint32_t)%s.a ^ ((uint64_t)(uint16_t)%s.b << 17))", v, v)
			},
			goExpr: func(v string) string {
				return fmt.Sprintf("(uint64(uint32(%s.A)) ^ (uint64(uint16(%s.B)) << 17))", v, v)
			},
			cMake:  func(s uint64) string { return fmt.Sprintf("(S6){%d, %d}", int32(s), int16(s>>16)) },
			goMake: func(s uint64) string { return fmt.Sprintf("S6{A: %d, B: %d}", int32(s), int16(s>>16)) },
		},
		{
			goName: "S12F", cName: "S12F",
			cExpr: func(v string) string {
				return fmt.Sprintf("((uint64_t)(int64_t)%s.a + (uint64_t)(int64_t)%s.b*3 + (uint64_t)(int64_t)%s.c*7)", v, v, v)
			},
			goExpr: func(v string) string {
				return fmt.Sprintf("(uint64(int64(%s.A)) + uint64(int64(%s.B))*3 + uint64(int64(%s.C))*7)", v, v, v)
			},
			cMake: func(s uint64) string {
				return fmt.Sprintf("(S12F){(float)%d, (float)%d, (float)%d}", int(s%97)-40, int((s>>8)%97)-40, int((s>>16)%97)-40)
			},
			goMake: func(s uint64) string {
				return fmt.Sprintf("S12F{A: %d, B: %d, C: %d}", int(s%97)-40, int((s>>8)%97)-40, int((s>>16)%97)-40)
			},
		},
		{
			goName: "S16IF", cName: "S16IF",
			cExpr: func(v string) string {
				return fmt.Sprintf("((uint64_t)(uint32_t)%s.a ^ ((uint64_t)(int64_t)%s.b << 9))", v, v)
			},
			goExpr: func(v string) string { return fmt.Sprintf("(uint64(uint32(%s.A)) ^ (uint64(int64(%s.B)) << 9))", v, v) },
			cMake:  func(s uint64) string { return fmt.Sprintf("(S16IF){%d, (double)%d}", int32(s), int((s>>12)%997)-500) },
			goMake: func(s uint64) string { return fmt.Sprintf("S16IF{A: %d, B: %d}", int32(s), int((s>>12)%997)-500) },
		},
		{
			goName: "S16FI", cName: "S16FI",
			cExpr: func(v string) string {
				return fmt.Sprintf("((uint64_t)(int64_t)%s.a ^ ((uint64_t)(uint32_t)%s.b << 11))", v, v)
			},
			goExpr: func(v string) string {
				return fmt.Sprintf("(uint64(int64(%s.A)) ^ (uint64(uint32(%s.B)) << 11))", v, v)
			},
			cMake:  func(s uint64) string { return fmt.Sprintf("(S16FI){(double)%d, %d}", int(s%997)-500, int32(s>>16)) },
			goMake: func(s uint64) string { return fmt.Sprintf("S16FI{A: %d, B: %d}", int(s%997)-500, int32(s>>16)) },
		},
		{
			goName: "S32", cName: "S32",
			cExpr: func(v string) string {
				return fmt.Sprintf("((uint64_t)(int64_t)%s.a + (uint64_t)(int64_t)%s.b*5 + %s.c*11 + (uint64_t)(int64_t)%s.d*13)", v, v, v, v)
			},
			goExpr: func(v string) string {
				return fmt.Sprintf("(uint64(int64(%s.A)) + uint64(int64(%s.B))*5 + %s.C*11 + uint64(int64(%s.D))*13)", v, v, v, v)
			},
			cMake: func(s uint64) string {
				return fmt.Sprintf("(S32){(double)%d, (double)%d, %dULL, (double)%d}", int(s%500)-200, int((s>>8)%500)-200, s^0x5555, int((s>>16)%500)-200)
			},
			goMake: func(s uint64) string {
				return fmt.Sprintf("S32{A: %d, B: %d, C: %d, D: %d}", int(s%500)-200, int((s>>8)%500)-200, s^0x5555, int((s>>16)%500)-200)
			},
		},
	}

	rng := rand.New(rand.NewPCG(0xC0C0C0, 0x20261204))
	const numCases = 80

	var cBuf, specBuf, testBuf bytes.Buffer
	cBuf.WriteString(`#include <stdint.h>
typedef struct { int32_t a; int16_t b; } S6;
typedef struct { float a, b, c; } S12F;
typedef struct { int32_t a; double b; } S16IF;
typedef struct { double a; int32_t b; } S16FI;
typedef struct { double a, b; uint64_t c; double d; } S32;
`)

	specBuf.WriteString(`package c0oracle

import "structs"

type S6 struct { _ structs.HostLayout; A int32; B int16 }
type S12F struct { _ structs.HostLayout; A, B, C float32 }
type S16IF struct { _ structs.HostLayout; A int32; B float64 }
type S16FI struct { _ structs.HostLayout; A float64; B int32 }
type S32 struct { _ structs.HostLayout; A, B float64; C uint64; D float64 }

//c0:c noreenter
type fuzzAPI interface {
`)

	testBuf.WriteString(`package c0oracle

import (
	"testing"
	"github.com/ebitengine/purego"
)

func TestFuzz80Signatures(t *testing.T) {
	h, err := purego.Dlopen(soPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil { t.Fatal(err) }
`)

	for i := range numCases {
		nParams := rng.IntN(11) + 1 // 1..11 params
		ret := pool[rng.IntN(len(pool))]
		params := make([]fuzzType, nParams)
		for j := range nParams {
			params[j] = pool[rng.IntN(len(pool))]
		}

		// C function: mixes all params into acc, uses acc to seed deterministic return value.
		var cSig, goSig []string
		goSig = append(goSig, "fn uintptr")
		for j, p := range params {
			cSig = append(cSig, fmt.Sprintf("%s p%d", p.cName, j))
			goSig = append(goSig, fmt.Sprintf("p%d %s", j, p.goName))
		}
		fmt.Fprintf(&cBuf, "\n%s fuzz_%d(%s) {\n\tuint64_t acc = %dULL;\n", ret.cName, i, strings.Join(cSig, ", "), uint64(i+1)*0x9e3779b97f4a7c15)
		for j, p := range params {
			fmt.Fprintf(&cBuf, "\tacc = (acc * 1315423911ULL) ^ (%s);\n", p.cExpr(fmt.Sprintf("p%d", j)))
		}
		// Encode acc into the return value in a deterministic way.
		switch ret.goName {
		case "int8":
			cBuf.WriteString("\treturn (int8_t)(acc & 0xFF);\n}\n")
		case "uint16":
			cBuf.WriteString("\treturn (uint16_t)(acc & 0xFFFF);\n}\n")
		case "int32":
			cBuf.WriteString("\treturn (int32_t)(acc & 0xFFFFFFFF);\n}\n")
		case "uint64":
			cBuf.WriteString("\treturn acc;\n}\n")
		case "float32":
			cBuf.WriteString("\treturn (float)((int32_t)(acc % 2001) - 1000);\n}\n")
		case "float64":
			cBuf.WriteString("\treturn (double)((int64_t)(acc % 20001) - 10000);\n}\n")
		case "S6":
			cBuf.WriteString("\treturn (S6){(int32_t)(acc), (int16_t)(acc >> 32)};\n}\n")
		case "S12F":
			cBuf.WriteString("\treturn (S12F){(float)(acc % 97), (float)((acc >> 8) % 97), (float)((acc >> 16) % 97)};\n}\n")
		case "S16IF":
			cBuf.WriteString("\treturn (S16IF){(int32_t)(acc), (double)((int64_t)((acc >> 16) % 997) - 500)};\n}\n")
		case "S16FI":
			cBuf.WriteString("\treturn (S16FI){(double)((int64_t)(acc % 997) - 500), (int32_t)(acc >> 32)};\n}\n")
		case "S32":
			cBuf.WriteString("\treturn (S32){(double)(acc % 500), (double)((acc >> 8) % 500), acc, (double)((acc >> 16) % 500)};\n}\n")
		}

		fmt.Fprintf(&specBuf, "\tcallFuzz%d(%s) %s\n", i, strings.Join(goSig, ", "), ret.goName)

		// Go test case computing exact expected value.
		fmt.Fprintf(&testBuf, "\t{\n\t\tfn, err := purego.Dlsym(h, \"fuzz_%d\")\n\t\tif err != nil { t.Fatal(err) }\n", i)
		var callArgs []string
		callArgs = append(callArgs, "fn")
		fmt.Fprintf(&testBuf, "\t\tacc := uint64(%d)\n", uint64(i+1)*0x9e3779b97f4a7c15)
		for j, p := range params {
			seed := rng.Uint64()
			fmt.Fprintf(&testBuf, "\t\tp%d := %s\n", j, p.goMake(seed))
			fmt.Fprintf(&testBuf, "\t\tacc = (acc * 1315423911) ^ (%s)\n", p.goExpr(fmt.Sprintf("p%d", j)))
			callArgs = append(callArgs, fmt.Sprintf("p%d", j))
		}
		fmt.Fprintf(&testBuf, "\t\tgot := callFuzz%d(%s)\n", i, strings.Join(callArgs, ", "))
		switch ret.goName {
		case "int8":
			testBuf.WriteString("\t\twant := int8(acc & 0xFF)\n")
		case "uint16":
			testBuf.WriteString("\t\twant := uint16(acc & 0xFFFF)\n")
		case "int32":
			testBuf.WriteString("\t\twant := int32(acc & 0xFFFFFFFF)\n")
		case "uint64":
			testBuf.WriteString("\t\twant := acc\n")
		case "float32":
			testBuf.WriteString("\t\twant := float32(int32(acc%2001) - 1000)\n")
		case "float64":
			testBuf.WriteString("\t\twant := float64(int64(acc%20001) - 10000)\n")
		case "S6":
			testBuf.WriteString("\t\twant := S6{A: int32(acc), B: int16(acc >> 32)}\n")
		case "S12F":
			testBuf.WriteString("\t\twant := S12F{A: float32(acc % 97), B: float32((acc >> 8) % 97), C: float32((acc >> 16) % 97)}\n")
		case "S16IF":
			testBuf.WriteString("\t\twant := S16IF{A: int32(acc), B: float64(int64((acc>>16)%997) - 500)}\n")
		case "S16FI":
			testBuf.WriteString("\t\twant := S16FI{A: float64(int64(acc%997) - 500), B: int32(acc >> 32)}\n")
		case "S32":
			testBuf.WriteString("\t\twant := S32{A: float64(acc % 500), B: float64((acc >> 8) % 500), C: acc, D: float64((acc >> 16) % 500)}\n")
		}
		fmt.Fprintf(&testBuf, "\t\tif got != want { t.Fatalf(\"fuzz_%d: got %%+v, want %%+v\", got, want) }\n\t}\n", i)
	}
	specBuf.WriteString("}\n")
	testBuf.WriteString("}\n")

	soPath := compileCSharedLib(t, dir, tgt, cBuf.String())
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(oracleGoMod(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), []byte(puregoSum), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fuzz.go"), specBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	soConst := fmt.Sprintf("package c0oracle\nconst soPath = %q\n", soPath)
	if err := os.WriteFile(filepath.Join(dir, "path_test.go"), []byte(soConst), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fuzz_test.go"), testBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := emit.GenerateDir(dir, []abi.Target{tgt}, emit.Options{Prefix: "zz"}); err != nil {
		t.Fatalf("GenerateDir: %v", err)
	}

	cmd := oracleTestCmd(dir, tgt)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("differential fuzzer failed: %v\n%s", err, out)
	}
	t.Logf("\n%s", out)
}
