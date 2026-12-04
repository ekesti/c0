package spec

import "github.com/ekesti/c0/internal/abi"

// Package is the parsed c0 specification for one Go package on one target.
type Package struct {
	Name        string
	Dir         string
	Target      abi.Target
	SourceFile  string // Base name of primary spec file (used to name generated files)
	Imports     []ImportSpec
	Calls       []CallSpec
	Callbacks   []CallbackSpec
	LeafGetters []LeafGetterSpec
	LeafNoops   []LeafNoopSpec
	Layouts     []LayoutSpec
}

// ImportSpec records an import needed to spell Go types referenced in generated wrappers.
type ImportSpec struct {
	Alias string
	Path  string
}

// Param describes one Go parameter in a generated wrapper or callback.
type Param struct {
	Name   string
	GoType string // Go type expression valid in the target package (e.g. "NSRect", "id", "*runMetrics")
	ABI    *abi.Type
}

// Result describes a Go return type (nil ABI or abi.Void for void).
type Result struct {
	GoType string
	ABI    *abi.Type
}

// CallSpec describes one Go->C/ObjC/COM call wrapper to generate.
type CallSpec struct {
	Name         string       // Generated Go function name (or var name when AssignVar is true)
	AssignVar    bool         // True => emit _c0_impl_<Name> and bind package var <Name> in init()
	Conv         abi.CallConv // ConvC, ConvObjC, ConvCOM
	NoReenter    bool         // True => stack frame + //go:noescape (0 allocs, no pool)
	CaptureErrno bool         // True => return trailing uintptr errno
	ErrnoFnExpr  string       // Unix __errno_location / __error uintptr expr (optional on Windows)
	FnExpr       string       // Package-level uintptr expression (empty => explicit fn uintptr arg 0)
	FnStretExpr  string       // Optional darwin/amd64 objc_msgSend_stret / objc_msgSendSuper_stret expression
	ExplicitFn   bool         // True when Go wrapper takes fn uintptr as first parameter
	ObjCSel      string       // Non-empty for ObjC methods with a fixed selector name
	ObjCSelVar   string       // Optional existing package-level selector var expression
	ObjCSuper    bool         // True when calling msgSendSuper
	COMSlot      int          // Vtable slot index for ConvCOM (-1 if not COM)
	Params       []Param      // Full ABI parameter list (for ObjC includes receiver & sel; for COM includes self)
	GoParams     []Param      // Parameters exposed on the generated Go wrapper signature
	Result       Result
}

// CallbackSpec describes one C->Go callback entry point to generate.
type CallbackSpec struct {
	Name       string       // Type name (generates <Name>Addr() uintptr)
	TargetFunc string       // Go function in the package invoked by the callback
	Conv       abi.CallConv // ConvC or ConvCOM
	Params     []Param
	Result     Result
}

// LeafGetterSpec describes a pure C-ABI leaf callback reading one scalar field
// from a struct pointer passed as arg 0.
type LeafGetterSpec struct {
	Name        string // Type name (generates <Name>Addr() uintptr)
	FieldName   string
	FieldOffset int64
	Result      Result
}

// LeafNoopSpec describes a pure C-ABI leaf no-op callback (literally RET).
type LeafNoopSpec struct {
	Name string // Type name (generates <Name>Addr() uintptr)
}

// LayoutSpec requests a generated compile/test-time layout verification check.
type LayoutSpec struct {
	GoType string
	ABI    *abi.Type
}

// IsEmpty reports whether any c0 declarations were found.
func (p *Package) IsEmpty() bool {
	return len(p.Calls) == 0 &&
		len(p.Callbacks) == 0 &&
		len(p.LeafGetters) == 0 &&
		len(p.LeafNoops) == 0 &&
		len(p.Layouts) == 0
}
