package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/graph"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/vars"
)

func TestRunJobKeepContainers(t *testing.T) {
	t.Parallel()

	fileSecrets := func(rc *jobRunContext) {
		rc.tables.secrets = []vars.Var{{Name: "ZZZ_FILE", Value: "zzz-file-value", Masked: true, Level: vars.LevelSecret}}
		rc.tables.fileSecrets = map[string]bool{"ZZZ_FILE": true}
	}
	keep := func(rc *jobRunContext) { rc.keep = true }
	both := func(rc *jobRunContext) { keep(rc); fileSecrets(rc) }
	errRemove := errors.New("zzz cannot stop the container")

	tests := []struct {
		name     string
		rc       func(*jobRunContext)
		session  func(*fakeSession)
		wantKeep bool
		warns    []string
		failed   bool
		cause    error
		why      string
	}{
		{
			name: "default removes and says nothing",
			why:  "ADR-0317 D7: without the flag the container is removed silently",
		},
		{
			name:     "kept",
			rc:       keep,
			wantKeep: true,
			warns:    []string{`job "build": container "fake" kept`},
			why:      "ADR-0317 D7: the notice names the job and the container",
		},
		{
			name:     "kept with file variables",
			rc:       both,
			wantKeep: true,
			warns:    []string{`job "build": container "fake" kept, file variables remain in it`},
			why:      "ADR-0317 D7: a file variable stays inside the kept container",
		},
		{
			name: "file variables without the flag",
			rc:   fileSecrets,
			why:  "control for the row above: the file variable alone gives no notice",
		},
		{
			name:     "kept after a failed job",
			rc:       keep,
			session:  func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 5} },
			wantKeep: true,
			warns:    []string{`job "build": container "fake" kept`},
			failed:   true,
			why:      "ADR-0317 D7: a failed job's container is the one worth keeping",
		},
		{
			name:     "no notice when the stop failed",
			rc:       keep,
			session:  func(s *fakeSession) { s.closeErr = errRemove },
			wantKeep: true,
			cause:    errRemove,
			why:      "a container that was not stopped is not kept; the error rides the verdict",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rc: tc.rc, session: tc.session})
			if len(got.jobs.created) != 1 {
				t.Fatalf("containers created = %d, want 1", len(got.jobs.created))
			}
			if k := got.jobs.created[0].Keep; k != tc.wantKeep {
				t.Errorf("jobContainerRun.Keep = %t, want %t (%s)", k, tc.wantKeep, tc.why)
			}
			if diff := cmp.Diff(tc.warns, got.warns); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
			var jf *exec.JobFailure
			if isJob := errors.As(got.err, &jf); isJob != tc.failed {
				t.Errorf("err = %v, job failure = %t, want %t", got.err, isJob, tc.failed)
			}
			if tc.cause != nil && !errors.Is(got.err, tc.cause) || tc.cause == nil && !tc.failed && got.err != nil {
				t.Errorf("err = %v, want it to wrap %v", got.err, tc.cause)
			}
			if len(got.jobs.session.closes) != 1 {
				t.Errorf("session closed %d times, want 1", len(got.jobs.session.closes))
			}
		})
	}
}

func TestRunKeepContainersWithRetryNoticesOnlyTheLastAttempt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		retry    int
		failOn   map[int]int
		createOn map[int]error
		created  int
		kept     int
		retries  int
		why      string
	}{
		{
			name:    "no retry",
			created: 1,
			kept:    1,
			why:     "control: one attempt, one notice",
		},
		{
			name:    "a retry after a failed script",
			retry:   1,
			failOn:  map[int]int{1: 1},
			created: 2,
			kept:    1,
			retries: 1,
			why:     "ADR-0317 D7: the containers of the earlier attempts are gone by the time the job settles, only the last one is kept",
		},
		{
			name:     "the last attempt fails on creating the container",
			retry:    1,
			failOn:   map[int]int{1: 1},
			createOn: map[int]error{2: errors.New("zzz cannot create the container")},
			created:  2,
			kept:     0,
			retries:  1,
			why:      "the notice of attempt 1 is dropped when attempt 2 never made a container",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var (
				mu    sync.Mutex
				warns []string
			)
			warn := func(msg string) {
				mu.Lock()
				defer mu.Unlock()
				warns = append(warns, msg)
			}
			rc := zzzContext(t, &syncBuffer{}, warn)
			rc.keep = true
			rc.kept = newKeptLog()
			rj := zzzJob(nil)
			rc.ids = map[*model.ResolvedJob]int{rj: 9}
			jobs := &fakeJobs{session: &fakeSession{}}

			attempt := 0
			run := func(ctx context.Context, _ int) error {
				attempt++
				jobs.session.codes = map[exec.Phase]int{}
				if code, ok := tc.failOn[attempt]; ok {
					jobs.session.codes[exec.PhaseScript] = code
				}
				jobs.createErr = tc.createOn[attempt]

				return runJob(ctx, rc, rj, jobs.open)
			}
			g := &graph.Graph{Stages: []string{"build"}, Nodes: []graph.Node{{Job: 0, Name: "build"}}, Order: []int{0}}
			plan := exec.Plan{Concurrency: 1, Jobs: []exec.JobPolicy{{When: model.WhenOnSuccess, Retry: model.Retry{Max: tc.retry}}}}
			name := func(int) string { return "build" }
			settled := keptNotifier(rc.kept, func(int) string { return rj.Name }, warn)

			if _, err := schedule(t.Context(), g, plan, run, name, warn, settled); err != nil && tc.createOn == nil {
				t.Fatalf("schedule: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(jobs.created) != tc.created {
				t.Errorf("containers created = %d, want %d (%s)", len(jobs.created), tc.created, tc.why)
			}
			const keptLine = `job "build": container "fake" kept`
			var kept, retries []int
			for i, w := range warns {
				switch {
				case w == keptLine:
					kept = append(kept, i)
				case strings.HasPrefix(w, `job "build": attempt `) && strings.Contains(w, "), retrying ("):
					retries = append(retries, i)
				default:
					t.Errorf("warning %d = %q, want neither a retry notice nor a kept notice", i, w)
				}
			}
			if len(kept) != tc.kept || len(retries) != tc.retries {
				t.Fatalf("warnings = %q, want %d kept and %d retry lines (%s)", warns, tc.kept, tc.retries, tc.why)
			}
			if len(kept) > 0 && len(retries) > 0 && !slices.Equal([]int{retries[len(retries)-1] + 1}, kept) {
				t.Errorf("warnings = %q, want the kept notice right after the last retry line", warns)
			}
		})
	}
}
