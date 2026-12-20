+++
title = "Reentrancy"
description = "When to use reenter vs noreenter, per-item //c0:opt overrides, Go pointer liveness, and c0/rt initialization."
+++

# Reentrancy and Runtime

## Why reentrancy matters

During `runtime.cgocall`, a C function may synchronously invoke a Go callback on the same goroutine (for example `wl_display_dispatch` calling your Wayland event dispatcher, or `DispatchMessageW` calling a `WndProc`). If that Go callback grows the goroutine stack, Go moves the stack to a new address.

If the outer wrapper had passed a Go-stack `&frame` pointer into C, writing return values back into that frame after the C call returns would write to freed stack memory.

## `reenter` (default) vs `noreenter`

`c0` defaults to `reenter` (a heap-resident frame borrowed from a typed `sync.Pool`, immune to stack moves) and offers `noreenter` (a stack frame with `//go:noescape`, zero pool overhead) for leaf C calls.

Put `noreenter` on a block of hot leaf functions and override individual reentrant entrypoints back to `reenter` with `//c0:opt reenter`:

```go
//c0:c noreenter
var (
	// Leaf Wayland calls: never call back into Go -> stack frame, 0 allocs, 0 pool cost.
	//c0:fn symDisplayGetFD
	wlDisplayGetFD func(display uintptr) int32

	//c0:fn symDisplayFlush
	wlDisplayFlush func(display uintptr) int32

	//c0:fn symProxyMarshalArrayFlags
	wlProxyMarshalArrayFlags func(proxy uintptr, opcode uint32, iface uintptr, ver, flags uint32, args uintptr) uintptr

	// Reentrant calls: synchronously invoke wl_dispatcher_func_t in Go -> MUST use pooled heap frame!
	//c0:fn symDisplayDispatchPending
	//c0:opt reenter
	wlDisplayDispatchPending func(display uintptr) int32

	//c0:fn symDisplayRoundtrip
	//c0:opt reenter
	wlDisplayRoundtrip func(display uintptr) int32
)
```

::callout
+++
type = "warning"
title = "Rule of thumb"
+++
Use `noreenter` only when you know the C callee cannot call back into Go on the same goroutine (pure math, `vkCmd*`, Metal encoders, `wl_display_flush`, `wl_proxy_marshal_array_flags`). Keep event dispatchers (`wl_display_dispatch*`, `DispatchMessageW`, `nextEventMatchingMask`, `CTLineDraw` with delegates) on `reenter`.
::

## Pointer liveness across FFI

Whenever a C function accepts a typed Go pointer (`*byte`, `*MyStruct`), pass the typed pointer in the `//c0:` signature instead of converting to `uintptr` early. `c0` keeps typed pointer fields in the call frame (or emits `runtime.KeepAlive`) so the garbage collector cannot free the buffer mid-call:

```go
// Good: c0 tracks the Go pointer liveness until cgocall returns.
//c0:fn symWrite noreenter
var cWrite func(fd int32, buf *byte, n uintptr) int64

func WriteSlice(fd int32, p []byte) int64 {
	if len(p) == 0 {
		return 0
	}
	return cWrite(fd, &p[0], uintptr(len(p)))
}
```

If a C API forces you to pass a Go-owned address inside a raw `uintptr` field (such as an opaque `userData` pointer), call `runtime.KeepAlive(obj)` after the `c0` call returns.

## How `c0/rt` initializes `runtime.cgocall`

`c0`'s generated code calls into `ekesti.dev/c0/rt`, which picks the right runtime hook via build tags:

- **Windows (`CGO_ENABLED=0` and `1`)**: Go's stdlib `runtime.cgocall` works out of the box with zero extra dependencies.
- **Unix with `CGO_ENABLED=0`** (`linux`, `darwin`, `freebsd`, `netbsd`): imports `github.com/ebitengine/purego` so `fakecgo` sets `runtime.iscgo = true` and exports `crosscall2`.
- **Unix with `CGO_ENABLED=1`** (including `android` and `ios`): imports `runtime/cgo` automatically without requiring `purego`.
