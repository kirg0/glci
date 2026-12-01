package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
)

func TestNoCacheAndNoArtifactsAreRefusedByCommandsThatRunNoJob(t *testing.T) {
	t.Parallel()

	seen := 0
	for _, spec := range cli.Commands() {
		if !spec.Implemented || spec.Name == "check" || spec.Name == "run" {
			continue
		}
		seen++
		for _, flag := range []string{"no-cache", "no-artifacts"} {
			t.Run(spec.Name+"/"+flag, func(t *testing.T) {
				t.Parallel()

				checkAllowed(t, spec.Name, 3)
				dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
				args := append(strings.Fields(spec.Name), "-C", dir, "--no-git", "--"+flag)
				for range spec.ExactArgs {
					args = append(args, "build")
				}
				want := "glci: flag --" + flag + " is not implemented in this release\n"
				got := runCLI(t, args)
				if got.code != 3 || got.stderr != want || got.stdout != "" {
					t.Errorf("%v: code %d, stderr %q, stdout %q; want 3, %q and nothing on stdout", args, got.code, got.stderr, got.stdout, want)
				}
			})
		}
	}
	if seen == 0 {
		t.Fatal("cli.Commands() holds no implemented command besides check and run; the gate checked nothing")
	}
}

func TestNoCacheAndNoArtifactsAreReadByRunAndCheck(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": runSelectConfig})
	for _, flag := range []string{"--no-cache", "--no-artifacts"} {
		t.Run("run "+flag, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, runArgs(dir, "--stage", "test", flag))
			if got.code != 0 || got.stderr != "" {
				t.Errorf("code %d, stderr %q, want 0 and nothing", got.code, got.stderr)
			}
		})
		t.Run("check "+flag, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, checkArgs(dir, flag))
			if got.code == 3 || strings.Contains(got.stderr, "not implemented") {
				t.Errorf("code %d, stderr %q: check reads the flag", got.code, got.stderr)
			}
		})
	}
}

func TestCheckNoCacheAndNoArtifactsSkipTheirChecks(t *testing.T) {
	t.Parallel()

	const ci = "pack:\n  script: [make]\n  cache:\n    key: zzz-k\n    paths: [out/]\n  artifacts:\n    paths: [out/big.bin]\n"
	files := map[string]string{".gitlab-ci.yml": ci, "out/big.bin": "zzz"}
	tests := []struct {
		name  string
		flags []string
		want  map[string]string
		why   string
	}{
		{
			name: "without flags",
			want: map[string]string{
				"cache.writable": "pass",
				"art.size":       "pass",
				"art.paths":      "pass",
			},
			why: "control: both checks run on the same fixture",
		},
		{
			name:  "no-cache",
			flags: []string{"--no-cache"},
			want: map[string]string{
				"cache.writable": "skip/not_applicable|cache is disabled by --no-cache",
				"art.size":       "pass",
				"art.paths":      "pass",
			},
			why: "ADR-0337 D5: only the cache check is skipped",
		},
		{
			name:  "no-artifacts",
			flags: []string{"--no-artifacts"},
			want: map[string]string{
				"cache.writable": "pass",
				"art.size":       "skip/not_applicable|artifacts are disabled by --no-artifacts",
				"art.paths":      "pass",
			},
			why: "ADR-0337 D5: art.paths is a config check and does not change",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, files)
			got := runCLI(t, checkArgs(dir, slices.Concat([]string{"--output", "json"}, tc.flags)...))
			rows := checksByID(t, streamedChecks(t, got.stdout))
			for id, want := range tc.want {
				row, ok := rows[id]
				if !ok {
					t.Errorf("no %s in the stream (%s)", id, tc.why)

					continue
				}
				verdict, detail, hasDetail := strings.Cut(want, "|")
				if row.verdict() != verdict {
					t.Errorf("%s = %s %q, want %s (%s)", id, row.verdict(), row.Detail, verdict, tc.why)
				}
				if hasDetail && row.Detail != detail {
					t.Errorf("%s detail = %q, want %q (%s)", id, row.Detail, detail, tc.why)
				}
			}
		})
	}
}
