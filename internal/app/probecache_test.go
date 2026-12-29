package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

func TestPermsFixedByTheFormAreSeenByTheNextCheck(t *testing.T) {
	t.Parallel()

	if key := check.ResourceKey("fs:perms:/zzz/secrets.enc"); key.Network() {
		t.Fatalf("%s is a network key, so it could be kept", key)
	}
	root := formRepo(t)
	store := filepath.Join(root, ".glci", "secrets.enc")
	loosen := func() error { return os.Chmod(store, 0o644) }
	if runtime.GOOS == "windows" {
		loosen = func() error { return exec.Command("icacls", store, "/grant", "*S-1-1-0:R").Run() }
	}
	if err := loosen(); err != nil {
		t.Skipf("the permissions of the store cannot be widened: %v", err)
	}
	if ok, _, err := config.OwnerOnly(store); err != nil || ok {
		t.Skipf("the platform keeps the store owner-only (OwnerOnly = %v, %v): the case has no premise here", ok, err)
	}
	environ := []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
	perms := func(flags app.CheckFlags) check.Status {
		t.Helper()
		got := runForm(t, root, environ, flags)
		if got.err != nil {
			t.Fatalf("Check = %v", got.err)
		}
		for _, o := range got.res.Checks {
			if o.Spec.ID == check.SecPerms {
				return o.Result.Status
			}
		}
		t.Fatal("no sec.perms in the run")

		return 0
	}

	if got := perms(app.CheckFlags{Prompt: true}); got != check.StatusWarn {
		t.Fatalf("sec.perms before the fix = %s, want warn", got)
	}
	if got := perms(app.CheckFlags{Prompt: true, RestrictStore: true}); got != check.StatusPass {
		t.Errorf("sec.perms after the form restricted the store = %s, want pass", got)
	}
	if data, err := os.ReadFile(filepath.Join(root, ".glci", "state.json")); err == nil && strings.Contains(string(data), "fs:") {
		t.Errorf("state.json keeps a local resource:\n%s", data)
	}
}

func TestCheckRecheckLeavesTheIncludeCacheAlone(t *testing.T) {
	t.Parallel()

	api := serveProjectInstance(t)
	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml":   projectCI,
		".glci/config.yml": "gitlab:\n  url: " + api.URL + "\n",
	})
	asked := func(flags app.CheckFlags, refresh bool) int {
		t.Helper()
		before, _ := api.seen()
		res, err := app.Check(t.Context(), app.LintOptions{
			File:            ".gitlab-ci.yml",
			Root:            root,
			ProfileInput:    app.ProfileInput{Profile: "default"},
			Environ:         runtimeEnviron(nil),
			GitLabVersion:   pinnedVersion,
			NoGit:           true,
			RefreshIncludes: refresh,
		}, flags, nil, emitter(&recorder{}))
		if err != nil || res.Failed() {
			t.Fatalf("Check = %v, diagnostics %v", err, res.Diags.Error())
		}

		after, _ := api.seen()

		return countURIs(after[len(before):], "/repository/files/")
	}

	if n := asked(app.CheckFlags{}, false); n == 0 {
		t.Fatal("control: the first check fetched no include")
	}
	if n := asked(app.CheckFlags{Recheck: true}, false); n != 0 {
		t.Errorf("check --recheck fetched the include %d times, want the cached copy", n)
	}
	if n := asked(app.CheckFlags{}, true); n == 0 {
		t.Error("control: --refresh-includes fetched nothing, so the cache is not what was proven")
	}
}
