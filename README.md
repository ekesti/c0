### c0

[![Docs](https://img.shields.io/badge/docs-c0.ekesti.dev-58a6ff)](https://c0.ekesti.dev)
[![CI](https://github.com/ekesti/c0/actions/workflows/ci.yml/badge.svg)](https://github.com/ekesti/c0/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/ekesti.dev/c0.svg)](https://pkg.go.dev/ekesti.dev/c0)

Compile-time ABI stub and callback generator for Go (`CGO_ENABLED=0` on desktop, plus `CGO_ENABLED=1` mobile builds on Android and iOS). Read the full documentation at [c0.ekesti.dev](https://c0.ekesti.dev).

`c0` reads `//c0:` directives on Go `var` and `type` declarations and generates target-specific Go wrappers and Plan 9 assembly (`.s`) for C, Apple Objective-C (`objc_msgSend` / `objc_msgSend_stret` on macOS and iOS), and Windows COM across `linux` (`amd64`, `arm64`, `riscv64`, `loong64`), `freebsd` (`amd64`, `arm64`), `netbsd` (`amd64`, `arm64`), `darwin` (`amd64`, `arm64`), `windows` (`amd64`, `arm64`), `android` (`amd64`, `arm64`), and `ios` (`amd64`, `arm64`).

On FreeBSD with `CGO_ENABLED=0`, pass `-gcflags="github.com/ebitengine/purego/internal/fakecgo=-std"` (required by `purego`'s FreeBSD `fakecgo`).

#### Why c0?

Calling native libraries under `CGO_ENABLED=0` usually pairs with [`purego`](https://github.com/ebitengine/purego), which handles dynamic loading (`Dlopen`/`Dlsym`) and Unix `fakecgo` runtime setup (`runtime.cgocall` / `crosscall2`). On richer native APIs, however, runtime FFI runs into ABI limits: `purego.SyscallN` only passes integer registers, `purego.RegisterFunc` marshals via `reflect` at runtime, and cases like by-value structs, HFAs, `objc_msgSend_stret`, Windows COM `sret` in `RDX`, or float/struct callbacks still require hand-written assembly.

`c0` complements `purego` rather than replacing it: you still load libraries and resolve symbol addresses with `purego` (or `syscall` on Windows, or static/NDK/Xcode linking on iOS and Android), while `c0` lowers typed Go signatures at `go generate` time into minimal per-target stubs, handling full C/ObjC/COM ABIs and callbacks with no reflection or per-call allocations. Under `CGO_ENABLED=1` on Unix (including Android and iOS), `c0/rt` automatically initializes `runtime/cgo` without requiring `purego`.

#### Usage

```sh
go install ekesti.dev/c0/cmd/c0@latest
```

Add `//go:generate c0` to a package (optional flags: `-targets os/arch,...`, `-prefix c0_gen`, `-v`) and annotate declarations:

```go
// C function bound to a resolved symbol
//c0:fn symOpen noreenter errno=symErrnoLoc
var cOpen func(path *byte, flags int32) (int32, uintptr)

// Apple Objective-C (auto-selects msgSendStret on darwin/amd64 and ios/amd64 when needed)
//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
var (
	//c0:sel setViewport:
	setViewport func(enc objc.ID, vp mtlViewport)
)

// Windows COM vtable method
//c0:com noreenter
type d3d11Context interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
}

// C->Go callback (generates myCBAddr() uintptr)
//c0:callback conv=c target=myCBImpl
type myCB func(a int32, b float64) float64
```

#### Directives

| Directive | Applies To | Options |
| --- | --- | --- |
| `//c0:c` | `type ... interface`, `var` | `noreenter`, `errno` (Windows) / `errno=<expr>` (Unix), `targets=...` |
| `//c0:fn <expr>` | `var` | Shorthand for `//c0:c` bound to `<expr>`. |
| `//c0:objc` | `type ... interface`, `var` | `msgSend=<expr>` (required), `msgSendStret=<expr>`, `msgSendSuper=<expr>`, `msgSendSuperStret=<expr>`, `noreenter`, `errno[=<expr>]`, `targets=...` |
| `//c0:com` | `type ... interface`, `var` | `noreenter`, `errno`, `targets=...` |
| `//c0:callback` | `type ... func(...)` | `target=<goFunc>` (required), `conv=c\|com`, `targets=...` |
| `//c0:leaf_getter` | `type ... func(*T) R` | `field=<Name>` or `index=<N>` (one required), `targets=...` |
| `//c0:leaf_noop` | `type ... func(...)` | `targets=...` |

Inside an `interface` or `var (...)` block, individual items also accept `//c0:fn <expr>`, `//c0:sel <name>` (`selVar=<var>`, `super`), `//c0:slot <N>`, and `//c0:opt` (`noreenter` / `reenter` / `errno[=<expr>]` / `super`).

By default calls use `reenter` (pooled heap frame, safe when C synchronously calls back into Go); mark a call `noreenter` only when the callee cannot re-enter Go on the same goroutine.

#### Documentation

Full guides live at [c0.ekesti.dev](https://c0.ekesti.dev):

- [Getting Started](https://c0.ekesti.dev/guides/getting-started): installing `cmd/c0`, loading symbols with `purego`, and generating stubs
- [Directives](https://c0.ekesti.dev/guides/directives): `//c0:c`, `//c0:fn`, `//c0:objc`, `//c0:com`, `//c0:callback`, and per-item modifiers
- [ABIs and Platforms](https://c0.ekesti.dev/guides/abi-and-platforms): 16 targets across SysV AMD64, AAPCS64, Win64 COM, and LP64D
- [Callbacks](https://c0.ekesti.dev/guides/callbacks-and-leafs): C-to-Go callbacks and zero-runtime leaf getters
- [Reentrancy](https://c0.ekesti.dev/guides/reentrancy-and-runtime): `reenter` vs `noreenter`, pointer liveness, and `c0/rt`

### License

[MIT](LICENSE). Made by [Ray](https://github.com/so1ve) & [Ekesti Labs](https://github.com/ekesti) with ♥️
