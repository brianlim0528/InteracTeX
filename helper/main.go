package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

// Version is the helper version reported by --version.
const Version = "0.1.0"

func run(args []string, stdin io.Reader, stdout io.Writer) int {
	fs := flag.NewFlagSet("texview", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	mainFile := fs.String("main", "", "path to the main .tex file")
	engine := fs.String("engine", "", "LaTeX engine (e.g. pdflatex, xelatex, lualatex)")
	version := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *version {
		fmt.Fprintf(stdout, "texview %s\n", Version)
		return 0
	}
	_ = mainFile
	_ = engine
	_ = stdin
	// Server wiring lands in a later task.
	fmt.Fprintln(os.Stderr, "texview: server not implemented yet")
	return 1
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout))
}
