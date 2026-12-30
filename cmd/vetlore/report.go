package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"vetlore/internal/report"
)

func reportCmd(args []string) {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprintln(os.Stderr, "usage: vetlore report <dir>   (reads <dir>/report.json)") }
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	out, err := report.Write(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ no report was written:\n%v\n", err)
		os.Exit(1)
	}
	if abs, err := filepath.Abs(out); err == nil {
		out = abs
	}
	fmt.Printf("✓ report: %s\n  open it: open %q\n", out, out)
}
