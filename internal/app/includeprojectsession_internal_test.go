package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/secrets"
)

func TestOneIncludeSessionServesEveryProfileOfARun(t *testing.T) {
	t.Parallel()

	skipWithoutRealGit(t)
	g := serveGitLab(t, healthy().handler())
	root := storeWithToken(t, "ZZZ_TOKEN", zzzToken)
	files := map[string]string{
		".gitlab-ci.yml": "include:\n  - local: $WHICH\nzzz_root:\n  script: [echo zzz]\n",
		"wrap.yml":       "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n",
		"plain.yml":      "zzz_plain:\n  script: [echo zzz]\n",
		".glci/config.yml": "gitlab:\n  url: " + g.URL + "\n  token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n" +
			"profiles:\n" +
			"  wrapped:\n    source: push\n    ref: main\n    variables:\n      WHICH: wrap.yml\n" +
			"  plain:\n    source: push\n    ref: dev\n    variables:\n      WHICH: plain.yml\n" +
			"  again:\n    source: push\n    ref: main\n    variables:\n      WHICH: wrap.yml\n",
		".glci/local.yml": "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n",
	}
	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	nothing := filepath.Join(root, "no-such-gitconfig")
	for _, args := range [][]string{{"init", "--initial-branch=main"}, {"add", "--", ".gitlab-ci.yml"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	var opened atomic.Int32
	session := newIncludeSession(&secretSource{password: func(string, *secrets.File) (check.SecretsState, error) {
		opened.Add(1)

		return check.SecretsState{StorePresent: true, Password: []byte("zzz-master")}, nil
	}})
	t.Cleanup(session.wipe)
	opts := LintOptions{File: ".gitlab-ci.yml", Root: root, Environ: []string{}, GitLabVersion: "17.11.0", session: session}
	profiles := []ProfileInput{{Profile: "wrapped"}, {Profile: "plain"}, {Profile: "again"}}

	got, err := ResolveProfiles(context.Background(), "lint", opts, profiles, fixedEmitter())

	if err != nil {
		t.Fatalf("ResolveProfiles = %v", err)
	}
	if got.Invariant || got.Resolves != 3 {
		t.Fatalf("Invariant = %v, Resolves = %d; the fixture must read a variable the profiles tell apart and be resolved once per profile", got.Invariant, got.Resolves)
	}
	if n := opened.Load(); n != 1 {
		t.Errorf("the store was opened %d times, want 1", n)
	}
	if n := g.count(selfPath); n != 1 {
		t.Errorf("the scopes were asked %d times in a run of three profiles, want 1", n)
	}
	if n := g.count("/api/v4/projects/g%2Fp/repository/commits/main"); n != 1 {
		t.Errorf("the commit was asked %d times, want 1 for the one project and ref", n)
	}
	var flags []bool
	for _, p := range got.Profiles {
		flags = append(flags, ResolveReportOf(p.Result).ProjectIncluded)
	}
	if diff := cmp.Diff([]bool{true, false, true}, flags); diff != "" {
		t.Errorf("ProjectIncluded per profile (-want +got):\n%s", diff)
	}
	for i, p := range got.Profiles {
		if p.Result.Diags.Len() != 0 {
			t.Errorf("profile %d: diagnostics = %v, want none", i, p.Result.Diags)
		}
	}
}
