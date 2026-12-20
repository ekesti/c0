+++
title = "c0 Overview"
nav_title = "Overview"
description = "Compile-time ABI stub and callback generator for Go (CGO_ENABLED=0 on desktop, CGO_ENABLED=1 on mobile)."
+++

# c0 Overview

`c0` (`ekesti.dev/c0`) reads `//c0:` directives on Go `var` and `type` declarations and emits per-target Go wrappers and Plan 9 assembly (`.s`) for C, Apple Objective-C, Windows COM, and C-to-Go callbacks :badge[CGO_ENABLED=0]{variant="accent"} :badge[16 targets]{variant="info"} :badge[Zero reflect]{variant="success"}.

`c0` pairs with [`purego`](https://github.com/ebitengine/purego) (for `Dlopen`/`Dlsym` and Unix `fakecgo`) or `syscall` on Windows: you load libraries normally, while `c0` handles by-value structs, HFAs, mixed floats, `objc_msgSend_stret`, Windows COM `sret` in `RDX`, and float/struct callbacks at `go generate` time with zero reflection.

## 30-second example

::code-group

```go [ffi.go]
package demo

import "structs"

//go:generate c0 -targets linux/amd64,linux/arm64,darwin/arm64

type Vec4 struct {
	_          structs.HostLayout
	X, Y, Z, W float64 // 32B HFA: F0..F3 on arm64, stack/sret on amd64
}

var (
	symHypot     uintptr
	symScaleVec4 uintptr
	symApplyCB   uintptr
)

//c0:fn symHypot noreenter
var cHypot func(x, y float64) float64

//c0:fn symScaleVec4 noreenter
var cScaleVec4 func(v Vec4, k float64) Vec4

//c0:callback conv=c target=myTransform
type transformCB func(a int32, b float64) float64

func myTransform(a int32, b float64) float64 {
	return float64(a)*2.5 + b
}
```

```go [use.go]
// Resolve symbols once with purego (or syscall on Windows):
libm, _ := purego.Dlopen("libm.so.6", purego.RTLD_NOW)
symHypot, _ = purego.Dlsym(libm, "hypot")

// Call generated stubs directly (0 allocs/op, no reflect):
d := cHypot(3, 4) // 5.0
v := cScaleVec4(Vec4{X: 1, Y: 2, Z: 3, W: 4}, 0.5)

// Pass generated C function pointer to native code:
cbPtr := transformCBAddr()
_ = d; _ = v; _ = cbPtr
```

```sh [generate and build]
go install ekesti.dev/c0/cmd/c0@latest
go generate ./...
CGO_ENABLED=0 go build .
```

::

## Supported platforms (16 targets)

- `linux`: `amd64`, `arm64`, `riscv64`, `loong64`
- `freebsd`: `amd64`, `arm64` (pass `-gcflags="github.com/ebitengine/purego/internal/fakecgo=-std"` under `CGO_ENABLED=0`)
- `netbsd`: `amd64`, `arm64`
- `darwin`: `amd64`, `arm64`
- `windows`: `amd64`, `arm64`
- `android`: `amd64`, `arm64` (`CGO_ENABLED=1`)
- `ios`: `amd64`, `arm64` (`CGO_ENABLED=1`)

## Guides

:::cards{cols=2}
::card{title="Getting Started" href="/guides/getting-started" badge="Start" description="End-to-end setup with purego.Dlopen, //go:generate c0, and CLI flags."}
::
::card{title="Directives Reference" href="/guides/directives" badge="Syntax" description="Complete examples for //c0:fn, //c0:c, //c0:objc, //c0:com, //c0:callback, and leaf thunks."}
::
::card{title="ABIs and Platforms" href="/guides/abi-and-platforms" badge="16 Targets" description="Concrete struct/HFA/sret examples across SysV AMD64, AAPCS64, Win64 COM, and LP64D."}
::
::card{title="Callbacks" href="/guides/callbacks-and-leafs" badge="C -> Go" description="Passing C-callable Go callbacks and zero-runtime leaf getters into C/ObjC/COM APIs."}
::
::card{title="Reentrancy" href="/guides/reentrancy-and-runtime" badge="Safety" description="Code patterns for reenter vs noreenter, //c0:opt overrides, and pointer liveness."}
::
:::
