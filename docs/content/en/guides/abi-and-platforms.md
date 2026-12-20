+++
title = "ABIs and Platforms"
description = "Concrete HostLayout struct, HFA, sret, and cross-build examples across all 16 c0 targets."
+++

# ABIs and Platforms

`c0` lowers typed Go signatures across 16 OS/architecture targets using four calling-convention families: **SysV AMD64**, **AAPCS64** (with Darwin stack-packing variant), **Win64 AMD64** (C and MSVC COM), and **LP64D** (`riscv64` and `loong64`).

## Target matrix

| OS | Architectures | Calling convention | Default `CGO_ENABLED` |
| --- | --- | --- | --- |
| `linux` | `amd64`, `arm64`, `riscv64`, `loong64` | SysV AMD64, AAPCS64, LP64D | `0` (and `1`) |
| `freebsd` | `amd64`, `arm64` | SysV AMD64, AAPCS64 | `0` (with `-gcflags`) / `1` |
| `netbsd` | `amd64`, `arm64` | SysV AMD64, AAPCS64 | `0` (and `1`) |
| `darwin` | `amd64`, `arm64` | SysV AMD64, Darwin AAPCS64 | `0` (and `1`) |
| `windows` | `amd64`, `arm64` | Win64 AMD64 (C and COM), AAPCS64 | `0` (and `1`) |
| `android` | `amd64`, `arm64` | SysV AMD64, AAPCS64 | `1` |
| `ios` | `amd64`, `arm64` | SysV AMD64, Darwin AAPCS64 | `1` |

## Cross-ABI struct examples

Always embed `structs.HostLayout` in structs crossing the FFI boundary. Write one Go declaration and let `c0` emit the right register, stack, or hidden-pointer lowering per target:

```go
package gfx

import "structs"

// 16B Homogeneous Floating-point Aggregate (2 x float64):
// - SysV AMD64:   X0, X1
// - AAPCS64:      F0, F1 (HFA)
// - Win64 AMD64:  passed by hidden pointer, returned via sret (RCX for C, RDX for COM)
// - LP64D:        FA0, FA1 (riscv64) / F0, F1 (loong64)
type Size2D struct {
	_             structs.HostLayout
	Width, Height float64
}

// 32B HFA (4 x float64):
// - SysV AMD64:   stack argument, hidden sret in RDI
// - AAPCS64:      F0..F3 (still a 4-element HFA!)
// - Win64 AMD64:  hidden pointer + sret
// - LP64D:        passed by reference, hidden sret
type ClearColor struct {
	_          structs.HostLayout
	R, G, B, A float64
}

// 48B non-HFA struct (6 x float64):
// - SysV AMD64:   stack argument
// - AAPCS64:      pointer to caller scratch copy on g0 stack
// - Win64 AMD64:  hidden pointer
// - LP64D:        pointer to caller copy
type Viewport struct {
	_                structs.HostLayout
	OriginX, OriginY float64
	Width, Height    float64
	ZNear, ZFar      float64
}

//c0:fn symSetViewport noreenter
var cSetViewport func(ctx uintptr, vp Viewport)

//c0:fn symGetBounds noreenter
var cGetBounds func(ctx uintptr) ClearColor
```

### Windows COM `sret` in `RDX`

On `windows/amd64`, MSVC COM methods returning a non-register struct (such as an 8B+ `D2D1_SIZE_F` or `DWRITE_TEXT_METRICS`) keep `this` in `RCX` and put the hidden `sret` pointer in **`RDX`** (unlike free C functions, which put `sret` in `RCX`). Marking the interface `//c0:com` handles this automatically:

```go
//go:build windows

type D2D1SizeF struct {
	_             structs.HostLayout
	Width, Height float32
}

//c0:com noreenter
type d2d1Bitmap interface {
	//c0:slot 4
	getSize(self uintptr) D2D1SizeF // RCX=self, RDX=&ret on windows/amd64
}
```

## Platform build commands

```sh
# Linux (amd64, arm64, riscv64, loong64)
CGO_ENABLED=0 GOOS=linux GOARCH=riscv64 go build .
CGO_ENABLED=0 GOOS=linux GOARCH=loong64 go build .

# NetBSD
CGO_ENABLED=0 GOOS=netbsd GOARCH=amd64 go build .

# FreeBSD (requires -std on purego's FreeBSD fakecgo under CGO_ENABLED=0)
CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 \
  go build -gcflags="github.com/ebitengine/purego/internal/fakecgo=-std" .

# Android / iOS (c0/rt uses runtime/cgo automatically; purego not required)
CGO_ENABLED=1 GOOS=android GOARCH=arm64 go build .
```

## Calling convention summary

| Convention | GP arg regs | FP arg regs | Struct and return rules |
| --- | --- | --- | --- |
| **SysV AMD64** | `DI, SI, DX, CX, R8, R9` (6) | `X0..X7` (8) | `<= 16 B` split per 8-byte eightbyte (`INTEGER`/`SSE`); `> 16 B` on stack, returned via `sret` in `DI`. |
| **AAPCS64** | `R0..R7` (8) | `F0..F7` (8) | 1-4 float HFA in `F0..F3`; other `<= 16 B` in GP regs; `> 16 B` by pointer + `sret` in `R8`. |
| **Darwin AAPCS64** | `R0..R7` (8) | `F0..F7` (8) | Same registers as AAPCS64; sub-8-byte stack args pack tightly to natural alignment. |
| **Win64 AMD64** | `CX, DX, R8, R9` (4 shared) | `X0..X3` (4 shared) | 32B shadow space; 1/2/4/8 B structs in GP reg; others by pointer + `sret` in `CX` (or `DX` for COM). |
| **LP64D** | 8 GP regs | 8 FP regs | `<= 16 B` with 1-2 floats split across FP/GP regs; other `<= 16 B` in 2 GP regs; `> 16 B` by reference + `sret`. |
