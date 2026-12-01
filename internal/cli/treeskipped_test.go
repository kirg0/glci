package cli_test

import (
	"strings"
	"testing"
)

func TestTreeTextMarksAPipelineWithSkippedIncludes(t *testing.T) {
	t.Parallel()

	const (
		first  = "https://zzz.example/ci/a.yml"
		second = "https://zzz.example/ci/b.yml"
		note   = "incomplete pipeline: the jobs of these includes are missing\n"
	)
	one := "include:\n  - remote: " + first + "\n" + treeConfig
	two := "include:\n  - remote: " + first + "\n  - remote: " + second + "\n" + treeConfig
	skip := func(match, reason string) string {
		return "  - match: " + match + "\n    strategy: skip\n    reason: " + reason + "\n"
	}
	tests := []struct {
		name   string
		why    string
		ci     string
		config string
		want   string
	}{
		{
			name: "one include skipped", why: "ADR-0349 D8: a skipped include leaves the tree incomplete", ci: one,
			config: "includes:\n" + skip(first, "zzz one"),
			want:   note + `  remote file "` + first + `" is skipped by strategy skip: zzz one` + "\n",
		},
		{
			name: "two includes skipped", why: "one line per include, in the order of the file", ci: two,
			config: "includes:\n" + skip(first, "zzz one") + skip(second, "zzz two"),
			want: note + `  remote file "` + first + `" is skipped by strategy skip: zzz one` + "\n" +
				`  remote file "` + second + `" is skipped by strategy skip: zzz two` + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tt.ci, ".glci/config.yml": tt.config})

			got := runCLI(t, treeArgs(dir, "--output", "plain", "--no-color"))

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			if want := treeLetters + "\n" + tt.want + "\n" + "Configuration\n"; !strings.HasPrefix(got.stdout, want) {
				t.Errorf("stdout does not open with the tree, the note and the checklist (%s)\nwant prefix:\n%s\ngot:\n%s", tt.why, want, got.stdout)
			}
		})
	}
}

func TestTreeTextHasNoNoteWithoutASkippedInclude(t *testing.T) {
	t.Parallel()

	const remote = "https://zzz.example/ci/a.yml"
	ci := "include:\n  - remote: " + remote + "\n" + treeConfig
	tests := []struct {
		name  string
		files map[string]string
	}{
		{"no include", map[string]string{".gitlab-ci.yml": treeConfig}},
		{"a skip rule that matches no include", map[string]string{
			".gitlab-ci.yml": "include:\n  - local: a.yml\n" + treeConfig, "a.yml": "zzz_local:\n  script: [echo zzz]\n",
			".glci/config.yml": "includes:\n  - match: " + remote + "\n    strategy: skip\n",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, treeArgs(treeDir(t, tt.files), "--output", "plain", "--no-color"))

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			if strings.Contains(got.stdout, "incomplete pipeline") {
				t.Errorf("stdout holds the note, want none:\n%s", got.stdout)
			}
		})
	}

	control := treeDir(t, map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": "includes:\n  - match: " + remote + "\n    strategy: skip\n"})
	if got := runCLI(t, treeArgs(control, "--output", "plain", "--no-color")); !strings.Contains(got.stdout, "incomplete pipeline") {
		t.Errorf("control: the same rule over a remote include left no note:\n%s", got.stdout)
	}
}
