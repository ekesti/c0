package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/emit"
)

func main() {
	var (
		prefix     = flag.String("prefix", "zz", "filename prefix for generated files")
		targetsStr = flag.String("targets", "", "comma-separated os/arch targets (default: auto-discover from build tags)")
		verbose    = flag.Bool("v", false, "print generated file paths")
	)
	flag.Parse()

	dir := "."
	if flag.NArg() > 0 {
		dir = flag.Arg(0)
	}

	var targets []abi.Target
	if *targetsStr != "" {
		for part := range strings.SplitSeq(*targetsStr, ",") {
			osName, archName, ok := strings.Cut(strings.TrimSpace(part), "/")
			if !ok {
				fmt.Fprintf(os.Stderr, "c0: invalid target %q (want os/arch)\n", part)
				os.Exit(2)
			}
			t := abi.Target{OS: osName, Arch: archName}
			if err := t.Validate(); err != nil {
				fmt.Fprintf(os.Stderr, "c0: %v\n", err)
				os.Exit(2)
			}
			targets = append(targets, t)
		}
	}

	written, err := emit.GenerateDir(dir, targets, emit.Options{Prefix: *prefix})
	if err != nil {
		fmt.Fprintf(os.Stderr, "c0: %v\n", err)
		os.Exit(1)
	}
	if *verbose {
		for _, p := range written {
			fmt.Println(p)
		}
	}
}
