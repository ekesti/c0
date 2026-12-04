package emit

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/spec"
)

// Options controls code generation output.
type Options struct {
	Prefix string // Filename prefix (default: "zz")
}

// OutputFile is one generated file in memory.
type OutputFile struct {
	Name    string
	Content []byte
}

// GenerateTarget produces all Go, Plan 9 assembly, and optional layout test
// files for one parsed package and target.
func GenerateTarget(pkg *spec.Package, opts Options) ([]OutputFile, error) {
	if pkg.IsEmpty() {
		return nil, nil
	}
	prefix := opts.Prefix
	if prefix == "" {
		prefix = "zz"
	}

	callPlans := make([]*abi.CallPlan, len(pkg.Calls))
	for i, c := range pkg.Calls {
		plan, err := abi.LowerCall(pkg.Target, c.Conv, abi.Signature{
			Params:       paramABITypes(c.Params),
			Result:       c.Result.ABI,
			CaptureErrno: c.CaptureErrno,
		})
		if err != nil {
			return nil, fmt.Errorf("lower call %s (%s): %w", c.Name, pkg.Target, err)
		}
		callPlans[i] = plan
	}

	cbPlans := make([]*abi.CallbackPlan, len(pkg.Callbacks))
	for i, cb := range pkg.Callbacks {
		plan, err := abi.LowerCallback(pkg.Target, cb.Conv, abi.Signature{
			Params: paramABITypes(cb.Params),
			Result: cb.Result.ABI,
		})
		if err != nil {
			return nil, fmt.Errorf("lower callback %s (%s): %w", cb.Name, pkg.Target, err)
		}
		cbPlans[i] = plan
	}

	tag := pkg.Target.OS + "_" + pkg.Target.Arch
	goSrc, err := emitGo(pkg, callPlans)
	if err != nil {
		return nil, fmt.Errorf("emit go (%s): %w", pkg.Target, err)
	}

	var asmSrc []byte
	switch {
	case pkg.Target.IsAMD64():
		asmSrc = emitAMD64Asm(pkg, callPlans, cbPlans)
	case pkg.Target.IsARM64():
		asmSrc = emitARM64Asm(pkg, callPlans, cbPlans)
	default:
		return nil, fmt.Errorf("unsupported arch %s", pkg.Target.Arch)
	}

	out := []OutputFile{
		{Name: fmt.Sprintf("%s_c0_%s.go", prefix, tag), Content: goSrc},
		{Name: fmt.Sprintf("%s_c0_%s.s", prefix, tag), Content: asmSrc},
	}

	if len(pkg.Layouts) > 0 {
		layoutSrc, err := emitLayoutTest(pkg)
		if err != nil {
			return nil, fmt.Errorf("emit layout test (%s): %w", pkg.Target, err)
		}
		out = append(out, OutputFile{
			Name:    fmt.Sprintf("%s_c0_%s_layout_test.go", prefix, tag),
			Content: layoutSrc,
		})
	}
	return out, nil
}

// GenerateDir discovers targets in dir, parses each target, and writes all
// generated files to dir.
func GenerateDir(dir string, targets []abi.Target, opts Options) ([]string, error) {
	if len(targets) == 0 {
		var err error
		targets, err = spec.DiscoverTargets(dir)
		if err != nil {
			return nil, err
		}
	}
	var written []string
	for _, t := range targets {
		pkg, err := spec.ParsePackage(dir, t)
		if err != nil {
			return nil, fmt.Errorf("parse %s (%s): %w", dir, t, err)
		}
		if pkg.IsEmpty() {
			continue
		}
		files, err := GenerateTarget(pkg, opts)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			dst := filepath.Join(dir, f.Name)
			if err := os.WriteFile(dst, f.Content, 0o644); err != nil {
				return nil, err
			}
			written = append(written, dst)
		}
	}
	return written, nil
}

func paramABITypes(params []spec.Param) []*abi.Type {
	out := make([]*abi.Type, len(params))
	for i, p := range params {
		out[i] = p.ABI
	}
	return out
}

// winCallbackUsesSyscallThunk reports whether a Windows callback can be
// implemented as a lightweight register-shuffle thunk around syscall.NewCallback
// (no structs, <=8 scalar/float params, void or scalar/float return).
func winCallbackUsesSyscallThunk(cb spec.CallbackSpec) bool {
	if len(cb.Params) > 8 {
		return false
	}
	for _, p := range cb.Params {
		if !p.ABI.IsScalar() {
			return false
		}
	}
	return cb.Result.ABI.IsVoid() || cb.Result.ABI.IsScalar()
}

func emitAsmHeader(b *bytes.Buffer, abi0, sym, flags, frame string) {
	fmt.Fprintf(b, "GLOBL %s(SB), NOPTR|RODATA, $8\n", abi0)
	fmt.Fprintf(b, "DATA  %s(SB)/8, $%s(SB)\n", abi0, sym)
	fmt.Fprintf(b, "TEXT  %s(SB), %s, %s\n", sym, flags, frame)
}

func alignUp64(v, align int64) int64 {
	if align <= 1 {
		return v
	}
	return (v + align - 1) &^ (align - 1)
}
