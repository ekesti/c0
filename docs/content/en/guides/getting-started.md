+++
title = "Getting Started"
description = "End-to-end c0 walkthrough: resolve native symbols with purego, annotate Go declarations, run go generate, and build with CGO_ENABLED=0."
+++

# Getting Started

## 1. Install the generator and runtime

```sh
go install ekesti.dev/c0/cmd/c0@latest
go get ekesti.dev/c0
```

## 2. Declare symbols and `//c0:` bindings

Create `libm_unix.go` with your symbol pointers and `//c0:` declarations:

```go
//go:build linux || darwin || freebsd || netbsd

package mathffi

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
)

//go:generate c0 -targets linux/amd64,linux/arm64,darwin/amd64,darwin/arm64

var (
	initOnce sync.Once
	initErr  error

	symHypot uintptr
	symFma   uintptr
)

//c0:c noreenter
var (
	//c0:fn symHypot
	cHypot func(x, y float64) float64

	//c0:fn symFma
	cFma func(x, y, z float64) float64
)

func Init(libPath string) error {
	initOnce.Do(func() {
		h, err := purego.Dlopen(libPath, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			initErr = fmt.Errorf("dlopen %s: %w", libPath, err)
			return
		}
		if symHypot, err = purego.Dlsym(h, "hypot"); err != nil {
			initErr = err
			return
		}
		symFma, initErr = purego.Dlsym(h, "fma")
	})
	return initErr
}

func Hypot(x, y float64) float64    { return cHypot(x, y) }
func FMA(x, y, z float64) float64   { return cFma(x, y, z) }
```

## 3. Generate stubs and run

```sh
go generate ./...
CGO_ENABLED=0 go test ./...
```

`go generate` creates build-tagged `c0_gen_<os>_<arch>.go` and `c0_gen_<os>_<arch>.s` files that wire `cHypot` and `cFma` in `init()` to the generated Plan 9 assembly stubs.

## 4. Objective-C and Windows COM quick patterns

### Apple Objective-C (`darwin` / `ios`)

```go
//go:build darwin

package metal

import "structs"

type MTLViewport struct {
	_                structs.HostLayout
	OriginX, OriginY float64
	Width, Height    float64
	ZNear, ZFar      float64
}

var (
	msgSendAddr      uintptr // dlsym(RTLD_DEFAULT, "objc_msgSend")
	msgSendStretAddr uintptr // dlsym(RTLD_DEFAULT, "objc_msgSend_stret") on amd64
)

//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
var (
	//c0:sel setViewport:
	setViewport func(enc uintptr, vp MTLViewport)
)
```

### Windows COM (`windows/amd64` and `windows/arm64`)

```go
//go:build windows

package dx

//c0:com noreenter
type d3d11Context interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
	//c0:slot 44
	rsSetViewports(self uintptr, num uint32, viewports *d3d11Viewport)
}

// Generated helper exposes a zero-size struct (d3d11ContextImpl{}) or methods:
//   d3d11ContextImpl{}.drawIndexed(ctxPtr, 36, 0, 0)
```

## CLI flags

| Flag | Default | Description |
| --- | --- | --- |
| `-prefix <name>` | `c0_gen` | Filename prefix for generated `.go` and `.s` files |
| `-targets <list>` | auto-discover from build tags | Comma-separated `os/arch` list (for example `linux/amd64,linux/riscv64`) |
| `-v` | `false` | Print generated file paths |
