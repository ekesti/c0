### c0

[![Docs](https://img.shields.io/badge/docs-c0.ekesti.dev-58a6ff)](https://c0.ekesti.dev)
[![CI](https://github.com/ekesti/c0/actions/workflows/ci.yml/badge.svg)](https://github.com/ekesti/c0/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/ekesti.dev/c0.svg)](https://pkg.go.dev/ekesti.dev/c0)

Compile-time ABI stub and callback generator for Go (`CGO_ENABLED=0` on desktop, plus `CGO_ENABLED=1` builds on Android and iOS).

[Documentation](https://c0.ekesti.dev) · [Go Reference](https://pkg.go.dev/ekesti.dev/c0)

`c0` reads `//c0:` directives on Go declarations and generates target-specific Go wrappers and Plan 9 assembly (`.s`) for C, Apple Objective-C (`objc_msgSend` / `objc_msgSend_stret`), and Windows COM across 16 OS/arch targets with zero reflection and zero per-call allocations. It complements [`purego`](https://github.com/ebitengine/purego) for dynamic loading while handling full by-value structs, HFAs, float/struct callbacks, and COM/ObjC calling conventions.

#### Quick Start

```sh
go install ekesti.dev/c0/cmd/c0@latest
```

Add `//go:generate c0` and annotate declarations in your package:

```go
//c0:fn symOpen noreenter errno=symErrnoLoc
var cOpen func(path *byte, flags int32) (int32, uintptr)

//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
var (
	//c0:sel setViewport:
	setViewport func(enc objc.ID, vp mtlViewport)
)

//c0:com noreenter
type d3d11Context interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
}

//c0:callback conv=c target=myCBImpl
type myCB func(a int32, b float64) float64
```

### License

[MIT](LICENSE). Made by [Ray](https://github.com/so1ve) & [Ekesti Labs](https://github.com/ekesti) with ♥️
