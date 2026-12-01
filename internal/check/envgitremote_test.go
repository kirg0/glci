package check_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
)

func TestEnvGitRemoteNamesNoProjectWhenTheDerivedPathCarriesACredential(t *testing.T) {
	t.Parallel()

	const token = "zzz-tok"
	tests := []struct {
		name   string
		remote string
		status check.Status
		detail string
		why    string
	}{
		{
			name: "control, a clean scp remote", remote: "git@example.invalid:group/project.git",
			status: check.StatusPass, detail: "origin names the project group/project",
			why: "the effect below is the predicate's, not a broken fixture",
		},
		{
			name: "control, a token in the userinfo of an https remote", remote: "https://zzz-user:" + token + "@example.invalid/group/project.git",
			status: check.StatusPass, detail: "origin names the project group/project",
			why: "userinfo is not part of the derived path",
		},
		{
			name: "token written into the path", remote: "https://example.invalid/oauth2:" + token + "@example.invalid/group/project.git",
			status: check.StatusFail, detail: "the URL of origin names no project, so CI_PROJECT_PATH cannot be derived from it",
			why: "docs/tails.md 146: a derived path holding @ or : is no project path",
		},
		{
			name: "colon in the path of an scp remote", remote: "example.invalid:group/pro:" + token + "ject.git",
			status: check.StatusFail, detail: "the URL of origin names no project, so CI_PROJECT_PATH cannot be derived from it",
			why: "docs/tails.md 146: a derived path holding @ or : is no project path",
		},
		{
			name: "at sign in the path of an scp remote", remote: "example.invalid:group/project@" + token + ".git",
			status: check.StatusFail, detail: "the URL of origin names no project, so CI_PROJECT_PATH cannot be derived from it",
			why: "docs/tails.md 146: a derived path holding @ or : is no project path",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			git := newFakeGit(map[string]gitReply{"remote": {Out: tt.remote + "\n"}})

			got := envRun(t, check.EnvOptions{Root: testRoot, Git: git})[check.EnvGitRemote]

			if got.Status != tt.status {
				t.Errorf("status = %s, want %s (%s)", got.Status, tt.status, tt.why)
			}
			if got.Detail != tt.detail {
				t.Errorf("detail = %q, want %q (%s)", got.Detail, tt.detail, tt.why)
			}
			if tt.status == check.StatusFail && strings.Contains(got.Detail+got.Long, token) {
				t.Errorf("detail %q and long %q hold the token", got.Detail, got.Long)
			}
		})
	}
}
