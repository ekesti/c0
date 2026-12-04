//go:build linux || darwin

package rt

import (
	"structs"
	"sync"
	"unsafe"
)

type gpfpFrame struct {
	_  structs.HostLayout
	fn uintptr
	gp [6]uintptr
	fp [8]uint64
	gr uintptr
	fr uint64
}

var (
	gpfpABI0 uintptr
	gpfpPool = sync.Pool{New: func() any { return new(gpfpFrame) }}
)

// GPFP invokes a Unix C/ObjC function taking up to 6 GP and 8 FP register scalars.
func GPFP(fn uintptr, gp [6]uintptr, fp [8]uint64) (uintptr, uint64) {
	f := gpfpFrame{fn: fn, gp: gp, fp: fp}
	cgocall(gpfpABI0, unsafe.Pointer(&f))
	return f.gr, f.fr
}

// ReenterGPFP is the callback-safe pooled variant of GPFP.
func ReenterGPFP(fn uintptr, gp [6]uintptr, fp [8]uint64) (uintptr, uint64) {
	f := gpfpPool.Get().(*gpfpFrame)
	*f = gpfpFrame{fn: fn, gp: gp, fp: fp}
	cgocall(gpfpABI0, unsafe.Pointer(f))
	gr, fr := f.gr, f.fr
	gpfpPool.Put(f)
	return gr, fr
}
