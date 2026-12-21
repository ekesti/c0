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

```lineform
title "c0 Compile-Time ABI Stack"
projection iso

stack dz=2.2 {
  plate native "Native Entrypoints" {
    abi: store "C / ObjC / COM" fill=solid detail="16 OS and architecture targets"
  }
  plate runtime "Runtime Bridge" {
    rt: box "c0/rt + cgocall" fill=hatch detail="purego fakecgo or runtime/cgo transitions"
  }
  plate stubs "Generated Assembly" {
    asm: box "Plan 9 .s Stubs" accent detail="Per-target register, HFA, and sret lowering"
  }
  plate go "Go Package" {
    decl: box "//c0: Directives & Wrappers" fill=grid detail="Typed frames, KeepAlive, zero reflect"
  }
}

go.decl -> stubs.asm "go generate" style=signal
stubs.asm -> runtime.rt "ABI frame" style=signal
runtime.rt -> native.abi "direct call" style=signal
```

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

```lineform
title "Four ABI Families Covering 16 Targets"

row gap=2 align=center {
  spec: box "One Go Spec" accent detail="Shared structs.HostLayout declaration lowered at go generate"
  group abis "ABI Families" badge="4 ABIS" {
    col gap=1 align=stretch {
      sysv: box "SysV AMD64" color=blue detail="6 GP, 8 XMM, sret in RDI"
      aapcs: box "AAPCS64" color=cyan detail="8 GP, 8 FP, HFA, sret in X8, Darwin stack packing"
      win64: box "Win64 AMD64" color=yellow detail="4 slots, shadow space, RDX COM sret"
      lp64d: box "LP64D" color=green detail="8 GP, 8 FP, 16-byte register pairs"
    }
  }
  group targets "OS / Arch Targets" badge="16 TARGETS" {
    col gap=1 align=stretch {
      t1: box "linux, darwin, freebsd, netbsd (amd64)" detail="Includes android/amd64 and ios/amd64"
      t2: box "linux, darwin, windows, bsd (arm64)" detail="Includes android/arm64 and ios/arm64"
      t3: box "windows/amd64" detail="C functions and COM vtable dispatch"
      t4: box "linux/riscv64, linux/loong64" fill=hatch detail="Native 64-bit Unix ABI"
    }
  }
}

spec -> abis.sysv style=signal
spec -> abis.aapcs style=signal
spec -> abis.win64 style=signal
spec -> abis.lp64d style=signal
abis.sysv -> targets.t1
abis.aapcs -> targets.t2
abis.win64 -> targets.t3
abis.lp64d -> targets.t4
```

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
