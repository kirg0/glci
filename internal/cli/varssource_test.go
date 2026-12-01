package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

func TestVarsSaysWhenTheSourceIsNotMeasured(t *testing.T) {
	t.Parallel()

	const marker = "is not measured for source"
	tests := []struct {
		name   string
		source string
		code   int
		note   string
		stderr string
		why    string
	}{
		{
			name:   "a source of the enum with no matrix",
			source: "container_registry_push",
			note: `the presence of predefined variables is not measured for source "container_registry_push": ` +
				`the push column of SPEC §11.4 stands in, so which of them are defined is approximate`,
			why: "SPEC §11.4: a source with no matrix in testdata/presence is marked as imprecise; ADR-0182 D2 accepts every value of the enum",
		},
		{
			name:   "trigger on a branch",
			source: "trigger",
			why:    "testdata/presence/trigger.json is taken on a branch, so the source is measured there",
		},
		{
			name:   "an unknown source",
			source: "bogus",
			code:   3,
			stderr: `glci: invalid value "bogus" for --source: one of push, web, `,
			why:    "ADR-0182 D2: a value outside SPEC §7.2 is a usage error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": "build:\n  script: [make]\n"})
			got := runCLI(t, []string{"vars", "-C", dir, "--no-git", "--source", tt.source, "--ref", "main"})

			if got.code != tt.code {
				t.Fatalf("exit code = %d, want %d (stderr: %q)\nwhy: %s", got.code, tt.code, got.stderr, tt.why)
			}
			if tt.stderr != "" && !strings.HasPrefix(got.stderr, tt.stderr) {
				t.Errorf("stderr = %q, want it to start with %q\nwhy: %s", got.stderr, tt.stderr, tt.why)
			}
			if tt.code != 0 {
				if strings.Contains(got.stdout, "CI_PIPELINE_SOURCE") {
					t.Errorf("stdout lists variables under a refused --source:\n%s", got.stdout)
				}

				return
			}

			if tt.note != "" && !strings.Contains(tt.note, marker) {
				t.Fatalf("the expected note %q does not carry the marker %q the silent rows look for", tt.note, marker)
			}
			all := got.stdout + got.stderr
			notes := strings.Count(all, marker)
			switch {
			case tt.note == "" && notes != 0:
				t.Errorf("output carries %q %d times, want none\nwhy: %s\nstdout:\n%s\nstderr:\n%s",
					marker, notes, tt.why, got.stdout, got.stderr)
			case tt.note != "" && (notes != 1 || !strings.Contains(all, tt.note)):
				t.Errorf("output carries %q %d times, want once, as %q\nwhy: %s\nstdout:\n%s\nstderr:\n%s",
					marker, notes, tt.note, tt.why, got.stdout, got.stderr)
			}
			var listed []string
			for line := range strings.Lines(got.stdout) {
				if fields := tableColumns.Split(strings.TrimRight(line, "\n"), -1); fields[0] == "CI_PIPELINE_SOURCE" {
					listed = fields[:min(2, len(fields))]
				}
			}
			if want := []string{"CI_PIPELINE_SOURCE", tt.source}; !slices.Equal(listed, want) {
				t.Errorf("stdout lists %q, want %q:\n%s", listed, want, got.stdout)
			}
		})
	}
}
