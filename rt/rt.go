// Package rt provides shared compile-time-typed FFI call helpers and fixed-arity
// scalar trampolines used by c0-generated code.
package rt

import (
	"structs"
	"sync"
	"unsafe"
)

//go:linkname cgocall runtime.cgocall
//go:noescape
func cgocall(fn uintptr, arg unsafe.Pointer) int32

// Call invokes a generated ABI0 stub on a stack-allocated frame (noreenter).
func Call[T any](abi0 uintptr, f T) T {
	cgocall(abi0, unsafe.Pointer(&f))
	return f
}

// Reenter invokes a generated ABI0 stub on a pooled heap frame, keeping the
// frame address stable if C synchronously calls back into Go and grows the stack.
func Reenter[T any](p *sync.Pool, abi0 uintptr, v T) T {
	f := p.Get().(*T)
	*f = v
	cgocall(abi0, unsafe.Pointer(f))
	out := *f
	var zero T
	*f = zero
	p.Put(f)
	return out
}

// Bool converts a bool to a C integer (0 or 1).
func Bool(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

type gp6Frame struct {
	_  structs.HostLayout
	fn uintptr
	a  [6]uintptr
	r  uintptr
}

type gp10Frame struct {
	_  structs.HostLayout
	fn uintptr
	a  [10]uintptr
	r  uintptr
}

var (
	gp6ABI0  uintptr
	gp10ABI0 uintptr

	gp6Pool  = sync.Pool{New: func() any { return new(gp6Frame) }}
	gp10Pool = sync.Pool{New: func() any { return new(gp10Frame) }}
)

func callGP6(f gp6Frame) uintptr {
	cgocall(gp6ABI0, unsafe.Pointer(&f))
	return f.r
}

func reenterGP6(v gp6Frame) uintptr {
	f := gp6Pool.Get().(*gp6Frame)
	*f = v
	cgocall(gp6ABI0, unsafe.Pointer(f))
	r := f.r
	gp6Pool.Put(f)
	return r
}

func callGP10(f gp10Frame) uintptr {
	cgocall(gp10ABI0, unsafe.Pointer(&f))
	return f.r
}

func reenterGP10(v gp10Frame) uintptr {
	f := gp10Pool.Get().(*gp10Frame)
	*f = v
	cgocall(gp10ABI0, unsafe.Pointer(f))
	r := f.r
	gp10Pool.Put(f)
	return r
}

var (
	escapeSink  unsafe.Pointer
	escapeNever bool
)

// Ptr converts a Go pointer to uintptr while marking the pointee (and any
// pointers reachable from it) as escaping to the heap so Go stack growth
// before or during an FFI call cannot relocate the object behind the raw
// uintptr. Callers must still keep the pointer live (e.g. via runtime.KeepAlive)
// until the FFI call returns.
//
//go:noinline
func Ptr(p unsafe.Pointer) uintptr {
	if escapeNever {
		escapeSink = p
	}
	return uintptr(p)
}

func GP0(fn uintptr) uintptr { return callGP6(gp6Frame{fn: fn}) }

//go:uintptrescapes
func GP1(fn, a0 uintptr) uintptr { return callGP6(gp6Frame{fn: fn, a: [6]uintptr{a0}}) }

//go:uintptrescapes
func GP2(fn, a0, a1 uintptr) uintptr { return callGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1}}) }

//go:uintptrescapes
func GP3(fn, a0, a1, a2 uintptr) uintptr {
	return callGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2}})
}

//go:uintptrescapes
func GP4(fn, a0, a1, a2, a3 uintptr) uintptr {
	return callGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2, a3}})
}

//go:uintptrescapes
func GP7(fn, a0, a1, a2, a3, a4, a5, a6 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6}})
}

//go:uintptrescapes
func GP8(fn, a0, a1, a2, a3, a4, a5, a6, a7 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6, a7}})
}

//go:uintptrescapes
func GP9(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6, a7, a8}})
}

//go:uintptrescapes
func GP10(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8, a9 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6, a7, a8, a9}})
}

func ReenterGP0(fn uintptr) uintptr { return reenterGP6(gp6Frame{fn: fn}) }

//go:uintptrescapes
func ReenterGP1(fn, a0 uintptr) uintptr { return reenterGP6(gp6Frame{fn: fn, a: [6]uintptr{a0}}) }

//go:uintptrescapes
func ReenterGP2(fn, a0, a1 uintptr) uintptr {
	return reenterGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1}})
}

//go:uintptrescapes
func ReenterGP3(fn, a0, a1, a2 uintptr) uintptr {
	return reenterGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2}})
}

//go:uintptrescapes
func ReenterGP4(fn, a0, a1, a2, a3 uintptr) uintptr {
	return reenterGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2, a3}})
}

//go:uintptrescapes
func ReenterGP7(fn, a0, a1, a2, a3, a4, a5, a6 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6}})
}

//go:uintptrescapes
func ReenterGP8(fn, a0, a1, a2, a3, a4, a5, a6, a7 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6, a7}})
}

//go:uintptrescapes
func ReenterGP9(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6, a7, a8}})
}

//go:uintptrescapes
func ReenterGP10(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8, a9 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5, a6, a7, a8, a9}})
}
