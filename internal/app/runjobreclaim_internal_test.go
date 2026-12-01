package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
)

func reclaimSetup(t *testing.T, code int) jobSetup {
	t.Helper()

	return jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.Cache = keyed("zzz-k", "d/")
			rj.Artifacts = &model.Artifacts{Paths: []string{"out"}, When: "always"}
		},
		rc: func(rc *jobRunContext) {
			writeWorkspaceFile(t, rc.repo, "d/x.txt")
			writeWorkspaceFile(t, rc.repo, "out/x.txt")
		},
		session: func(s *fakeSession) {
			s.codes = map[exec.Phase]int{exec.PhaseScript: code}
		},
	}
}

func TestRunJobReclaimsBetweenTheStagesAndTheSaves(t *testing.T) {
	t.Parallel()

	var repo string
	var filesAtReclaim []string
	setup := reclaimSetup(t, 0)
	outerRC := setup.rc
	setup.rc = func(rc *jobRunContext) { outerRC(rc); repo = rc.repo }
	outerSession := setup.session
	setup.session = func(s *fakeSession) {
		outerSession(s)
		s.onReclaim = func() {
			_ = filepath.WalkDir(filepath.Join(repo, ".glci"), func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					filesAtReclaim = append(filesAtReclaim, path)
				}

				return nil
			})
		}
	}

	got := runFake(t, setup)
	if got.err != nil {
		t.Fatalf("err = %v", got.err)
	}
	if len(got.jobs.session.reclaims) != 1 {
		t.Fatalf("ReclaimWorkspace called %d times, want 1", len(got.jobs.session.reclaims))
	}
	if n := got.jobs.session.reclaims[0].runCalls; n != 1 {
		t.Errorf("stage runs before ReclaimWorkspace = %d, want 1 (the script)", n)
	}
	if len(filesAtReclaim) != 0 {
		t.Errorf("files in the store at ReclaimWorkspace = %v, want none: the cache and the artifacts are read after the files are returned", filesAtReclaim)
	}
	for _, want := range []string{
		filepath.Join(got.rc.repo, ".glci", "cache", "zzz-k.tar"),
		filepath.Join(got.rc.repo, ".glci", "artifacts", "4", "build.tar"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("control: no %s after the job: %v", want, err)
		}
	}
}

func TestRunJobReclaimsOnEveryEnding(t *testing.T) {
	t.Parallel()

	block := func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} }
	tests := []struct {
		name        string
		setup       jobSetup
		wantRunCall int
		why         string
	}{
		{
			name:        "script succeeds",
			wantRunCall: 1,
			why:         "control",
		},
		{
			name:        "script fails",
			setup:       jobSetup{session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 3} }},
			wantRunCall: 1,
			why:         "a failed script leaves root-owned files as well",
		},
		{
			name: "job timeout",
			setup: jobSetup{
				rj:      func(rj *model.ResolvedJob) { rj.Timeout = 40 * time.Millisecond },
				session: block,
			},
			wantRunCall: 1,
			why:         "the expired job context must not reach the reclaim",
		},
		{
			name: "parent context canceled",
			setup: jobSetup{
				session: block,
				ctx: func(t *testing.T) (context.Context, context.CancelFunc) {
					ctx, cancel := context.WithCancel(t.Context())
					time.AfterFunc(40*time.Millisecond, cancel)

					return ctx, cancel
				},
			},
			wantRunCall: 1,
			why:         "a canceled run still returns the files, like it still removes the container",
		},
		{
			name: "keep",
			setup: jobSetup{
				rc:      func(rc *jobRunContext) { rc.keep = true },
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 1} },
			},
			wantRunCall: 1,
			why:         "a kept container leaves the files in the workspace all the same",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, tc.setup)
			reclaims := got.jobs.session.reclaims
			if len(reclaims) != 1 {
				t.Fatalf("ReclaimWorkspace called %d times, want 1 (%s)", len(reclaims), tc.why)
			}
			if r := reclaims[0]; r.ctxErr != nil || !r.hasDeadline || r.runCalls != tc.wantRunCall {
				t.Errorf("reclaim = (ctx err %v, deadline %t, stage runs %d), want (nil, true, %d) (%s)", r.ctxErr, r.hasDeadline, r.runCalls, tc.wantRunCall, tc.why)
			}
		})
	}
}

func TestRunJobReclaimErrorIsOnlyAWarning(t *testing.T) {
	t.Parallel()

	const warning = `job "build": could not return workspace files to their owner: zzz reclaim exploded`
	tests := []struct {
		name     string
		code     int
		failed   bool
		exitCode int
	}{
		{name: "script succeeds"},
		{name: "script fails", code: 3, failed: true, exitCode: 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := func(reclaimErr error) jobRun {
				return runFake(t, jobSetup{session: func(s *fakeSession) {
					s.codes = map[exec.Phase]int{exec.PhaseScript: tc.code}
					s.reclaimErr = reclaimErr
				}})
			}
			control := run(nil)
			got := run(errors.New("zzz reclaim exploded"))

			if len(control.warns) != 0 {
				t.Fatalf("control warnings = %q, want none", control.warns)
			}
			if diff := cmp.Diff([]string{warning}, got.warns); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
			var jf *exec.JobFailure
			if isFailure := errors.As(got.err, &jf); isFailure != tc.failed {
				t.Fatalf("err = %v, want job failure = %v", got.err, tc.failed)
			}
			if jf != nil && jf.ExitCode != tc.exitCode {
				t.Errorf("exit code = %d, want %d", jf.ExitCode, tc.exitCode)
			}
			if got.err != nil && got.err.Error() != control.err.Error() {
				t.Errorf("err = %q, control %q: the reclaim error must not change the verdict", got.err, control.err)
			}
		})
	}
}
