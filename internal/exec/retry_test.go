package exec

import (
	"context"
	"errors"
	"testing"

	"github.com/kiril/glci/internal/model"
)

func TestRetriesByReasonAndLimit(t *testing.T) {
	t.Parallel()

	missing := Failure{Reason: MissingDependencyFailure}
	script := Failure{Reason: ScriptFailure, ExitCode: 3}
	tests := []struct {
		name string
		r    model.Retry
		f    Failure
		done int
		want bool
		why  string
	}{
		{"missing dependency ignores max", model.Retry{Max: 2}, missing, 0, false, "GitLab AutoRetry RETRY_OVERRIDES: the reason ignores retry:max"},
		{"missing dependency ignores always", model.Retry{Max: 2, When: []string{"always"}}, missing, 0, false, "the override beats when: always"},
		{"missing dependency ignores its own when", model.Retry{Max: 2, When: []string{"missing_dependency_failure"}}, missing, 0, false, "the override beats an explicit when"},
		{"missing dependency ignores exit codes", model.Retry{Max: 2, ExitCodes: []int{3}}, Failure{Reason: MissingDependencyFailure, ExitCode: 3}, 0, false, "the override beats exit_codes"},
		{"script failure retries within max", model.Retry{Max: 2}, script, 0, true, "control: an ordinary reason under the same retry"},
		{"script failure retries on the last allowed", model.Retry{Max: 2}, script, 1, true, "max counts retries: the second one is still allowed"},
		{"script failure stops at max", model.Retry{Max: 2}, script, 2, false, "max counts retries, not runs"},
		{"script failure with always", model.Retry{Max: 2, When: []string{"always"}}, script, 0, true, "control for the always row"},
		{"script failure with exit codes", model.Retry{Max: 2, ExitCodes: []int{3}}, script, 0, true, "control for the exit_codes row"},
		{"script failure with another when", model.Retry{Max: 2, When: []string{"runner_system_failure"}}, script, 0, false, "when names another reason"},
		{"no retry", model.Retry{}, script, 0, false, "retry unset: no retries"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := retries(tc.r, tc.f, tc.done); got != tc.want {
				t.Errorf("retries(%+v, %+v, %d) = %v, want %v [%s]", tc.r, tc.f, tc.done, got, tc.want, tc.why)
			}
		})
	}
}

func TestMaxRetries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reason FailureReason
		want   int
	}{
		{"missing dependency", MissingDependencyFailure, 0},
		{"script failure", ScriptFailure, 2},
		{"timeout", JobExecutionTimeout, 2},
		{"runner system", RunnerSystemFailure, 2},
		{"unknown reason", FailureReason("zzz_reason"), 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := maxRetries(model.Retry{Max: 2}, tc.reason); got != tc.want {
				t.Errorf("maxRetries(max 2, %q) = %d, want %d", tc.reason, got, tc.want)
			}
		})
	}
}

func TestAttemptsRunsAMissingDependencyOnce(t *testing.T) {
	t.Parallel()

	p := JobPolicy{Retry: model.Retry{Max: 2, When: []string{"always"}}}
	for _, tc := range []struct {
		name   string
		reason FailureReason
		want   int
	}{
		{"missing dependency", MissingDependencyFailure, 1},
		{"script failure control", ScriptFailure, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runs, retried := 0, 0
			err := Attempts(t.Context(), p, func(context.Context) error {
				runs++

				return &JobFailure{Reason: tc.reason}
			}, func(Retrying) { retried++ })
			if _, ok := errors.AsType[*JobFailure](err); !ok {
				t.Fatalf("err = %v, want *JobFailure", err)
			}
			if runs != tc.want || retried != tc.want-1 {
				t.Errorf("runs = %d, retried = %d, want %d and %d", runs, retried, tc.want, tc.want-1)
			}
		})
	}
}
