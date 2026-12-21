package rt

import (
	"structs"
	"sync"
	"unsafe"
)

const (
	FlagCOM   uintptr = 1 << 0 // Load target from GP[0]->vtable + Fn (slot*8)
	FlagErrno uintptr = 1 << 1 // Capture Unix errno or Windows TEB LastError
)

// FlagsXMM encodes the SysV AMD64 variadic AL (number of XMM arg registers, 0..8)
// in bits 8..11 of Frame.Flags.
func FlagsXMM(n int) uintptr { return uintptr(n&0xf) << 8 }

// Frame carries compile-time-lowered register arguments, optional outbound stack
// arguments, and return registers for universal C/ObjC/COM calls.
type Frame struct {
	_       structs.HostLayout
	Fn      uintptr        // offset   0: target fn ptr, or COM slot*8 when FlagCOM is set
	Flags   uintptr        // offset   8: FlagCOM | FlagErrno | FlagsXMM(n)
	GP      [8]uintptr     // offset  16: SysV DI..R9 (0..5); Win64 CX..R9 (0..3); ARM64 R0..R7 (0..7)
	FP      [8]uint64      // offset  80: SysV X0..X7 (0..7); Win64 X0..X3 (0..3); ARM64 F0..F7 (0..7)
	SRet    unsafe.Pointer // offset 144: indirect return pointer (SysV DI; Win64 CX/DX; ARM64 R8/R1; LP64D A0)
	Stack   unsafe.Pointer // offset 152: outbound stack args buffer (8-byte multiple)
	StackSz uintptr        // offset 160: outbound stack args byte length (0 if none)
	Errno   uintptr        // offset 168: IN Unix errno fn ptr; OUT captured errno / LastError
	GR      [2]uintptr     // offset 176: OUT GP return regs (AX, DX / R0, R1)
	FR      [4]uint64      // offset 192: OUT FP return regs (X0, X1 / F0..F3)
}

// HeapFrame is a pooled Frame with inline heap storage for reentrant calls
// whose stack args, indirect struct copies, sret buffer, or pinned Go pointers
// must remain at stable addresses if C calls back into Go and grows the stack.
type HeapFrame struct {
	Frame
	Buf       [256]byte
	LargeBuf  []byte
	Pins      [8]unsafe.Pointer
	ExtraPins []unsafe.Pointer
}

var (
	execABI0      uintptr
	heapFramePool = sync.Pool{New: func() any { return new(HeapFrame) }}
)

// Exec invokes the lowered C/ObjC/COM call described by f.
func (f *Frame) Exec() { cgocall(execABI0, unsafe.Pointer(f)) }

// RetPtr reinterprets GR[0] as an unsafe.Pointer without a uintptr->unsafe.Pointer cast.
func (f *Frame) RetPtr() unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&f.GR[0])) }

// Acquire returns a zeroed HeapFrame from the shared pool.
func Acquire() *HeapFrame { return heapFramePool.Get().(*HeapFrame) }

// Release clears hf (including Pins) and returns it to the shared pool.
func Release(hf *HeapFrame) {
	*hf = HeapFrame{}
	heapFramePool.Put(hf)
}

// ReadU64 reads exact size (1..8) bytes from base+off into a little-endian uint64.
func ReadU64(base unsafe.Pointer, off, size uintptr) uint64 {
	p := unsafe.Add(base, off)
	switch size {
	case 8:
		return *(*uint64)(p)
	case 4:
		return uint64(*(*uint32)(p))
	case 2:
		return uint64(*(*uint16)(p))
	case 1:
		return uint64(*(*uint8)(p))
	default:
		var v uint64
		b := unsafe.Slice((*byte)(p), size)
		for i := int(size) - 1; i >= 0; i-- {
			v = (v << 8) | uint64(b[i])
		}
		return v
	}
}

// WriteU64 writes exact size (1..8) little-endian bytes of v to base+off.
func WriteU64(base unsafe.Pointer, off, size uintptr, v uint64) {
	p := unsafe.Add(base, off)
	switch size {
	case 8:
		*(*uint64)(p) = v
	case 4:
		*(*uint32)(p) = uint32(v)
	case 2:
		*(*uint16)(p) = uint16(v)
	case 1:
		*(*uint8)(p) = uint8(v)
	default:
		b := unsafe.Slice((*byte)(p), size)
		for i := range b {
			b[i] = byte(v)
			v >>= 8
		}
	}
}

// Copy copies size bytes from src+srcOff to dst+dstOff.
func Copy(dst unsafe.Pointer, dstOff uintptr, src unsafe.Pointer, srcOff, size uintptr) {
	copy(
		unsafe.Slice((*byte)(unsafe.Add(dst, dstOff)), size),
		unsafe.Slice((*byte)(unsafe.Add(src, srcOff)), size),
	)
}
