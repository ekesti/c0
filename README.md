### c0

[![CI](https://github.com/ekesti/c0/actions/workflows/ci.yml/badge.svg)](https://github.com/ekesti/c0/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/ekesti/c0.svg)](https://pkg.go.dev/github.com/ekesti/c0)

A compile-time ABI stub and callback thunk generator for `CGO_ENABLED=0` Go.

- **Zero reflection, zero allocation.** Reads `//c0:` directives on Go `var` and `type` declarations and emits architecture-specific Go wrappers and Plan 9 assembly (`.s`) directly into the target package—20–31 ns/op and 0 B/op on hot paths.
- **Multi-ABI.** Lowers C, macOS Objective-C (`objc_msgSend` / `objc_msgSend_stret`), and Windows COM vtables across `linux`, `darwin`, and `windows` (`amd64` and `arm64`), including floats, HFAs, >16 B structs, `sret`, and `errno`.
- **Self-contained.** Standard-library-only generator with zero runtime dependency on `c0`. Generated files compile cleanly with `CGO_ENABLED=0` and respect strict package import DAGs.

> [!NOTE]
> `c0` does not replace `dlopen`/`dlsym` or `fakecgo`. On Unix under `CGO_ENABLED=0`, generated call and callback files blank-import `github.com/ebitengine/purego` so `purego/internal/fakecgo` initializes `runtime.cgocall` and `crosscall2`. Windows output and `leaf_getter`/`leaf_noop` output have no external dependencies.

#### Why c0?

Calling native libraries from Go usually forces a trade-off between **build portability**, **ABI completeness**, and **call overhead**:

- **cgo** handles every C ABI detail, but requires a C toolchain per target, slows builds, and breaks effortless `GOOS`/`GOARCH` cross-compilation.
- **Runtime FFI** (`purego.RegisterFunc` / `SyscallN`) drops the C compiler, but `RegisterFunc` runs `reflect.MakeFunc` and allocates on every call (~200–420 ns, 4–9 allocs), `SyscallN` cannot mix ints/floats/structs, and float/struct callbacks still force hand-written `.s` assembly.

`c0` moves ABI classification to `go generate`: you write typed Go signatures once, and `c0` emits minimal per-signature Plan 9 stubs for all six desktop targets—10x–16x faster than `purego.RegisterFunc` and 3.5x faster than `purego.SyscallN`, with zero per-call allocations.

#### Quick Start

```sh
go install github.com/ekesti/c0/cmd/c0@latest
```

Add `//go:generate c0` to a package (flags: `-targets os/arch,...` to override build-tag auto-discovery, `-prefix zz` for output naming, `-v` to print written files).

**C (`var` or `interface`):**

```go
var (
	symAdd      uintptr // resolved via purego.Dlsym or syscall.LazyProc.Addr
	symErrnoLoc uintptr // Linux: __errno_location, macOS: __error
)

//c0:fn symAdd noreenter
var cAdd func(a, b int64) int64

//c0:fn symOpen noreenter errno=symErrnoLoc
var cOpen func(path *byte, flags int32) (int32, uintptr)
```

**macOS Objective-C (`darwin/amd64` auto-selects `msgSendStret` for >16 B `sret` returns):**

```go
//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
var (
	msgRect    func(obj objc.ID, sel objc.SEL) NSRect
	msgSetRect func(obj objc.ID, sel objc.SEL, r NSRect)

	//c0:sel setViewport:
	setViewport func(enc objc.ID, vp mtlViewport)

	//c0:opt reenter
	msgNextEvent func(app objc.ID, sel objc.SEL, mask uint64) objc.ID
)
```

**Windows COM (vtable dispatch in assembly + MSVC COM `sret` in `RDX`):**

```go
//c0:com noreenter
type d3d11Context interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
	//c0:slot 44
	rsSetViewports(self uintptr, num uint32, vp *d3d11Viewport)
}
```

**Callbacks, leaf thunks, and layout tests:**

```go
// General C->Go callback (generates uiaFromPointCBAddr() uintptr).
//c0:callback conv=com target=uiaFromPointImpl
type uiaFromPointCB func(this uintptr, x, y float64, out *float64) uintptr

// 2-instruction NOSPLIT|NOFRAME leaf callbacks (never enter Go runtime).
//c0:leaf_getter index=2
type runDelegateWidth func(metrics *[3]float64) float64
//c0:leaf_noop
type runDelegateDealloc func(metrics *[3]float64)

// Generates TestC0GeneratedLayouts asserting Sizeof, Alignof, and Offsetof.
//c0:layout
type NSRect struct {
	_          structs.HostLayout
	X, Y, W, H float64
}
```

#### Directives

**Top-level (`type` / `var`):**

| Directive | Applies To | Options |
| --- | --- | --- |
| `//c0:c` | `type ... interface`, `var` | `noreenter`, `errno` (Windows) / `errno=<expr>` (Unix), `targets=os/arch,...` |
| `//c0:fn <expr>` | `var` | Shorthand for `//c0:c` bound to `<expr>`. Same options as `//c0:c`. |
| `//c0:objc` | `type ... interface`, `var` | `msgSend=<expr>` (required), `msgSendStret=<expr>`, `msgSendSuper=<expr>`, `msgSendSuperStret=<expr>`, `noreenter`, `errno[=<expr>]`, `targets=...` |
| `//c0:com` | `type ... interface`, `var` | `noreenter`, `errno`, `targets=...` |
| `//c0:callback` | `type ... func(...)` | `target=<goFunc>` (required), `conv=c\|com`, `targets=...` |
| `//c0:leaf_getter` | `type ... func(*T) R` | `field=<Name>` or `index=<N>` (one required), `targets=...` |
| `//c0:leaf_noop` | `type ... func(...)` | `targets=...` |
| `//c0:layout` | `type ... struct` | `targets=...` |

**Per-item (inside `interface` or `var (...)`):** `//c0:fn <expr>`, `//c0:sel <name>` (supports `selVar=<var>` and `super`), `//c0:slot <N>`, and `//c0:opt` (`noreenter` / `reenter` / `errno[=<expr>]` / `super`).

**Reentrancy rule:** Default is `reenter`, which uses a typed `sync.Pool` heap frame so synchronous C-to-Go callbacks that grow and move the Go stack cannot invalidate the frame pointer. Mark a call `noreenter` only when the foreign callee cannot synchronously call back into Go on the same goroutine.

#### Supported Targets & Testing

| Target | Calling Convention | Verified By |
| --- | --- | --- |
| `linux/amd64` | SysV AMD64 | Live `gcc -O2` `.so` oracle (`MOVAPD` alignment, callbacks, stack growth, 80-sig fuzzer, benchmarks) |
| `windows/amd64` | Win64 + MSVC COM | Live Wine execution (`msvcrt.dll`, `kernel32.dll` TEB `errno`, COM vtable + `sret` in `RDX`, callbacks) |
| `darwin/amd64`, `darwin/arm64`, `linux/arm64`, `windows/arm64` | SysV / AAPCS64 (Linux, Darwin, Win64) | Unit lowering tests, register-safety invariant checks, `CGO_ENABLED=0` cross-compile + `go vet` |

```sh
go test -count=1 ./...
```

#### Performance

Measured on `linux/amd64` (AMD Ryzen 7 PRO 8840HS, Go 1.27.3, `CGO_ENABLED=0`, `gcc 16.2.0 -O2` shared library; reproduce with `go test -run TestOracleCallsCallbacksAndBenchmarks -v .`):

| Call | Library | Latency | Memory | vs. c0 |
| --- | --- | ---: | ---: | --- |
| `(int64, int64) -> int64` | **c0 (`noreenter`)** | **20–22 ns/op** | **0 B, 0 allocs** | baseline |
| `(int64, int64) -> int64` | **c0 (`reenter`)** | **26–31 ns/op** | **0 B, 0 allocs** | 1.3x |
| `(int64, int64) -> int64` | `purego.SyscallN` | 69–76 ns/op | 16 B, 1 alloc | 3.5x slower |
| `(int64, int64) -> int64` | `purego.RegisterFunc` | 206–217 ns/op | 72 B, 4 allocs | 10x slower |
| `(i64, f64, i64, f64) -> f64` | **c0 (`noreenter`)** | **20–22 ns/op** | **0 B, 0 allocs** | baseline |
| `(i64, f64, i64, f64) -> f64` | `purego.RegisterFunc` | 250–282 ns/op | 136 B, 6 allocs | 12.5x slower |
| `(Rect32B, f64, f64) -> Rect32B` | **c0 (`noreenter`)** | **25–31 ns/op** | **0 B, 0 allocs** | baseline |
| `(Rect32B, f64, f64) -> Rect32B` | `purego.RegisterFunc` | 408–420 ns/op | 264 B, 9 allocs | 16x slower |

### License

[MIT](LICENSE). Made by [Ray](https://github.com/so1ve) & [Ekesti Labs](https://github.com/ekesti) with ♥️
