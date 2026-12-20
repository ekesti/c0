+++
title = "Directives Reference"
description = "Reference for all //c0: directives and per-item modifiers on Go vars, interfaces, and function types."
+++

# Directives Reference

`c0` reads `//c0:` doc comments attached to package-level `var` declarations, `var (...)` blocks, `type ... interface`, and `type ... func(...)` declarations.

## Top-level directives

| Directive | Applies to | Options |
| --- | --- | --- |
| `//c0:c` | `type ... interface`, `var` | `noreenter`, `errno` (Windows) / `errno=<expr>` (Unix), `targets=...` |
| `//c0:fn <expr>` | `var` | Shorthand for `//c0:c` bound directly to symbol address `<expr>` |
| `//c0:objc` | `type ... interface`, `var` | `msgSend=<expr>` (required), `msgSendStret=<expr>`, `msgSendSuper=<expr>`, `msgSendSuperStret=<expr>`, `noreenter`, `errno[=<expr>]`, `targets=...` |
| `//c0:com` | `type ... interface`, `var` | `noreenter`, `errno`, `targets=...` |
| `//c0:callback` | `type ... func(...)` | `target=<goFunc>` (required), `conv=c\|com`, `targets=...` |
| `//c0:leaf_getter` | `type ... func(*T) R` | `field=<Name>` or `index=<N>` (one required), `targets=...` |
| `//c0:leaf_noop` | `type ... func(...)` | `targets=...` |

## Per-item modifiers

Inside an `interface` or `var (...)` block, individual entries accept:

| Directive | Purpose |
| --- | --- |
| `//c0:fn <expr>` | Bind a specific entry in a `//c0:c` block to symbol expression `<expr>` |
| `//c0:sel <name>` | Set the Objective-C selector name (optional `selVar=<var>`, `super`) |
| `//c0:slot <N>` | Set the zero-based Windows COM vtable slot index |
| `//c0:opt <flags...>` | Override block options per entry (`noreenter`, `reenter`, `errno[=<expr>]`, `super`) |

## Examples

### C functions with `errno`

On Unix, pass `errno=<expr>` pointing to the resolved `__errno_location` / `__error` symbol; on Windows, pass bare `errno` to capture `GetLastError`. The Go function's final `uintptr` return value receives the captured error code:

```go
//c0:fn symOpen noreenter errno=symErrnoLoc
var cOpen func(path *byte, flags int32) (int32, uintptr)
```

### Objective-C methods

On `darwin/amd64` and `ios/amd64`, `c0` automatically selects `msgSendStret` (or `msgSendSuperStret`) whenever the lowered return value uses hidden `sret`, while `arm64` uses `msgSend` directly:

```go
//c0:objc msgSend=msgSendAddr msgSendStret=msgSendStretAddr noreenter
type metalObjC interface {
	//c0:sel setDrawableSize:
	setLayerDrawableSize(layer uintptr, sz cgSize)
	//c0:sel setViewport:
	setViewport(enc uintptr, vp mtlViewport)
	//c0:sel setClearColor:
	setClearColor(att uintptr, c mtlClearColor)
}
```

### Windows COM interfaces

`c0` reads the vtable pointer from `*(**uintptr)(self)`, loads slot `N`, and applies the MSVC COM ABI rule (`this` in `RCX`, hidden `sret` in `RDX` when returning non-register structs on `windows/amd64`):

```go
//c0:com noreenter
type id3d11DeviceContext interface {
	//c0:slot 13
	drawIndexed(self uintptr, indexCount, startIndex uint32, baseVertex int32)
	//c0:slot 44
	rsSetViewports(self uintptr, num uint32, viewports *d3d11Viewport)
}
```
