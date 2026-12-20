+++
title = "c0: Compile-Time ABI Stubs for Zero-cgo Go"
nav_title = "Home"
description = "Compile-time ABI stub and callback generator for CGO_ENABLED=0 Go across 16 targets."
layout = "landing"
+++

::::hero
+++
title = "Compile-time ABI\nfor zero-cgo Go"
lead = "Read //c0: directives on Go declarations and generate minimal Plan 9 assembly for C, Apple Objective-C, Windows COM, and C-to-Go callbacks across 16 targets."
install = "go install ekesti.dev/c0/cmd/c0@latest"
actions = [
  { label = "Read the docs", to = "/overview" },
  { label = "Getting started", to = "/guides/getting-started" },
]
+++

::blueprint
+++
label = "c0's layers from Go declarations down to native C, Objective-C, and Windows COM entrypoints, lowered at go generate time into Plan 9 assembly and c0/rt transitions."
grid = [34, 22]
projection = "iso"
origin = [10, 14]
parts = [
  { id = "native", at = [0, 0], size = [8, 8], z = 0, label = "C / ObjC / COM", fill = "solid" },
  { id = "rt", at = [0, 0], size = [8, 8], z = 3, label = "c0/rt + cgocall", fill = "hatch" },
  { id = "asm", at = [0, 0], size = [8, 8], z = 6, label = "Plan 9 .s stubs", accent = true },
  { id = "gen", at = [0, 0], size = [8, 8], z = 9, label = "Go wrappers", fill = "grid" },
  { id = "decl", at = [0, 0], size = [8, 8], z = 12, label = "//c0: directives" },
]
wires = [
  { from = "decl", to = "gen", at = [4, 4], style = "signal" },
  { from = "gen", to = "asm", at = [4, 4], style = "signal" },
  { from = "asm", to = "rt", at = [4, 4], style = "signal" },
  { from = "rt", to = "native", at = [4, 4], style = "signal" },
]
notes = [
  { to = "decl", at = [20, 4], text = "Ordinary Go vars and interfaces" },
  { to = "gen", at = [20, 7], text = "Typed frames, KeepAlive, zero reflect" },
  { to = "asm", at = [20, 10], text = "Per-target register and sret lowering" },
  { to = "rt", at = [20, 13], text = "purego fakecgo or runtime/cgo" },
  { to = "native", at = [20, 16], text = "16 OS/arch targets" },
]
dims = [
  { from = [0.8, 4], to = [0.8, 17], label = "lowered at go generate", offset = 0 },
]
+++
::

::::

::::chapter
+++
title = "Annotate Go declarations,\ngenerate Plan 9 stubs"
lead = "Load symbols with purego or syscall as usual. c0 lowers structs, HFAs, objc_msgSend_stret, COM vtables, and C-to-Go callbacks ahead of time with zero reflection."
columns = 2
+++

```go [ffi.go]
//go:generate c0

// C function with errno capture
//c0:fn symOpen noreenter errno=symErrnoLoc
var cOpen func(path *byte, flags int32) (int32, uintptr)

// Apple Objective-C (auto-picks msgSendStret on amd64)
//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
var (
	//c0:sel setViewport:
	setViewport func(enc uintptr, vp MTLViewport)
)

// Windows COM vtable method (RDX sret handled automatically)
//c0:com noreenter
type d3d11Context interface {
	//c0:slot 13
	drawIndexed(self uintptr, count, start uint32, base int32)
}
```

```go [callbacks.go]
// Full C-to-Go callback (floats and structs, no slot limit)
//c0:callback conv=c target=hitTestImpl
type hitTestCB func(ctx uintptr, p Point, flags int32) float64

func hitTestImpl(ctx uintptr, p Point, flags int32) float64 {
	return p.X*p.X + p.Y*p.Y
}

// 2-instruction leaf getter (never enters Go runtime)
//c0:leaf_getter field=Ascent
type runDelegateAscentCB func(refCon *RunMetrics) float64

// Pass generated C function pointers directly to native APIs:
cRegisterHitTest(hitTestCBAddr())
ascentFn := runDelegateAscentCBAddr()
```

::::

::::chapter
+++
title = "16 targets across\nfour ABI families"
lead = "One shared HostLayout declaration lowers across SysV AMD64, AAPCS64 (including Darwin stack packing), Win64 C/COM, and LP64D, with reenter pooled frames by default and opt-in noreenter stack frames."
+++

::blueprint
+++
label = "One Go declaration lowers across four ABI families covering 16 OS and architecture targets: SysV AMD64, AAPCS64, Win64, and LP64D."
grid = [56, 17]
parts = [
  { id = "spec", at = [0.5, 5.5], size = [10.5, 5.5], label = "One Go spec", note = "shared HostLayout", accent = true },
  { id = "sysv", at = [16, 1.0], size = [15, 3.2], label = "SysV AMD64", note = "6 GP · 8 XMM · sret DI" },
  { id = "aapcs", at = [16, 5.0], size = [15, 3.2], label = "AAPCS64", note = "8 GP · 8 FP · HFA · R8" },
  { id = "win64", at = [16, 9.0], size = [15, 3.2], label = "Win64 AMD64", note = "4 slots · shadow · DX COM" },
  { id = "lp64d", at = [16, 13.0], size = [15, 3.2], label = "LP64D", note = "8 GP · 8 FP · 16B pairs" },
  { id = "t1", at = [35, 1.0], size = [20.5, 3.2], label = "linux · darwin · freebsd · netbsd", note = "amd64 + android/ios amd64" },
  { id = "t2", at = [35, 5.0], size = [20.5, 3.2], label = "linux · darwin · win · bsd", note = "arm64 + android/ios arm64" },
  { id = "t3", at = [35, 9.0], size = [20.5, 3.2], label = "windows/amd64", note = "C + COM vtable dispatch" },
  { id = "t4", at = [35, 13.0], size = [20.5, 3.2], label = "linux/riscv64 · linux/loong64", note = "native 64-bit Unix ABI", fill = "hatch" },
]
wires = [
  { from = "spec.e", to = "sysv.w", style = "signal" },
  { from = "spec.e", to = "aapcs.w", style = "signal" },
  { from = "spec.e", to = "win64.w", style = "signal" },
  { from = "spec.e", to = "lp64d.w", style = "signal" },
  { from = "sysv.e", to = "t1.w" },
  { from = "aapcs.e", to = "t2.w" },
  { from = "win64.e", to = "t3.w" },
  { from = "lp64d.e", to = "t4.w" },
]
+++
::

::::

::::chapter
+++
title = "Start reading"
+++

::directory
+++
items = [
  { icon = "rocket", title = "Getting Started", text = "Install cmd/c0, resolve symbols with purego, and generate your first stubs.", to = "/guides/getting-started" },
  { icon = "code", title = "Directives", text = "All //c0: directives, per-item modifiers, and CLI flags.", to = "/guides/directives" },
  { icon = "cpu", title = "ABIs and Platforms", text = "All 16 targets, HFA and sret lowering rules, and FreeBSD build flags.", to = "/guides/abi-and-platforms" },
  { icon = "zap", title = "Callbacks", text = "Typed C-to-Go callbacks without slot limits plus zero-runtime leaf getters.", to = "/guides/callbacks-and-leafs" },
  { icon = "shield", title = "Reentrancy", text = "reenter vs noreenter frame ownership, pointer liveness, and c0/rt setup.", to = "/guides/reentrancy-and-runtime" },
]
+++
::

::::
