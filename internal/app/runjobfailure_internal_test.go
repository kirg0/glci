package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
)

func TestJobVerdictReasonsAndCodes(t *testing.T) {
	t.Parallel()

	live := context.Background()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithTimeout(context.Background(), time.Nanosecond)
	defer stop()
	<-expired.Done()
	cause := errors.New("zzz executor broke")

	tests := []struct {
		name       string
		run, job   context.Context
		o          exec.Outcome
		err        error
		want       exec.Failure
		wantFailed bool
		why        string
	}{
		{
			name: "clean run",
			run:  live, job: live,
			why: "control: no failure",
		},
		{
			name: "script exits non-zero",
			run:  live, job: live,
			o:          exec.Outcome{Failed: true, ScriptCode: 3},
			want:       exec.Failure{Reason: exec.ScriptFailure, ExitCode: 3},
			wantFailed: true,
			why:        "script non-zero is script_failure with the code",
		},
		{
			name: "script and after_script both fail",
			run:  live, job: live,
			o:          exec.Outcome{Failed: true, ScriptCode: 3, AfterRan: true, AfterCode: 2},
			want:       exec.Failure{Reason: exec.ScriptFailure, ExitCode: 3},
			wantFailed: true,
			why:        "the script's code wins over the after_script's",
		},
		{
			name: "after_script fails, script is clean",
			run:  live, job: live,
			o:          exec.Outcome{Failed: true, AfterRan: true, AfterCode: 2},
			want:       exec.Failure{Reason: exec.ScriptFailure, ExitCode: 2},
			wantFailed: true,
			why:        "script_failure with the after_script's code",
		},
		{
			name: "after_script times out",
			run:  live, job: live,
			o:          exec.Outcome{Failed: true, AfterRan: true, AfterTimedOut: true},
			want:       exec.Failure{Reason: exec.ScriptFailure},
			wantFailed: true,
			why:        "script_failure with no code",
		},
		{
			name: "own deadline",
			run:  live, job: expired,
			err:        context.DeadlineExceeded,
			want:       exec.Failure{Reason: exec.JobExecutionTimeout},
			wantFailed: true,
			why:        "job_execution_timeout with no code",
		},
		{
			name: "own deadline after a script code was seen",
			run:  live, job: expired,
			o:          exec.Outcome{ScriptCode: 137},
			err:        context.DeadlineExceeded,
			want:       exec.Failure{Reason: exec.JobExecutionTimeout},
			wantFailed: true,
			why:        "a timed-out job reports no exit code",
		},
		{
			name: "executor error with the contexts alive",
			run:  live, job: live,
			err:  cause,
			want: exec.Failure{Reason: exec.RunnerSystemFailure},
			why:  "executor errors are runner_system_failure with no code",
		},
		{
			name: "run canceled",
			run:  canceled, job: canceled,
			err: context.Canceled,
			why: "the run's cancellation is nobody's failure",
		},
		{
			name: "run canceled while the own deadline also expired",
			run:  canceled, job: expired,
			err: context.DeadlineExceeded,
			why: "the run's cancellation wins over the deadline",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := jobVerdict(tc.run, tc.job, 40*time.Millisecond, tc.o, tc.err)

			isFailure := tc.want != exec.Failure{}
			f, classified := exec.FailureOf(got)
			if classified != isFailure || f != tc.want {
				t.Errorf("FailureOf(%v) = (%+v, %t), want (%+v, %t): %s", got, f, classified, tc.want, isFailure, tc.why)
			}
			if !isFailure && tc.err != nil && got != tc.err {
				t.Errorf("err = %v, want %v untouched: %s", got, tc.err, tc.why)
			}
			if !isFailure && tc.err == nil && got != nil {
				t.Errorf("err = %v, want nil: %s", got, tc.why)
			}
			if own := errors.Is(got, exec.ErrJobFailed); own != tc.wantFailed {
				t.Errorf("errors.Is(err, ErrJobFailed) = %t, want %t: %s", own, tc.wantFailed, tc.why)
			}
			if tc.err != nil && isFailure && !errors.Is(got, tc.err) {
				t.Errorf("err = %v does not wrap %v: %s", got, tc.err, tc.why)
			}
		})
	}
}

func TestJobVerdictOwnDeadlineNamesTheTimeout(t *testing.T) {
	t.Parallel()

	expired, stop := context.WithTimeout(context.Background(), time.Nanosecond)
	defer stop()
	<-expired.Done()

	got := jobVerdict(context.Background(), expired, 40*time.Millisecond, exec.Outcome{}, context.DeadlineExceeded)
	if want := "job failed: timed out after 40ms: context deadline exceeded"; got == nil || got.Error() != want {
		t.Errorf("err = %v, want %q", got, want)
	}
}

func TestRunJobClassifiesTheRuntimeFailures(t *testing.T) {
	t.Parallel()

	errOpen := errors.New("zzz cannot open")
	errCreate := errors.New("zzz cannot create")
	tests := []struct {
		name  string
		setup func() jobSetup
		why   string
	}{
		{"runtime does not open", func() jobSetup {
			return jobSetup{jobs: func(f *fakeJobs) { f.openErr = errOpen }}
		}, "no runtime is runner_system_failure"},
		{"container is not created", func() jobSetup {
			return jobSetup{jobs: func(f *fakeJobs) { f.createErr = errCreate }}
		}, "a failed pull or create is runner_system_failure"},
		{"workspace is not prepared", func() jobSetup {
			return jobSetup{rc: func(rc *jobRunContext) { rc.repo = rc.buildsRoot + "/zzz-missing" }}
		}, "a failed Prepare is runner_system_failure"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, tc.setup())
			f, ok := exec.FailureOf(got.err)
			if want := (exec.Failure{Reason: exec.RunnerSystemFailure}); !ok || f != want {
				t.Fatalf("FailureOf(%v) = (%+v, %t), want (%+v, true): %s", got.err, f, ok, want, tc.why)
			}

			canceledSetup := tc.setup()
			canceledSetup.ctx = func(t *testing.T) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()

				return ctx, cancel
			}
			control := runFake(t, canceledSetup)
			if control.err == nil {
				t.Fatalf("canceled control: err = nil, want an error")
			}
			if f, ok := exec.FailureOf(control.err); ok {
				t.Errorf("canceled run: FailureOf = %+v, want it unclassified: the runtime did not fail, the run was interrupted", f)
			}
		})
	}
}

func TestRunJobFailureCarriesTheJobsOwnReason(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj:      func(rj *model.ResolvedJob) { rj.Timeout = 40 * time.Millisecond },
		session: func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} },
	})
	if f, ok := exec.FailureOf(got.err); !ok || f != (exec.Failure{Reason: exec.JobExecutionTimeout}) {
		t.Errorf("FailureOf(%v) = (%+v, %t), want job_execution_timeout without a code", got.err, f, ok)
	}

	code := runFake(t, jobSetup{session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 137} }})
	if f, ok := exec.FailureOf(code.err); !ok || f != (exec.Failure{Reason: exec.ScriptFailure, ExitCode: 137}) {
		t.Errorf("FailureOf(%v) = (%+v, %t), want script_failure with code 137", code.err, f, ok)
	}
}
