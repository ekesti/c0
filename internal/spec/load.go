package spec

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ekesti/c0/internal/abi"
)

var (
	knownOS = map[string]bool{
		"linux": true, "darwin": true, "windows": true, "freebsd": true,
		"netbsd": true, "android": true, "ios": true, "js": true, "wasip1": true,
	}
	knownArch = map[string]bool{
		"amd64": true, "arm64": true, "386": true, "arm": true,
		"riscv64": true, "ppc64le": true, "s390x": true, "loong64": true, "wasm": true,
	}
)

// DiscoverTargets inspects a package directory for //c0: directives and returns
// the supported abi.Targets matching each file's //go:build constraint (or
// explicit targets=... attributes).
func DiscoverTargets(dir string) ([]abi.Target, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	seen := make(map[abi.Target]bool)
	var out []abi.Target

	for _, e := range entries {
		name := e.Name()
		if !isSourceGoFile(e, true) {
			continue
		}
		path := filepath.Join(dir, name)
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !bytes.Contains(src, []byte("//c0:")) {
			continue
		}
		expr, err := parseBuildConstraint(src)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		explicit, err := findExplicitTargets(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		candidates := abi.AllTargets
		if len(explicit) > 0 {
			candidates = explicit
		}
		for _, t := range candidates {
			if (expr != nil && !matchesTarget(expr, t)) || !matchesFilenameTarget(name, t) {
				continue
			}
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// loadTargetFiles parses all Go source files in dir that match target.
func loadTargetFiles(fset *token.FileSet, dir string, target abi.Target, skipGenerated bool, mode parser.Mode) (pkgName string, files []*ast.File, names []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, nil, err
	}
	for _, e := range entries {
		if !isSourceGoFile(e, skipGenerated) {
			continue
		}
		name := e.Name()
		if !matchesFilenameTarget(name, target) {
			continue
		}
		fullPath := filepath.Join(dir, name)
		src, err := os.ReadFile(fullPath)
		if err != nil {
			return "", nil, nil, err
		}
		expr, err := parseBuildConstraint(src)
		if err != nil {
			return "", nil, nil, fmt.Errorf("%s: %w", fullPath, err)
		}
		if expr != nil && !matchesTarget(expr, target) {
			continue
		}
		f, err := parser.ParseFile(fset, fullPath, src, mode)
		if err != nil {
			return "", nil, nil, fmt.Errorf("parse %s: %w", fullPath, err)
		}
		if pkgName == "" {
			pkgName = f.Name.Name
		}
		files = append(files, f)
		names = append(names, name)
	}
	return pkgName, files, names, nil
}

func isSourceGoFile(e os.DirEntry, skipGenerated bool) bool {
	if e.IsDir() {
		return false
	}
	name := e.Name()
	if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
		return false
	}
	if skipGenerated && (strings.Contains(name, "_c0.") || strings.Contains(name, "_c0_")) {
		return false
	}
	return true
}

func parseBuildConstraint(src []byte) (constraint.Expr, error) {
	for raw := range bytes.SplitSeq(src, []byte("\n")) {
		line := strings.TrimSpace(string(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "//go:build ") {
			return constraint.Parse(line)
		}
		if !strings.HasPrefix(line, "//") {
			break
		}
	}
	return nil, nil
}

func matchesTarget(expr constraint.Expr, t abi.Target) bool {
	return expr.Eval(func(tag string) bool {
		switch tag {
		case t.OS, t.Arch, "gc":
			return true
		case "unix":
			return t.OS == "linux" || t.OS == "darwin"
		case "cgo":
			return false
		default:
			return strings.HasPrefix(tag, "go1.")
		}
	})
}

func matchesFilenameTarget(name string, t abi.Target) bool {
	parts := strings.Split(strings.TrimSuffix(name, ".go"), "_")
	if len(parts) < 2 {
		return true
	}
	last := parts[len(parts)-1]
	if knownArch[last] {
		if last != t.Arch {
			return false
		}
		if len(parts) >= 3 && knownOS[parts[len(parts)-2]] {
			return parts[len(parts)-2] == t.OS
		}
		return true
	}
	if knownOS[last] {
		return last == t.OS
	}
	return true
}

// sourceImporter resolves Go packages for any cross-compilation target using
// only the standard library (`go/importer` for portable stdlib + `go list` +
// `go/types` with IgnoreFuncBodies for external or OS-specific packages).
type sourceImporter struct {
	workDir string
	target  abi.Target
	def     types.Importer
	cache   map[string]*types.Package
}

func newSourceImporter(workDir string, target abi.Target) *sourceImporter {
	return &sourceImporter{
		workDir: workDir,
		target:  target,
		def:     importer.Default(),
		cache:   make(map[string]*types.Package),
	}
}

func (s *sourceImporter) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if pkg, ok := s.cache[path]; ok {
		return pkg, nil
	}
	if !strings.Contains(path, ".") && path != "syscall" {
		if pkg, err := s.def.Import(path); err == nil {
			s.cache[path] = pkg
			return pkg, nil
		}
	}

	cmd := exec.Command("go", "list", "-e", "-f", "{{.Dir}}", path)
	cmd.Dir = s.workDir
	cmd.Env = append(os.Environ(), "GOOS="+s.target.OS, "GOARCH="+s.target.Arch, "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		return s.def.Import(path)
	}
	pkgDir := strings.TrimSpace(string(out))
	if pkgDir == "" {
		return s.def.Import(path)
	}

	fset := token.NewFileSet()
	pkgName, files, _, err := loadTargetFiles(fset, pkgDir, s.target, false, 0)
	if err != nil || len(files) == 0 {
		return types.NewPackage(path, filepath.Base(path)), nil
	}

	placeholder := types.NewPackage(path, pkgName)
	s.cache[path] = placeholder
	conf := types.Config{
		Importer:         s,
		Sizes:            types.SizesFor("gc", s.target.Arch),
		IgnoreFuncBodies: true,
		Error:            func(error) {},
	}
	if pkg, _ := conf.Check(path, fset, files, nil); pkg != nil {
		s.cache[path] = pkg
		return pkg, nil
	}
	return placeholder, nil
}
