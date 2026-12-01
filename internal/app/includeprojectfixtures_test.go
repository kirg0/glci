package app_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
)

func TestCheckFixturesShareOneTokenReadAndOneCommitLookup(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the allowlist is read only when git says local.yml is untracked, and the case is obligatory in the Linux job of CI", err)
	}
	api := serveProjectInstance(t)
	root := ssScratch(t)
	const fixture = "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\nzzz_root:\n  script: [echo zzz]\n"
	files := map[string]string{
		"fx/a.yml":         fixture,
		"fx/b.yml":         fixture,
		".glci/config.yml": "gitlab:\n  url: " + api.URL + "\n  token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
		".glci/local.yml":  "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n",
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_TOKEN", value: projectTokenValue})
	initGitRepo(t, root)
	if out, err := gitIn(t, root, "add", "--", "fx/a.yml", "fx/b.yml"); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	opts := app.LintOptions{
		Root:          root,
		Environ:       runtimeEnviron([]string{"GLCI_MASTER_PASSWORD=" + ssMaster}),
		GitLabVersion: pinnedVersion,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main"},
	}

	suite := app.CheckFixtures(context.Background(), opts, app.CheckFlags{NonInteractive: true}, []string{"fx/a.yml", "fx/b.yml"}, nil, events.NewEmitter(nil, nil))

	if len(suite.Sections) != 2 {
		t.Fatalf("sections = %d (diags %v, err %v), want 2", len(suite.Sections), suite.Diags, suite.Err)
	}
	for _, sec := range suite.Sections {
		var found bool
		for _, o := range sec.Checks {
			if o.Spec.ID == check.IncProject {
				found = true
				if o.Result.Status != check.StatusPass {
					t.Errorf("%s: inc.project = %v (%q), want pass", sec.Fixture, o.Result.Status, o.Result.Detail)
				}
			}
		}
		if !found {
			t.Errorf("%s: no outcome for inc.project among %d", sec.Fixture, len(sec.Checks))
		}
	}
	paths, tokens := api.seen()
	counts := map[string]int{}
	for _, p := range paths {
		switch {
		case strings.HasSuffix(p, "/personal_access_tokens/self"):
			counts["self"]++
		case strings.Contains(p, "/repository/commits/"):
			counts["commits"]++
		}
	}
	if counts["self"] != 1 || counts["commits"] != 1 {
		t.Errorf("requests per kind = %v over two fixtures, want one scopes request and one commit lookup (all: %v)", counts, paths)
	}
	for i, token := range tokens {
		if token != projectTokenValue {
			t.Errorf("request %s carried Private-Token %q, want the secret of the store", paths[i], token)
		}
	}
}
