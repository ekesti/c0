package abi

import "fmt"

// Target identifies a supported OS and CPU architecture pair.
type Target struct {
	OS   string
	Arch string
}

// CallConv identifies the foreign calling convention.
type CallConv uint8

const (
	ConvC CallConv = iota
	ConvObjC
	ConvCOM
)

func (c CallConv) String() string {
	switch c {
	case ConvC:
		return "c"
	case ConvObjC:
		return "objc"
	case ConvCOM:
		return "com"
	default:
		return fmt.Sprintf("CallConv(%d)", c)
	}
}

var (
	LinuxAMD64   = Target{OS: "linux", Arch: "amd64"}
	LinuxARM64   = Target{OS: "linux", Arch: "arm64"}
	DarwinAMD64  = Target{OS: "darwin", Arch: "amd64"}
	DarwinARM64  = Target{OS: "darwin", Arch: "arm64"}
	WindowsAMD64 = Target{OS: "windows", Arch: "amd64"}
	WindowsARM64 = Target{OS: "windows", Arch: "arm64"}

	AllTargets = []Target{
		LinuxAMD64,
		LinuxARM64,
		DarwinAMD64,
		DarwinARM64,
		WindowsAMD64,
		WindowsARM64,
	}
)

func (t Target) String() string { return t.OS + "/" + t.Arch }
func (t Target) PtrSize() int64 { return 8 }
func (t Target) IsAMD64() bool  { return t.Arch == "amd64" }
func (t Target) IsARM64() bool  { return t.Arch == "arm64" }
func (t Target) IsDarwin() bool { return t.OS == "darwin" }
func (t Target) IsWindows() bool {
	return t.OS == "windows"
}

func (t Target) Validate() error {
	switch t {
	case LinuxAMD64, LinuxARM64, DarwinAMD64, DarwinARM64, WindowsAMD64, WindowsARM64:
		return nil
	default:
		return fmt.Errorf("abi: unsupported target %s", t)
	}
}
