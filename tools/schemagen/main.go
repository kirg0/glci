package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

// A developer tool run by go:generate, not a glci command: outside the exit codes of SPEC §4.3
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("schemagen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "keys.yaml", "path of the dictionary source")
	out := fs.String("out", "keys_gen.go", "path of the generated Go file")
	pkg := fs.String("package", "schema", "package name of the generated file")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "schemagen: takes no positional arguments")
		return exitUsage
	}
	if err := generate(*in, *out, *pkg); err != nil {
		_, _ = fmt.Fprintln(stderr, "schemagen: "+err.Error())
		return exitFailure
	}
	return exitOK
}

func generate(in, out, pkg string) error {
	src, err := readFileBytes(in)
	if err != nil {
		return err
	}
	entries, err := load(in, src)
	if err != nil {
		return err
	}
	nodes, err := flatten(entries)
	if err != nil {
		return err
	}
	code, err := emit(pkg, in, nodes)
	if err != nil {
		return err
	}
	return writeFileBytes(out, code)
}

// Paths come from the go:generate line, not YAML, and tools/* is not linked into glci: outside SPEC §24.6

//nolint:forbidigo // developer-supplied path, see the note above
func readFileBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}

//nolint:forbidigo // developer-supplied path, see the note above
func writeFileBytes(path string, content []byte) error {
	return os.WriteFile(path, content, 0o644)
}
