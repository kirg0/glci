package cli_test

import (
	"slices"
	"testing"
)

func TestLintRefusesAComponentOfAnotherHostWithExitCode2(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{
		".gitlab-ci.yml":   "include:\n  - component: other.zzz.example/grp/proj/comp@1.0.0\nzzz_root:\n  script: [echo zzz]\n",
		".glci/config.yml": "gitlab:\n  url: https://gitlab.zzz.example\n",
	})

	got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--output", "json"})

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if codes := eventCodes(t, got.stdout); !slices.Contains(codes, "error:inc.component") {
		t.Errorf("events = %v, want error:inc.component among them", codes)
	}
}
