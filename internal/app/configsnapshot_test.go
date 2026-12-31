package app_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

var snapshotFiles = map[string]string{
	".gitlab-ci.yml":   "build:\n  script: [make]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"web\"\nalways:\n  script: [make]\n",
	".glci/config.yml": "profiles:\n  zeta:\n    source: web\n    ref: main\n  alpha:\n    source: api\n    ref: main\n",
}

type snapshotRun struct {
	Diags    []string
	Profiles []events.ProfileStarted
	Errors   []events.Error
	Resolved []events.PipelineResolved
	Diffs    []events.ProfileDiff
}

func snapshotEvents(rec *recorder, out *snapshotRun) {
	for _, ev := range rec.got {
		switch d := ev.Data.(type) {
		case events.ProfileStarted:
			out.Profiles = append(out.Profiles, d)
		case events.Error:
			out.Errors = append(out.Errors, d)
		case events.PipelineResolved:
			out.Resolved = append(out.Resolved, d)
		case events.ProfileDiff:
			out.Diffs = append(out.Diffs, d)
		}
	}
}

func snapshotMatrix(opts app.LintOptions) snapshotRun {
	rec := &recorder{}
	res := app.Matrix(context.Background(), opts, app.CheckFlags{}, []string{"alpha", "zeta"}, emitter(rec))
	out := snapshotRun{Diags: codesOf(res.Diags)}
	snapshotEvents(rec, &out)

	return out
}

func snapshotDiff(opts app.LintOptions) snapshotRun {
	rec := &recorder{}
	res := app.Diff(context.Background(), opts, "alpha", "zeta", emitter(rec))
	out := snapshotRun{Diags: codesOf(res.Diags)}
	snapshotEvents(rec, &out)

	return out
}

func breakConfigFile(t *testing.T, root string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(root, ".glci", "config.yml"), []byte("profiles: [\n"), 0o666); err != nil {
		t.Fatal(err)
	}
}

func TestRunsOverOneConfigSnapshotIgnoreALaterEdit(t *testing.T) {
	t.Parallel()

	for name, run := range map[string]func(app.LintOptions) snapshotRun{"matrix": snapshotMatrix, "diff": snapshotDiff} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := diffOptions(t, snapshotFiles)
			want := run(opts)
			if len(want.Resolved) != 2 || len(want.Diags) != 0 {
				t.Fatalf("control: the fixture does not resolve both profiles: %+v", want)
			}

			opts.Config = app.ReadConfig(context.Background(), opts)
			breakConfigFile(t, opts.Root)

			live := opts
			live.Config = nil
			if got := run(live); len(got.Diags) == 0 {
				t.Fatal("control: without the snapshot the broken config.yml gives no diagnostic, equality below proves nothing")
			}

			got := make([]snapshotRun, 4)
			var wg sync.WaitGroup
			for i := range got {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got[i] = run(opts)
				}()
			}
			wg.Wait()
			for i := range got {
				if diff := cmp.Diff(want, got[i]); diff != "" {
					t.Errorf("why: ADR-0466: the run takes the snapshot, not the file\nrun %d (-before the edit +after):\n%s", i, diff)
				}
			}
		})
	}
}

func TestConfigSnapshotOfAnotherRootIsNotUsed(t *testing.T) {
	t.Parallel()

	other := diffOptions(t, map[string]string{
		".gitlab-ci.yml":   snapshotFiles[".gitlab-ci.yml"],
		".glci/config.yml": "profiles:\n  zzz-only:\n    source: web\n    ref: main\n",
	})
	opts := diffOptions(t, snapshotFiles)
	opts.Config = app.ReadConfig(context.Background(), other)

	if got := snapshotDiff(opts); len(got.Diags) != 0 || len(got.Resolved) != 2 {
		t.Errorf("why: a snapshot answers only for its own root\nrun = %+v", got)
	}
}

func TestConfigSnapshotNamesTheUndefinedProfiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		files map[string]string
		noDir bool
		want  []string
	}{
		{name: "one defined, two not", why: "every missing name at once", files: snapshotFiles, want: []string{
			`profile "ghost" is not defined in .glci/config.yml`,
			`profile "zzz-none" is not defined in .glci/config.yml`,
		}},
		{name: "a configuration that does not load", why: "that is the run's to report", files: map[string]string{
			".gitlab-ci.yml": snapshotFiles[".gitlab-ci.yml"], ".glci/config.yml": "profiles: [\n",
		}},
		{name: "a root that is not there", why: "that is the run's to report", files: snapshotFiles, noDir: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := diffOptions(t, tt.files)
			if tt.noDir {
				opts.Root = filepath.Join(opts.Root, "zzz-absent")
			}
			var got []string
			for _, e := range app.ReadConfig(context.Background(), opts).Undefined([]string{"ghost", "alpha", "zzz-none"}).Errs {
				got = append(got, e.Msg)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("why: %s\nmessages (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}
