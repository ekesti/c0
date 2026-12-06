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
	LinuxRISCV64 = Target{OS: "linux", Arch: "riscv64"}
	LinuxLOONG64 = Target{OS: "linux", Arch: "loong64"}
	AndroidAMD64 = Target{OS: "android", Arch: "amd64"}
	AndroidARM64 = Target{OS: "android", Arch: "arm64"}
	DarwinAMD64  = Target{OS: "darwin", Arch: "amd64"}
	DarwinARM64  = Target{OS: "darwin", Arch: "arm64"}
	IOSAMD64     = Target{OS: "ios", Arch: "amd64"}
	IOSARM64     = Target{OS: "ios", Arch: "arm64"}
	FreeBSDAMD64 = Target{OS: "freebsd", Arch: "amd64"}
	FreeBSDARM64 = Target{OS: "freebsd", Arch: "arm64"}
	NetBSDAMD64  = Target{OS: "netbsd", Arch: "amd64"}
	NetBSDARM64  = Target{OS: "netbsd", Arch: "arm64"}
	WindowsAMD64 = Target{OS: "windows", Arch: "amd64"}
	WindowsARM64 = Target{OS: "windows", Arch: "arm64"}

	AllTargets = []Target{
		LinuxAMD64,
		LinuxARM64,
		LinuxRISCV64,
		LinuxLOONG64,
		AndroidAMD64,
		AndroidARM64,
		DarwinAMD64,
		DarwinARM64,
		IOSAMD64,
		IOSARM64,
		FreeBSDAMD64,
		FreeBSDARM64,
		NetBSDAMD64,
		NetBSDARM64,
		WindowsAMD64,
		WindowsARM64,
	}
)

func (t Target) String() string           { return t.OS + "/" + t.Arch }
func (t Target) IsAMD64() bool            { return t.Arch == "amd64" }
func (t Target) IsARM64() bool            { return t.Arch == "arm64" }
func (t Target) IsRISCV64() bool          { return t.Arch == "riscv64" }
func (t Target) IsLOONG64() bool          { return t.Arch == "loong64" }
func (t Target) IsLP64D() bool            { return t.Arch == "riscv64" || t.Arch == "loong64" }
func (t Target) NeedsFloat32NaNBox() bool { return t.IsLP64D() }
func (t Target) IsApple() bool            { return t.OS == "darwin" || t.OS == "ios" }
func (t Target) IsWindows() bool          { return t.OS == "windows" }

// NeedsFakeCgo reports whether C calls or Unix callbacks on target require
// purego's fakecgo runtime initialization under CGO_ENABLED=0. Android and iOS
// build with CGO_ENABLED=1 (where c0/rt imports runtime/cgo), and Windows
// supports runtime.cgocall natively without fakecgo.
func (t Target) NeedsFakeCgo() bool {
	return t.OS == "linux" || t.OS == "darwin" || t.OS == "freebsd" || t.OS == "netbsd"
}

func (t Target) Validate() error {
	switch t {
	case LinuxAMD64, LinuxARM64, LinuxRISCV64, LinuxLOONG64,
		AndroidAMD64, AndroidARM64,
		DarwinAMD64, DarwinARM64,
		IOSAMD64, IOSARM64,
		FreeBSDAMD64, FreeBSDARM64,
		NetBSDAMD64, NetBSDARM64,
		WindowsAMD64, WindowsARM64:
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
