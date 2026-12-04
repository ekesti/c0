package abi

import (
	"fmt"
	"strings"
)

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

func (t Target) String() string  { return t.OS + "/" + t.Arch }
func (t Target) IsAMD64() bool   { return t.Arch == "amd64" }
func (t Target) IsARM64() bool   { return t.Arch == "arm64" }
func (t Target) IsDarwin() bool  { return t.OS == "darwin" }
func (t Target) IsWindows() bool { return t.OS == "windows" }

func (t Target) Validate() error {
	switch t {
	case LinuxAMD64, LinuxARM64, DarwinAMD64, DarwinARM64, WindowsAMD64, WindowsARM64:
		return nil
	default:
		return fmt.Errorf("abi: unsupported target %s", t)
	}
}

// ParseTarget parses a single "os/arch" string into a validated Target.
func ParseTarget(s string) (Target, error) {
	osName, archName, ok := strings.Cut(strings.TrimSpace(s), "/")
	if !ok {
		return Target{}, fmt.Errorf("invalid target %q (want os/arch)", s)
	}
	t := Target{OS: osName, Arch: archName}
	if err := t.Validate(); err != nil {
		return Target{}, err
	}
	return t, nil
}

// ParseTargetList parses a comma-separated list of "os/arch" targets, deduplicating in order.
func ParseTargetList(list string) ([]Target, error) {
	var out []Target
	seen := make(map[Target]bool)
	for part := range strings.SplitSeq(list, ",") {
		t, err := ParseTarget(part)
		if err != nil {
			return nil, err
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}
