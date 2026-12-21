//go:build unix || (windows && arm64)

package rt

//go:uintptrescapes
func GP5(fn, a0, a1, a2, a3, a4 uintptr) uintptr {
	return callGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2, a3, a4}})
}

//go:uintptrescapes
func GP6(fn, a0, a1, a2, a3, a4, a5 uintptr) uintptr {
	return callGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2, a3, a4, a5}})
}

//go:uintptrescapes
func ReenterGP5(fn, a0, a1, a2, a3, a4 uintptr) uintptr {
	return reenterGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2, a3, a4}})
}

//go:uintptrescapes
func ReenterGP6(fn, a0, a1, a2, a3, a4, a5 uintptr) uintptr {
	return reenterGP6(gp6Frame{fn: fn, a: [6]uintptr{a0, a1, a2, a3, a4, a5}})
}
