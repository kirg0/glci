package cli_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const streamMarker = `"schema":"glci.v1"`

var eventName = regexp.MustCompile(`^\{"schema":"[^"]*","event":"([^"]*)"`)

func TestJSONFileCarriesTheStreamBesidePlainOutput(t *testing.T) {
	t.Parallel()

	for _, row := range loadStreamCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := writeStreamFixture(t, row)
			file := filepath.Join(testfs.TempDir(t), "r.json")
			plain := withOutput(t, row.Args, "plain")

			control := runCLI(t, append(slices.Clone(plain), "-C", root))
			got := runCLI(t, append(slices.Clone(plain), "--json", file, "-C", root))
			asJSON := runCLI(t, append(slices.Clone(row.Args), "-C", root))

			if got.code != *row.Code || control.code != *row.Code {
				t.Errorf("exit code with --json = %d, without = %d, want %d\nthe row is for: %s", got.code, control.code, *row.Code, row.Why)
			}
			if diff := cmp.Diff(control.stdout, got.stdout); diff != "" {
				t.Errorf("--json changed stdout (-without +with):\n%s", diff)
			}
			if diff := cmp.Diff(control.stderr, got.stderr); diff != "" {
				t.Errorf("--json changed stderr (-without +with):\n%s", diff)
			}

			written := readStreamFile(t, file)
			if !strings.Contains(written, streamMarker) {
				t.Fatalf("the file holds no %s, so its absence elsewhere proves nothing:\n%s", streamMarker, written)
			}
			for name, out := range map[string]string{"stdout": got.stdout, "stderr": got.stderr} {
				if strings.Contains(out, streamMarker) {
					t.Errorf("%s under --output plain carries the stream; it stays for the human (SPEC §16.1):\n%s", name, out)
				}
			}

			want := normaliseGoldenStream(t, pickStream(t, row, asJSON), root)
			if diff := cmp.Diff(want, normaliseGoldenStream(t, written, root)); diff != "" {
				t.Errorf("the file under --output plain (-the stream of --output json +file):\n%s\nthe row is for: %s", diff, row.Why)
			}
		})
	}
}

func TestJSONFileIsTheStreamByteForByte(t *testing.T) {
	t.Parallel()

	for _, row := range loadStreamCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := writeStreamFixture(t, row)
			file := filepath.Join(testfs.TempDir(t), "r.json")

			got := runCLI(t, append(slices.Clone(row.Args), "--json", file, "-C", root))
			if got.code != *row.Code {
				t.Errorf("exit code = %d, want %d\nthe row is for: %s", got.code, *row.Code, row.Why)
			}

			stream := pickStream(t, row, got)
			written := readStreamFile(t, file)
			if diff := cmp.Diff(stream, written); diff != "" {
				t.Errorf("the file is not the %s stream byte for byte (-%s +file):\n%s", row.Stream, row.Stream, diff)
			}

			golden, err := os.ReadFile(filepath.Join(streamGoldenDir, row.Name+".ndjson"))
			if err != nil {
				t.Fatalf("reading the golden: %v", err)
			}
			if diff := cmp.Diff(string(golden), normaliseGoldenStream(t, written, root)); diff != "" {
				t.Errorf("--json changed the stream (-golden +file):\n%s\nthe row is for: %s", diff, row.Why)
			}
		})
	}
}

func TestJSONFileIsOverwritten(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), okConfig)
	file := filepath.Join(testfs.TempDir(t), "r.json")
	args := []string{"lint", "--no-git", "--output", "plain", "--json", file, "-C", root}

	if got := runCLI(t, args); got.code != 0 {
		t.Fatalf("first run: exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
	}
	previous := readStreamFile(t, file)

	stale := previous + previous + strings.Repeat("not an event\n", 8<<10)
	writeFile(t, file, stale)

	if got := runCLI(t, args); got.code != 0 {
		t.Fatalf("second run: exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
	}
	written := readStreamFile(t, file)

	var names []string
	for i, line := range strings.Split(strings.TrimSuffix(written, "\n"), "\n") {
		m := eventName.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("line %d is no event; the file kept what was there before:\n%.400s", i+1, line)
		}
		names = append(names, m[1])
	}
	if names[0] != "run_started" || names[len(names)-1] != "pipeline_finished" {
		t.Errorf("events = %v, want run_started first and pipeline_finished last", names)
	}
	for _, name := range []string{"run_started", "pipeline_finished"} {
		if n := countOf(names, name); n != 1 {
			t.Errorf("the file holds %d %s, want 1: a rerun overwrites, it does not append (SPEC §16.1)", n, name)
		}
	}
	if diff := cmp.Diff(normaliseGoldenStream(t, previous, root), normaliseGoldenStream(t, written, root)); diff != "" {
		t.Errorf("the rerun on the same input (-first run +rerun):\n%s", diff)
	}
}

func TestJSONFileThatCannotBeOpenedRefusesTheRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		why  string
	}{
		{name: "lint plain", args: []string{"lint", "--no-git", "--output", "plain"}, why: "stdout of lint stays for the human"},
		{name: "lint json", args: []string{"lint", "--no-git", "--output", "json"}, why: "the stdout stream does not start before the file opens"},
		{name: "list plain", args: []string{"list", "--no-git", "--source", "push", "--ref", "main", "--output", "plain"}, why: "list honours --json as lint does"},
		{name: "dump json", args: []string{"dump", "--form", "merged", "--no-git", "--output", "json"}, why: "the stderr stream of dump does not start, and no document is printed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), okConfig)
			outside := testfs.TempDir(t)
			// Forward slashes: %q and "%s" print the path the same way
			file := filepath.ToSlash(outside) + "/missing/r.json"

			got := runCLI(t, append(slices.Clone(tt.args), "--json", file, "-C", root))

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3\nthe row is for: %s", got.code, tt.why)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing: no event goes out before the file opens\nthe row is for: %s", got.stdout, tt.why)
			}
			prefix := `glci: cannot write the event stream to "` + file + `": `
			reason, found := strings.CutPrefix(got.stderr, prefix)
			if !found {
				t.Fatalf("stderr = %q, want it to open with %q\nthe row is for: %s", got.stderr, prefix, tt.why)
			}
			if body, ok := strings.CutSuffix(reason, "\n"); !ok || body == "" || strings.Contains(body, "\n") {
				t.Errorf("stderr after the prefix = %q, want the reason on the one line it opens", reason)
			}
			if _, err := os.Stat(filepath.Join(outside, "missing")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the missing directory: stat = %v, want it still missing; --json does not create directories", err)
			}
		})
	}
}

func TestJSONFileEmptyPathIsOff(t *testing.T) {
	t.Parallel()

	for _, output := range []string{"plain", "json"} {
		t.Run(output, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), okConfig)
			args := []string{"lint", "--no-git", "--output", output, "-C", root}

			control := runCLI(t, args)
			if control.code != 0 {
				t.Fatalf("control run: exit code = %d, want 0 (stderr %q)", control.code, control.stderr)
			}
			got := runCLI(t, append(slices.Clone(args), "--json="))

			if got.code != control.code {
				t.Errorf("exit code with --json= is %d, without %d; an empty path is no file to open", got.code, control.code)
			}
			if output == "plain" {
				if diff := cmp.Diff(control.stdout, got.stdout); diff != "" {
					t.Errorf("stdout (-without +with --json=):\n%s", diff)
				}
			} else if diff := cmp.Diff(normaliseGoldenStream(t, control.stdout, root), normaliseGoldenStream(t, got.stdout, root)); diff != "" {
				t.Errorf("stream (-without +with --json=):\n%s", diff)
			}
			if diff := cmp.Diff(control.stderr, got.stderr); diff != "" {
				t.Errorf("stderr (-without +with --json=):\n%s", diff)
			}
		})
	}
}

func TestJSONFileRelativePathIsFromTheProcessDirectory(t *testing.T) {
	cwd := testfs.TempDir(t)
	t.Chdir(cwd)
	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), okConfig)

	got := runCLI(t, []string{"lint", "--no-git", "--output", "plain", "--json", "r.json", "-C", root})
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
	}

	written := readStreamFile(t, filepath.Join(cwd, "r.json"))
	if m := eventName.FindStringSubmatch(written); m == nil || m[1] != "run_started" {
		t.Errorf("the file in the process directory does not open with run_started:\n%.400s", written)
	}
	if _, err := os.Stat(filepath.Join(root, "r.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("r.json under -C: stat = %v, want no file; -C moves the repository, not the path of --json", err)
	}
}

func writeStreamFixture(t *testing.T, row streamCase) string {
	t.Helper()

	root := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(row.Src), 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}

	return root
}

func withOutput(t *testing.T, args []string, output string) []string {
	t.Helper()

	out := slices.Clone(args)
	i := slices.Index(out, "--output")
	if i < 0 || i+1 >= len(out) || out[i+1] != "json" {
		t.Fatalf("args %v hold no --output json to replace", args)
	}
	out[i+1] = output

	return out
}

func pickStream(t *testing.T, row streamCase, got cliRun) string {
	t.Helper()

	switch row.Stream {
	case "stdout":
		return got.stdout
	case "stderr":
		return got.stderr
	default:
		t.Fatalf("stream = %q, want stdout or stderr", row.Stream)

		return ""
	}
}

func readStreamFile(t *testing.T, path string) string {
	t.Helper()

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the --json file: %v", err)
	}

	return string(src)
}

func countOf(names []string, name string) int {
	n := 0
	for _, got := range names {
		if got == name {
			n++
		}
	}

	return n
}
