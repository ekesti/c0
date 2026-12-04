//go:build windows && amd64

package rt

func GP5(fn, a0, a1, a2, a3, a4 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4}})
}

func GP6(fn, a0, a1, a2, a3, a4, a5 uintptr) uintptr {
	return callGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5}})
}

func ReenterGP5(fn, a0, a1, a2, a3, a4 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4}})
}

func ReenterGP6(fn, a0, a1, a2, a3, a4, a5 uintptr) uintptr {
	return reenterGP10(gp10Frame{fn: fn, a: [10]uintptr{a0, a1, a2, a3, a4, a5}})
}
