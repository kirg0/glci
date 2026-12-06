package app

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
)

func isolated(rc *jobRunContext) { rc.mode = exec.WorkspaceIsolated }

func noClone(rj *model.ResolvedJob) { rj.Env = zzzVars("GIT_STRATEGY", "none") }

func TestRunJobClaimsOnlyInIsolatedMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		mode       exec.WorkspaceMode
		wantClaims int
		why        string
	}{
		{"isolated", exec.WorkspaceIsolated, 1, "the job runs on a copy the host user owns"},
		{"default mode", "", 1, "an unset mode is isolated"},
		{"shared", exec.WorkspaceShared, 0, "shared mode runs on the repository itself; its files must not change hands"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: noClone, rc: func(rc *jobRunContext) { rc.mode = tc.mode }})
			if got.err != nil {
				t.Fatalf("err = %v", got.err)
			}
			if n := len(got.jobs.session.claims); n != tc.wantClaims {
				t.Errorf("ClaimWorkspace called %d times, want %d (%s)", n, tc.wantClaims, tc.why)
			}
		})
	}
}

func TestRunJobClaimsBeforeTheFirstStageAndReclaimsAfter(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{rj: noClone, rc: isolated})
	if got.err != nil {
		t.Fatalf("err = %v", got.err)
	}
	claims, reclaims := got.jobs.session.claims, got.jobs.session.reclaims
	if len(claims) != 1 || len(reclaims) != 1 {
		t.Fatalf("claims = %d, reclaims = %d, want 1 and 1", len(claims), len(reclaims))
	}
	c := claims[0]
	if c.runCalls != 0 || c.reclaims != 0 {
		t.Errorf("at the claim: stage runs = %d, reclaims = %d, want 0 and 0", c.runCalls, c.reclaims)
	}
	if c.ctxErr != nil || !c.hasDeadline {
		t.Errorf("claim context = (err %v, deadline %t), want (nil, true)", c.ctxErr, c.hasDeadline)
	}
	if reclaims[0].runCalls == 0 {
		t.Errorf("stage runs at the reclaim = 0, want the stages to precede it")
	}
}

func TestRunJobClaimErrorIsOnlyAWarning(t *testing.T) {
	t.Parallel()

	const warning = `job "build": could not hand workspace files to the job: zzz claim exploded`
	tests := []struct {
		name   string
		code   int
		failed bool
	}{
		{name: "script succeeds"},
		{name: "script fails", code: 3, failed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := func(claimErr error) jobRun {
				return runFake(t, jobSetup{
					rj: noClone,
					rc: isolated,
					session: func(s *fakeSession) {
						s.codes = map[exec.Phase]int{exec.PhaseScript: tc.code}
						s.claimErr = claimErr
					},
				})
			}
			control := run(nil)
			got := run(errors.New("zzz claim exploded"))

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
			if diff := cmp.Diff(control.phases(), got.phases()); diff != "" {
				t.Errorf("phases run (-control +got): the job must go on after a failed claim:\n%s", diff)
			}
			if len(got.phases()) == 0 {
				t.Errorf("no stage ran after the failed claim")
			}
			if len(got.jobs.session.reclaims) != 1 {
				t.Errorf("ReclaimWorkspace called %d times after a failed claim, want 1", len(got.jobs.session.reclaims))
			}
			if got.err != nil && control.err != nil && got.err.Error() != control.err.Error() {
				t.Errorf("err = %q, control %q: the claim error must not change the verdict", got.err, control.err)
			}
		})
	}
}
