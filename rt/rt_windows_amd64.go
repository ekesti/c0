//go:build windows && amd64

package rt

//go:uintptrescapes
func GP5(fn, a0, a1, a2, a3, a4 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4}})
}

//go:uintptrescapes
func GP6(fn, a0, a1, a2, a3, a4, a5 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5}})
}

//go:uintptrescapes
func ReenterGP5(fn, a0, a1, a2, a3, a4 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4}})
}

//go:uintptrescapes
func ReenterGP6(fn, a0, a1, a2, a3, a4, a5 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5}})
}
