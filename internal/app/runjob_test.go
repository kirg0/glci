package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
)

const (
	sharedClamp    = "--workspace shared forces --concurrency 1, requested 4"
	sharedArtifact = `job "a": artifacts:paths: isolation is disabled by --workspace shared`
)

func isolationWarnings(res app.RunResult) []string {
	var out []string
	for _, w := range res.Warnings.Errs {
		if strings.Contains(w.Msg, "--workspace shared") {
			out = append(out, w.Msg)
		}
	}

	return out
}

func errorEventMessages(rec *recorder) []string {
	var out []string
	for _, ev := range rec.got {
		if e, ok := ev.Data.(events.Error); ok && ev.Type == events.TypeError && strings.Contains(e.Message, "--workspace shared") {
			if e.Code != "" {
				out = append(out, "code "+e.Code+": "+e.Message)

				continue
			}
			out = append(out, e.Message)
		}
	}

	return out
}

func TestRunSharedWorkspaceWarnsAndHasOneWorker(t *testing.T) {
	t.Parallel()

	const src = "stages: [one]\na:\n  stage: one\n  script: [x]\n  artifacts:\n    paths: [zzz/]\nb:\n  stage: one\n  script: [x]\n"
	pause := func(string) { time.Sleep(20 * time.Millisecond) }
	files := map[string]string{".gitlab-ci.yml": src}

	shared := &fakeRunner{hold: pause}
	res, rec, err := runApp(t, runInput{files: files, rf: app.RunFlags{Concurrency: 4, Workspace: exec.WorkspaceShared}}, shared)
	if err != nil {
		t.Fatalf("shared: err = %v, want nil", err)
	}
	want := []string{sharedClamp, sharedArtifact}
	if diff := cmp.Diff(want, isolationWarnings(res)); diff != "" {
		t.Errorf("warnings of the result (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, errorEventMessages(rec)); diff != "" {
		t.Errorf("error events with an empty code (-want +got): a warning rides the stream as an error event (ADR-0318 D8):\n%s", diff)
	}
	if got := shared.peakInFlight(); got != 1 {
		t.Errorf("peak of jobs in flight = %d, want 1: shared runs on the one repository", got)
	}
	if got := len(shared.calls()); got != 2 {
		t.Errorf("runner called %d times, want 2", got)
	}

	both := make(chan struct{})
	var arrived atomic.Int64
	isolated := &fakeRunner{hold: func(name string) {
		if arrived.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(10 * time.Second):
			t.Errorf("isolated control: job %s ran alone: the second job never started beside it", name)
		}
	}}
	res, rec, err = runApp(t, runInput{files: files, rf: app.RunFlags{Concurrency: 4}}, isolated)
	if err != nil {
		t.Fatalf("isolated control: err = %v, want nil", err)
	}
	if got := isolationWarnings(res); len(got) != 0 {
		t.Errorf("isolated control: warnings = %q, want none", got)
	}
	if got := errorEventMessages(rec); len(got) != 0 {
		t.Errorf("isolated control: error events = %q, want none", got)
	}
	if got := isolated.peakInFlight(); got != 2 {
		t.Errorf("isolated control: peak = %d, want 2: the effect above is the mode's", got)
	}
}

func TestRunOfManualJobsNeitherCountsAPipelineNorAsksTheRuntime(t *testing.T) {
	t.Parallel()

	const manual = "stages: [one]\nm:\n  stage: one\n  script: [x]\n  when: manual\n"
	const automatic = "stages: [one]\na:\n  stage: one\n  script: [x]\n"
	counted := func(t *testing.T, config string) (bool, error) {
		t.Helper()

		root := writeRepo(t, map[string]string{".gitlab-ci.yml": config})
		opts := app.LintOptions{
			File:          ".gitlab-ci.yml",
			Root:          root,
			ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
			NoGit:         true,
			Environ:       runtimeEnviron(nil),
			GitLabVersion: pinnedVersion,
		}
		_, err := app.Run(t.Context(), opts, app.CheckFlags{}, app.RunFlags{Concurrency: 1}, nil, unaskedMaster(t, opts), emitter(&recorder{}))
		raw, readErr := os.ReadFile(filepath.Join(root, ".glci", "state.json"))
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatalf("reading state.json: %v", readErr)
		}

		return strings.Contains(string(raw), `"pipelines"`), err
	}

	got, err := counted(t, manual)
	if err != nil {
		t.Fatalf("manual pipeline: err = %v, want nil", err)
	}
	if got {
		t.Error("a pipeline of manual jobs took a number from the counter of state.json (ADR-0318 D3): no job started")
	}

	t.Run("control", func(t *testing.T) {
		if !runtimeBuilt {
			t.Skip("without the docker tag the runner never builds its context, so a started job counts nothing either")
		}
		got, _ := counted(t, automatic)
		if !got {
			t.Error("a pipeline whose job starts left no counter in state.json, so the manual case above proves nothing")
		}
	})
}
