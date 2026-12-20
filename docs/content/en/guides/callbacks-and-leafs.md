+++
title = "Callbacks"
description = "Pass typed Go callbacks (including floats and structs) to C/COM APIs, and emit zero-runtime leaf getters."
+++

# Callbacks and Leaf Thunks

`c0` emits C-callable function pointers in two tiers: full Go callbacks (`//c0:callback`) and zero-runtime leaf assembly routines (`//c0:leaf_getter` and `//c0:leaf_noop`).

## Full C-to-Go callbacks (`//c0:callback`)

Define a `func` type with `target=<goFunc>` and pass the generated `<TypeName>Addr()` pointer into C:

```go
package hooks

import "structs"

type Point struct {
	_    structs.HostLayout
	X, Y float64
}

var symRegisterHitTest uintptr

// C signature: void register_hit_test(double (*fn)(void *ctx, Point p, int32_t flags));
//c0:fn symRegisterHitTest noreenter
var cRegisterHitTest func(fn uintptr)

//c0:callback conv=c target=hitTestImpl
type hitTestCB func(ctx uintptr, p Point, flags int32) float64

func hitTestImpl(ctx uintptr, p Point, flags int32) float64 {
	if flags == 0 {
		return 0
	}
	return p.X*p.X + p.Y*p.Y
}

func Install() {
	cRegisterHitTest(hitTestCBAddr())
}
```

Unlike `purego.NewCallback`:
- Zero reflection and no 2000-slot process table limit.
- Handles float arguments/returns, HFAs, and by-value structs across all 16 targets.
- Works identically under `CGO_ENABLED=0` (`crosscall2` via `purego/internal/fakecgo` on Unix) and `CGO_ENABLED=1` (`runtime/cgo`).

### Windows COM method callbacks (`conv=com`)

When implementing a Windows COM vtable entry in Go (for example UI Automation or DropTarget methods receiving floating-point coordinates or returning a struct), set `conv=com`:

```go
//go:build windows

//c0:callback conv=com target=uiaElementFromPoint
type uiaFromPointCB func(this uintptr, x, y float64, out uintptr) uintptr

func uiaElementFromPoint(this uintptr, x, y float64, out uintptr) uintptr {
	// Populate *out and return S_OK (0).
	return 0
}
```

## Zero-runtime leaf thunks (`//c0:leaf_getter` and `//c0:leaf_noop`)

For callbacks that only read one struct field or return immediately (such as macOS CoreText `CTRunDelegate` ascent/descent/width callbacks), entering the Go scheduler on every glyph run is wasted work.

`//c0:leaf_getter` emits a 2-instruction `NOSPLIT|NOFRAME` assembly thunk that loads `refCon->Field` straight into the return register (`X0`/`F0`/`RAX`) without touching the Go runtime:

```go
package coretext

import "structs"

type RunMetrics struct {
	_       structs.HostLayout
	Ascent  float64
	Descent float64
	Width   float64
}

// Reads refCon->Ascent directly into X0 (amd64) or F0 (arm64).
//c0:leaf_getter field=Ascent
type runDelegateAscentCB func(refCon *RunMetrics) float64

// Also supports zero-based field index:
//c0:leaf_getter index=2
type runDelegateDescentCB func(refCon *RunMetrics) float64

// Minimal no-op return stub (no Go runtime entry):
//c0:leaf_noop
type runDelegateDeallocCB func(refCon uintptr)

func newCTRunDelegateCallbacks() (dealloc, ascent, descent uintptr) {
	return runDelegateDeallocCBAddr(), runDelegateAscentCBAddr(), runDelegateDescentCBAddr()
}
```
