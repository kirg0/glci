package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("relnotes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tag := fs.String("tag", "", "release tag vX.Y.Z[-pre-release]; prints its notes instead of only checking the format")
	out := fs.String("out", "", "file that receives the release notes instead of stdout; needs -tag")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 1 {
		_, _ = fmt.Fprintln(stderr, "relnotes: want exactly one argument, the path of CHANGELOG.md")
		return exitUsage
	}
	if *out != "" && *tag == "" {
		_, _ = fmt.Fprintln(stderr, "relnotes: -out needs -tag")
		return exitUsage
	}
	src, err := readFileBytes(fs.Arg(0))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "relnotes: "+err.Error())
		return exitFailure
	}
	if *tag == "" {
		if err := checkChangelog(src); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return exitFailure
		}
		return exitOK
	}
	notes, err := releaseNotes(src, *tag)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err.Error())
		return exitFailure
	}
	content := []byte(notes + "\n")
	if *out == "" {
		_, err = stdout.Write(content)
	} else {
		err = writeFileBytes(*out, content)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "relnotes: "+err.Error())
		return exitFailure
	}
	return exitOK
}

//nolint:forbidigo // command-line path, never from YAML
func readFileBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}

//nolint:forbidigo // command-line path, never from YAML
func writeFileBytes(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}
