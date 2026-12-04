//go:build windows

package rt

import "unsafe"

var (
	comGP4ABI0  uintptr
	comGP10ABI0 uintptr
)

func callCOM4(f gp6Frame) uintptr {
	cgocall(comGP4ABI0, unsafe.Pointer(&f))
	return f.r
}

func reenterCOM4(v gp6Frame) uintptr {
	f := gp6Pool.Get().(*gp6Frame)
	*f = v
	cgocall(comGP4ABI0, unsafe.Pointer(f))
	r := f.r
	gp6Pool.Put(f)
	return r
}

func callCOM10(f gp10Frame) uintptr {
	cgocall(comGP10ABI0, unsafe.Pointer(&f))
	return f.r
}

func reenterCOM10(v gp10Frame) uintptr {
	f := gp10Pool.Get().(*gp10Frame)
	*f = v
	cgocall(comGP10ABI0, unsafe.Pointer(f))
	r := f.r
	gp10Pool.Put(f)
	return r
}

func COMGP1(slotOff, self uintptr) uintptr {
	return callCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self}})
}

func COMGP2(slotOff, self, a1 uintptr) uintptr {
	return callCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self, a1}})
}

func COMGP3(slotOff, self, a1, a2 uintptr) uintptr {
	return callCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self, a1, a2}})
}

func COMGP4(slotOff, self, a1, a2, a3 uintptr) uintptr {
	return callCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self, a1, a2, a3}})
}

func COMGP5(slotOff, self, a1, a2, a3, a4 uintptr) uintptr {
	return callCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4}})
}

func COMGP6(slotOff, self, a1, a2, a3, a4, a5 uintptr) uintptr {
	return callCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5}})
}

func COMGP7(slotOff, self, a1, a2, a3, a4, a5, a6 uintptr) uintptr {
	return callCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6}})
}

func COMGP8(slotOff, self, a1, a2, a3, a4, a5, a6, a7 uintptr) uintptr {
	return callCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6, a7}})
}

func COMGP9(slotOff, self, a1, a2, a3, a4, a5, a6, a7, a8 uintptr) uintptr {
	return callCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6, a7, a8}})
}

func COMGP10(slotOff, self, a1, a2, a3, a4, a5, a6, a7, a8, a9 uintptr) uintptr {
	return callCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6, a7, a8, a9}})
}

func ReenterCOMGP1(slotOff, self uintptr) uintptr {
	return reenterCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self}})
}

func ReenterCOMGP2(slotOff, self, a1 uintptr) uintptr {
	return reenterCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self, a1}})
}

func ReenterCOMGP3(slotOff, self, a1, a2 uintptr) uintptr {
	return reenterCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self, a1, a2}})
}

func ReenterCOMGP4(slotOff, self, a1, a2, a3 uintptr) uintptr {
	return reenterCOM4(gp6Frame{fn: slotOff, a: [6]uintptr{self, a1, a2, a3}})
}

func ReenterCOMGP5(slotOff, self, a1, a2, a3, a4 uintptr) uintptr {
	return reenterCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4}})
}

func ReenterCOMGP6(slotOff, self, a1, a2, a3, a4, a5 uintptr) uintptr {
	return reenterCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5}})
}

func ReenterCOMGP7(slotOff, self, a1, a2, a3, a4, a5, a6 uintptr) uintptr {
	return reenterCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6}})
}

func ReenterCOMGP8(slotOff, self, a1, a2, a3, a4, a5, a6, a7 uintptr) uintptr {
	return reenterCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6, a7}})
}

func ReenterCOMGP9(slotOff, self, a1, a2, a3, a4, a5, a6, a7, a8 uintptr) uintptr {
	return reenterCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6, a7, a8}})
}

func ReenterCOMGP10(slotOff, self, a1, a2, a3, a4, a5, a6, a7, a8, a9 uintptr) uintptr {
	return reenterCOM10(gp10Frame{fn: slotOff, a: [10]uintptr{self, a1, a2, a3, a4, a5, a6, a7, a8, a9}})
}
