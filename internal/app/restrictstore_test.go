package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
)

func TestCheckRestrictFailureIsAWarningAndChangesNoCode(t *testing.T) {
	t.Parallel()

	root := formRepo(t)
	store := filepath.Join(root, ".glci", "secrets.enc")
	target := store + ".real"
	if err := os.Rename(store, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, store); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	environ := []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
	control := runForm(t, root, environ, app.CheckFlags{Prompt: true})
	got := runForm(t, root, environ, app.CheckFlags{Prompt: true, RestrictStore: true})
	if control.err != nil || got.err != nil {
		t.Fatalf("Check = %v, control %v", got.err, control.err)
	}

	const prefix = restrictPrefix
	if w := control.warningsOf("sec.perms"); len(w) != 0 {
		t.Errorf("control: warnings without the action = %v", w)
	}
	warnings := got.warningsOf("sec.perms")
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], prefix) || len(warnings[0]) == len(prefix) || strings.Contains(warnings[0], "\n") {
		t.Errorf("why: ADR-0459 D2: a failure is one warning of one line under sec.perms\nwarnings = %q", warnings)
	}
	statuses := func(r formRun) map[check.ID]check.Status {
		out := map[check.ID]check.Status{}
		for _, o := range r.res.Checks {
			out[o.Spec.ID] = o.Result.Status
		}

		return out
	}
	if diff := cmp.Diff(statuses(control), statuses(got)); diff != "" {
		t.Errorf("why: ADR-0459 D2: no status moves, so no exit code\n(-control +got):\n%s", diff)
	}
}

const restrictPrefix = "permissions of .glci/secrets.enc are not changed: "

func fixtureWarnings(t *testing.T, root string, flags app.CheckFlags) (sections, warnings int) {
	t.Helper()

	opts := app.LintOptions{
		Root: root, NoGit: true, GitLabVersion: pinnedVersion,
		Environ:      runtimeEnviron([]string{"GLCI_MASTER_PASSWORD=" + ssMaster}),
		ProfileInput: app.ProfileInput{Source: "push", Ref: "main"},
	}
	rec := &recorder{}
	suite := app.CheckFixtures(context.Background(), opts, flags, []string{"fx/a.yml", "fx/b.yml"}, nil, emitter(rec))
	if suite.Err != nil {
		t.Fatalf("CheckFixtures = %v", suite.Err)
	}
	for _, ev := range rec.got {
		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("marshalling %s: %v", ev.Type, err)
		}
		warnings += strings.Count(string(data), restrictPrefix)
	}

	return len(suite.Sections), warnings
}

func restrictFixtureRepo(t *testing.T) string {
	t.Helper()

	root := formRepo(t)
	for _, name := range []string{"fx/a.yml", "fx/b.yml"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("build:\n  script: echo zzz\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestCheckRestrictFailureOfAFixtureRunIsOneWarning(t *testing.T) {
	t.Parallel()

	root := restrictFixtureRepo(t)
	store := filepath.Join(root, ".glci", "secrets.enc")
	if err := os.Rename(store, store+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store+".real", store); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	sections, warnings := fixtureWarnings(t, root, app.CheckFlags{Prompt: true, RestrictStore: true})

	if sections != 2 || warnings != 1 {
		t.Errorf("why: ADR-0459: the store is restricted once per run of check\n%d sections, %d warnings, want 2 and 1", sections, warnings)
	}
}

func TestCheckRestrictIsSilentWithoutAStore(t *testing.T) {
	t.Parallel()

	root := restrictFixtureRepo(t)
	if err := os.Remove(filepath.Join(root, ".glci", "secrets.enc")); err != nil {
		t.Fatal(err)
	}

	if sections, warnings := fixtureWarnings(t, root, app.CheckFlags{Prompt: true, RestrictStore: true}); sections != 2 || warnings != 0 {
		t.Errorf("why: ADR-0459: a store removed after Apply is nothing to report\n%d sections, %d warnings, want 2 and 0", sections, warnings)
	}
	got := runForm(t, root, nil, app.CheckFlags{Prompt: true, RestrictStore: true})
	if got.err != nil {
		t.Fatalf("Check = %v", got.err)
	}
	if w := got.warningsOf("sec.perms"); len(w) != 0 {
		t.Errorf("why: ADR-0459: a store removed after Apply is nothing to report\nwarnings = %q", w)
	}
}
