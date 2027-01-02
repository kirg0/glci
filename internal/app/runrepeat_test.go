package app_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

func TestRunTwiceWithTheSameArguments(t *testing.T) {
	t.Parallel()

	const password = "zzz-master-password"
	rig := newSSRig(t).withPassword(password)
	value := filepath.Join(rig.root, "zzz-value")
	if err := os.WriteFile(value, []byte("zzz-secret-value"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rig.store().Set("ZZZ_TOKEN", value); err != nil {
		t.Fatalf("creating the store: %v", err)
	}
	ci := filepath.Join(rig.root, ".gitlab-ci.yml")
	write := func(src string) {
		t.Helper()
		if err := os.WriteFile(ci, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const first = "m:\n  script: [x]\n  when: manual\n"
	write(first)

	f := &fakeRunner{}
	manual := append(make([]string, 0, 4), "m")
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          rig.root,
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:         true,
		Environ:       runtimeEnviron(rig.environ),
		GitLabVersion: pinnedVersion,
	}
	environ := slices.Clone(opts.Environ)
	flags := app.CheckFlags{NonInteractive: true}
	rf := app.RunFlags{Manual: manual, Runner: f.run, Concurrency: 1}
	store := func() string {
		t.Helper()
		rec := &recorder{}
		if _, err := app.Run(context.Background(), opts, flags, rf, nil, unaskedMaster(t, opts), emitter(rec)); err != nil {
			t.Fatalf("Run: %v", err)
		}
		for _, ev := range rec.got {
			if r, ok := ev.Data.(events.CheckResult); ok && r.ID == "sec.store" {
				return r.Status
			}
		}

		return "absent"
	}

	if got := store(); got != "pass" {
		t.Fatalf("control: sec.store = %s on the first run", got)
	}
	write(first + "n:\n  script: [x]\n")
	if got := store(); got != "pass" {
		t.Errorf("why: the password stays in Environ, the second run opens the store too\nsec.store = %s", got)
	}
	ran := f.calls()
	slices.Sort(ran)
	if diff := cmp.Diff([]string{"m", "m", "n"}, ran); diff != "" {
		t.Errorf("why: the YAML is read again, --manual still plays\njobs run (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"m"}, rf.Manual); diff != "" {
		t.Errorf("rf.Manual changed (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(environ, opts.Environ); diff != "" {
		t.Errorf("opts.Environ changed (-want +got):\n%s", diff)
	}
}
