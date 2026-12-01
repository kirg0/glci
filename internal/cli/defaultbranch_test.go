package cli_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

// Not parallel: GITLAB_CI is cleared, or a CI_DEFAULT_BRANCH of the host would name the branch first
func TestCheckTakesTheDefaultBranchFromLocalYml(t *testing.T) {
	t.Setenv("GITLAB_CI", "")

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}

	cases := []struct {
		name   string
		local  string
		status string
		detail string
	}{
		{name: "control without local.yml", status: "fail", detail: "no-default-branch"},
		{name: "default_branch of local.yml", local: "default_branch: develop\n", status: "pass", detail: "origin/develop"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": treeConfig, ".gitignore": ".glci/*\n"})
			gitInit(t, dir)
			gitRun(t, dir, "add", "--", ".gitlab-ci.yml", ".gitignore")
			gitRun(t, dir, "commit", "--quiet", "-m", "the configuration")
			gitRun(t, dir, "remote", "add", "origin", "https://example.invalid/g/p.git")
			gitRun(t, dir, "update-ref", "refs/remotes/origin/develop", "HEAD")
			if tc.local != "" {
				writeTree(t, dir, map[string]string{".glci/local.yml": tc.local})
			}

			got := runCLI(t, []string{"check", "-C", dir, "--source", "push", "--ref", "main", "--output", "json"})
			c, ok := checksByID(t, streamedChecks(t, got.stdout))["env.git.shallow"]
			if !ok {
				t.Fatalf("no check_result for env.git.shallow (exit %d)\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			if c.Status != tc.status || !strings.Contains(c.Detail, tc.detail) {
				t.Errorf("env.git.shallow = %s (%q), want %s holding %q", c.Status, c.Detail, tc.status, tc.detail)
			}
		})
	}
}
