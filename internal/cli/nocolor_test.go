package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

func TestNoColorIsHonoured(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"lint", "dump", "list"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, okConfig)

			plain := runCLI(t, []string{command, "-f", path})
			got := runCLI(t, []string{command, "-f", path, "--no-color"})

			if got.code != 0 {
				t.Errorf("exit code = %d, want 0; --no-color is implemented (SPEC §8.5), stderr = %q", got.code, got.stderr)
			}
			if strings.Contains(got.stderr, "not implemented") {
				t.Errorf("stderr = %q, want no refusal of --no-color", got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("stdout with --no-color differs from the run without it, and no check reaches %s yet (-without +with):\n%s", command, diff)
			}
		})
	}
}

func TestJSONOutputIgnoresNoColor(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, okConfig)

	without := runCLI(t, []string{"lint", "-f", path, "--output", "json"})
	with := runCLI(t, []string{"lint", "-f", path, "--output", "json", "--no-color"})

	if without.code != 0 || with.code != 0 {
		t.Fatalf("exit codes = %d without, %d with --no-color, want 0 for both; stderr = %q, %q", without.code, with.code, without.stderr, with.stderr)
	}
	if without.stdout == "" {
		t.Fatal("the JSON run printed nothing; an equal empty stream proves nothing")
	}
	if diff := cmp.Diff(normaliseStream(without.stdout, path), normaliseStream(with.stdout, path)); diff != "" {
		t.Errorf("the JSON stream depends on --no-color (-without +with):\n%s", diff)
	}
}

func normaliseStream(stream, path string) []string {
	lines := strings.Split(strings.TrimSuffix(stream, "\n"), "\n")
	for i, line := range lines {
		lines[i] = normalise(line, path)
	}

	return lines
}
