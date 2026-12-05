package abi

import "fmt"

// Kind classifies a canonical C/ABI value type.
type Kind uint8

const (
	Void Kind = iota
	Bool
	Int8
	Uint8
	Int16
	Uint16
	Int32
	Uint32
	Int64
	Uint64
	Uintptr
	Float32
	Float64
	Pointer
	Struct
	Array
)

// Field describes one field of a Struct type with host-layout offset.
type Field struct {
	Name   string
	Type   *Type
	Offset int64
}

// Type describes a canonical ABI type with exact byte size and alignment.
type Type struct {
	Kind   Kind
	Name   string
	Size   int64
	Align  int64
	Elem   *Type   // Array element type
	Len    int64   // Array length
	Fields []Field // Struct fields (in ascending offset order)
}

func VoidType() *Type    { return &Type{Kind: Void, Name: "void", Size: 0, Align: 1} }
func BoolType() *Type    { return &Type{Kind: Bool, Name: "bool", Size: 1, Align: 1} }
func Int8Type() *Type    { return &Type{Kind: Int8, Name: "int8", Size: 1, Align: 1} }
func Uint8Type() *Type   { return &Type{Kind: Uint8, Name: "uint8", Size: 1, Align: 1} }
func Int16Type() *Type   { return &Type{Kind: Int16, Name: "int16", Size: 2, Align: 2} }
func Uint16Type() *Type  { return &Type{Kind: Uint16, Name: "uint16", Size: 2, Align: 2} }
func Int32Type() *Type   { return &Type{Kind: Int32, Name: "int32", Size: 4, Align: 4} }
func Uint32Type() *Type  { return &Type{Kind: Uint32, Name: "uint32", Size: 4, Align: 4} }
func Int64Type() *Type   { return &Type{Kind: Int64, Name: "int64", Size: 8, Align: 8} }
func Uint64Type() *Type  { return &Type{Kind: Uint64, Name: "uint64", Size: 8, Align: 8} }
func UintptrType() *Type { return &Type{Kind: Uintptr, Name: "uintptr", Size: 8, Align: 8} }
func Float32Type() *Type { return &Type{Kind: Float32, Name: "float32", Size: 4, Align: 4} }
func Float64Type() *Type { return &Type{Kind: Float64, Name: "float64", Size: 8, Align: 8} }
func PointerType(name string) *Type {
	if name == "" {
		name = "unsafe.Pointer"
	}
	return &Type{Kind: Pointer, Name: name, Size: 8, Align: 8}
}

// ArrayType builds a fixed-size C array type.
func ArrayType(elem *Type, n int64) *Type {
	return &Type{
		Kind:  Array,
		Name:  fmt.Sprintf("[%d]%s", n, elem.Name),
		Size:  elem.Size * n,
		Align: elem.Align,
		Elem:  elem,
		Len:   n,
	}
}

// StructType builds a C-layout struct with natural alignment and trailing padding.
func StructType(name string, fields []Field) *Type {
	out := make([]Field, len(fields))
	var off int64
	maxAlign := int64(1)
	for i, f := range fields {
		if f.Type.Align > maxAlign {
			maxAlign = f.Type.Align
		}
		off = alignUp(off, f.Type.Align)
		out[i] = Field{
			Name:   f.Name,
			Type:   f.Type,
			Offset: off,
		}
		off += f.Type.Size
	}
	size := alignUp(off, maxAlign)
	return &Type{
		Kind:   Struct,
		Name:   name,
		Size:   size,
		Align:  maxAlign,
		Fields: out,
	}
}

func (t *Type) IsVoid() bool  { return t == nil || t.Kind == Void }
func (t *Type) IsFloat() bool { return t != nil && (t.Kind == Float32 || t.Kind == Float64) }
func (t *Type) IsScalar() bool {
	return t != nil && t.Kind != Void && t.Kind != Struct && t.Kind != Array
}

func (t *Type) IsInteger() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case Bool, Int8, Uint8, Int16, Uint16, Int32, Uint32, Int64, Uint64, Uintptr, Pointer:
		return true
	default:
		return false
	}
}

// IsSignedSubWord reports whether t is a signed integer narrower than 32 bits
// (int8 or int16) that ABIs such as DarwinPCS and SysV AMD64 require callers
// and callees to sign-extend to 32 bits in GP registers.
func (t *Type) IsSignedSubWord() bool {
	return t != nil && (t.Kind == Int8 || t.Kind == Int16)
}

// ContainsPointer reports whether t is a pointer or a composite type containing
// at least one pointer field/element.
func (t *Type) ContainsPointer() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case Pointer:
		return true
	case Array:
		return t.Len > 0 && t.Elem.ContainsPointer()
	case Struct:
		for _, f := range t.Fields {
			if f.Type.ContainsPointer() {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// HFA checks whether t is an AAPCS64 Homogeneous Floating-point Aggregate:
// a composite type whose flattened leaf fields are 1..4 identical Float32 or
// Float64 values with no interior or trailing padding.
func (t *Type) HFA() (elemKind Kind, count int, ok bool) {
	if t == nil || (t.Kind != Struct && t.Kind != Array) || t.Size == 0 {
		return Void, 0, false
	}
	var base Kind
	var totalBytes int64
	if !collectHFA(t, &base, &count, &totalBytes) {
		return Void, 0, false
	}
	if count < 1 || count > 4 || totalBytes != t.Size {
		return Void, 0, false
	}
	return base, count, true
}

func collectHFA(t *Type, base *Kind, count *int, totalBytes *int64) bool {
	switch t.Kind {
	case Float32, Float64:
		if *base == Void {
			*base = t.Kind
		} else if *base != t.Kind {
			return false
		}
		*count++
		if *count > 4 {
			return false
		}
		*totalBytes += t.Size
		return true
	case Array:
		if t.Len == 0 {
			return false
		}
		for range t.Len {
			if !collectHFA(t.Elem, base, count, totalBytes) {
				return false
			}
		}
		return true
	case Struct:
		if len(t.Fields) == 0 {
			return false
		}
		for _, f := range t.Fields {
			if !collectHFA(f.Type, base, count, totalBytes) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func alignUp(v, align int64) int64 {
	if align <= 1 {
		return v
	}
	return (v + align - 1) &^ (align - 1)
}
