package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/ekesti/c0/internal/abi"
	"github.com/ekesti/c0/internal/emit"
)

func main() {
	var (
		prefix     = flag.String("prefix", "c0_gen", "filename prefix for generated files")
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
		var err error
		targets, err = abi.ParseTargetList(*targetsStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "c0: %v\n", err)
			os.Exit(2)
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
