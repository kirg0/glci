package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

const specConfig = "spec:\n  inputs:\n    level:\n      type: string\n      options:\n        - low\n        - high\n" +
	"    count:\n      type: number\n      default: 1\n" +
	"    steps:\n      type: array\n      default:\n        - a\n" +
	"    verbose:\n      type: boolean\n      default: true\n" +
	"---\nbuild:\n  script:\n    - make\n"

func TestLintTakesInputValuesFromTheCommandLine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		args        []string
		inputFile   string
		code        int
		stderrHas   string
		stderrLacks string
	}{
		{
			name:      "a required input nobody passed",
			code:      2,
			stderrHas: "inc.inputs",
		},
		{
			name: "--input satisfies it",
			args: []string{"--input", "level=low"},
			code: 0,
		},
		{
			name:      "--input carries a value options does not allow",
			args:      []string{"--input", "level=middling"},
			code:      2,
			stderrHas: "inc.inputs",
		},
		{
			name:      "--input names an input the spec does not declare",
			args:      []string{"--input", "level=low", "--input", "nosuch=1"},
			code:      2,
			stderrHas: "inc.inputs",
		},
		{
			name:      "--input without an = is a usage error and not a bad configuration",
			args:      []string{"--input", "level"},
			code:      3,
			stderrHas: "an input is passed as KEY=VAL",
		},
		{
			name: "--input KEY:json= carries a sequence",
			args: []string{"--input", "level=low", "--input", `steps:json=["a","b"]`},
			code: 0,
		},
		{
			name: "--input KEY:json= carries a boolean",
			args: []string{"--input", "level=low", "--input", "verbose:json=false"},
			code: 0,
		},
		{
			name: "--input KEY:json= carries a number",
			args: []string{"--input", "level=low", "--input", "count:json=2"},
			code: 0,
		},
		{
			name:      "--input KEY:json= with a value JSON cannot read is a usage error",
			args:      []string{"--input", "level=low", "--input", "steps:json=[a,b]"},
			code:      3,
			stderrHas: "must be JSON",
		},
		{
			name:      "--input KEY:json= carries a value the declared type refuses",
			args:      []string{"--input", "level=low", "--input", `count:json=["a"]`},
			code:      2,
			stderrHas: "inc.inputs",
		},
		{
			name:        "--input KEY:json= that parses to a string is not advised to use :json=",
			args:        []string{"--input", "level=low", "--input", `steps:json="a"`},
			code:        2,
			stderrHas:   "inc.inputs",
			stderrLacks: "steps:json=",
		},
		{
			name:      "--input :json= names no input",
			args:      []string{"--input", ":json=1"},
			code:      3,
			stderrHas: "an input is passed as KEY=VAL",
		},
		{
			name:      "--input KEY=VAL on an array input is answered with the form that works",
			args:      []string{"--input", "level=low", "--input", "steps=[a,b]"},
			code:      2,
			stderrHas: "steps:json=",
		},
		{
			name:      "--input KEY=VAL on an array input is refused even when the string is JSON",
			args:      []string{"--input", "level=low", "--input", `steps=["a","b"]`},
			code:      2,
			stderrHas: "steps:json=",
		},
		{
			name:      "--input-file satisfies the input",
			inputFile: "level: low\n",
			code:      0,
		},
		{
			name:      "--input beats --input-file on the same name",
			args:      []string{"--input", "level=low"},
			inputFile: "level: middling\n",
			code:      0,
		},
		{
			name:      "--input-file carries a number",
			args:      []string{"--input", "level=low"},
			inputFile: "count: 2\n",
			code:      0,
		},
		{
			name:      "--input-file carries a number the type refuses",
			args:      []string{"--input", "level=low"},
			inputFile: "count: two\n",
			code:      2,
			stderrHas: "inc.inputs",
		},
		{
			name:      "--input-file carries a sequence without any suffix",
			args:      []string{"--input", "level=low"},
			inputFile: "steps:\n  - a\n  - b\n",
			code:      0,
		},
		{
			name: "--input coerces a string to the declared number",
			args: []string{"--input", "level=low", "--input", "count=2"},
			code: 0,
		},
		{
			name:      "--input-file that is not there",
			args:      []string{"--input", "level=low", "--input-file", "nosuch.yml"},
			code:      3,
			stderrHas: "cfg.file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			path := filepath.Join(dir, "ci.yml")
			writeFile(t, path, specConfig)

			args := []string{"lint", "-f", path}
			args = append(args, tt.args...)
			if tt.inputFile != "" {
				values := filepath.Join(dir, "values.yml")
				writeFile(t, values, tt.inputFile)
				args = append(args, "-C", dir, "--input-file", "values.yml")
			}

			got := runCLI(t, args)

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			if tt.stderrHas != "" && !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
			}
			if tt.stderrLacks != "" && strings.Contains(got.stderr, tt.stderrLacks) {
				t.Errorf("stderr = %q, want it to say nothing about %q", got.stderr, tt.stderrLacks)
			}
		})
	}
}

func TestLintRefusesInputToAConfigWithoutASpec(t *testing.T) {
	t.Parallel()

	t.Log("expectation from GitLab 18.11.0 source: inputs given to a file without a spec section are an error (tail 236)")

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, "build:\n  script:\n    - make\n")

	control := runCLI(t, []string{"lint", "-f", path})
	if control.code != 0 {
		t.Fatalf("control without --input: exit code = %d, want 0 (stderr: %q)", control.code, control.stderr)
	}

	got := runCLI(t, []string{"lint", "-f", path, "--input", "stage=test"})

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "inc.inputs") {
		t.Errorf("stderr = %q, want it to mention inc.inputs", got.stderr)
	}
}

func TestLintRefusesInputFileToAConfigWithoutASpec(t *testing.T) {
	t.Parallel()

	t.Log("expectation from GitLab 18.11.0 source: inputs given to a file without a spec section are an error (tail 236)")

	dir := testfs.TempDir(t)
	path := filepath.Join(dir, "ci.yml")
	writeFile(t, path, "build:\n  script:\n    - make\n")
	writeFile(t, filepath.Join(dir, "values.yml"), "stage: test\n")

	got := runCLI(t, []string{"lint", "-f", path, "-C", dir, "--input-file", "values.yml"})

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "inc.inputs: --input-file passes") {
		t.Errorf("stderr = %q, want inc.inputs about --input-file", got.stderr)
	}
}

func TestLintRefusesAnInputFileOutsideTheRepository(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	path := filepath.Join(dir, "ci.yml")
	writeFile(t, path, specConfig)

	got := runCLI(t, []string{
		"lint", "-f", path, "-C", dir,
		"--input", "level=low",
		"--input-file", "../outside.yml",
	})

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "cfg.file") {
		t.Errorf("stderr = %q, want it to refuse the path", got.stderr)
	}
}
