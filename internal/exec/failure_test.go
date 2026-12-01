package exec

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/graph"
	"github.com/kiril/glci/internal/model"
)

func TestFailureString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		f    Failure
		want string
	}{
		{"script failure with a code", Failure{Reason: ScriptFailure, ExitCode: 137}, "script_failure, exit code 137"},
		{"timeout carries no code", Failure{Reason: JobExecutionTimeout}, "job_execution_timeout"},
		{"runner failure carries no code", Failure{Reason: RunnerSystemFailure}, "runner_system_failure"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.f.String(); got != tc.want {
				t.Errorf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFailureReasonLabels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		reason FailureReason
		want   string
	}{
		{ScriptFailure, "script_failure"},
		{JobExecutionTimeout, "job_execution_timeout"},
		{RunnerSystemFailure, "runner_system_failure"},
	}
	for _, tc := range tests {
		if string(tc.reason) != tc.want {
			t.Errorf("reason %q, want label %q", tc.reason, tc.want)
		}
	}
}

func TestJobFailureShape(t *testing.T) {
	t.Parallel()

	cause := errors.New("zzz cause")
	tests := []struct {
		name string
		err  *JobFailure
		text string
		is   []error
	}{
		{"code only", &JobFailure{ExitCode: 7}, "job failed: exit code 7", []error{ErrJobFailed}},
		{"with a cause", &JobFailure{Cause: cause}, "job failed: zzz cause", []error{ErrJobFailed, cause}},
		{"neither code nor cause", &JobFailure{Reason: JobExecutionTimeout}, "job failed: job_execution_timeout", []error{ErrJobFailed}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.err.Error(); got != tc.text {
				t.Errorf("Error() = %q, want %q", got, tc.text)
			}
			for _, want := range tc.is {
				if !errors.Is(tc.err, want) {
					t.Errorf("errors.Is(err, %v) = false", want)
				}
			}
		})
	}
}

func TestRunnerSystemWrapsAndKeepsTheCause(t *testing.T) {
	t.Parallel()

	if got := RunnerSystem(nil); got != nil {
		t.Errorf("RunnerSystem(nil) = %v, want nil", got)
	}
	cause := errors.New("zzz daemon is gone")
	got := RunnerSystem(cause)
	if got.Error() != "zzz daemon is gone" {
		t.Errorf("Error() = %q, want the cause's text", got.Error())
	}
	if !errors.Is(got, cause) {
		t.Error("errors.Is(err, cause) = false")
	}
	if errors.Is(got, ErrJobFailed) {
		t.Error("a runner system failure matches ErrJobFailed, want it to stay the environment's")
	}
}

func TestFailureOf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		err    error
		want   Failure
		wantOK bool
		why    string
	}{
		{"nil", nil, Failure{}, false, "no error is no failure"},
		{"plain error", errors.New("zzz"), Failure{}, false, "an unclassified error is the environment's"},
		{"job failure with a code", &JobFailure{Reason: ScriptFailure, ExitCode: 3}, Failure{ScriptFailure, 3}, true, "script non-zero is script_failure with the code"},
		{"job failure without a reason", &JobFailure{ExitCode: 4}, Failure{ScriptFailure, 4}, true, "an empty reason reads as script_failure"},
		{"timeout", &JobFailure{Reason: JobExecutionTimeout}, Failure{JobExecutionTimeout, 0}, true, "own deadline: no code"},
		{"wrapped job failure", fmt.Errorf("zzz: %w", &JobFailure{Reason: ScriptFailure, ExitCode: 9}), Failure{ScriptFailure, 9}, true, "errors.As sees through wrapping"},
		{"bare ErrJobFailed", fmt.Errorf("exit 1: %w", ErrJobFailed), Failure{ScriptFailure, 0}, true, "a runner that only marks the job failed gives script_failure without a code"},
		{"runner system error", RunnerSystem(errors.New("zzz")), Failure{RunnerSystemFailure, 0}, true, "runtime errors are runner_system_failure without a code"},
		{"wrapped runner system error", fmt.Errorf("zzz: %w", RunnerSystem(errors.New("zzz"))), Failure{RunnerSystemFailure, 0}, true, "errors.As sees through wrapping"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := FailureOf(tc.err)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("FailureOf = (%+v, %t), want (%+v, %t): %s", got, ok, tc.want, tc.wantOK, tc.why)
			}
		})
	}
}

func TestFailureAllowedAndJobStatus(t *testing.T) {
	t.Parallel()

	script := func(code int) error { return &JobFailure{Reason: ScriptFailure, ExitCode: code} }
	timeout := &JobFailure{Reason: JobExecutionTimeout}
	tests := []struct {
		name        string
		p           JobPolicy
		err         error
		wantAllowed bool
		wantStatus  JobStatus
		why         string
	}{
		{"success", JobPolicy{AllowFailure: true}, nil, false, JobSucceeded, "no error is success whatever the policy"},
		{"no allow_failure, script failure", JobPolicy{}, script(1), false, JobFailed, "control: the failure counts"},
		{"allow_failure true, script failure", JobPolicy{AllowFailure: true}, script(1), true, JobFailedAllowed, "any failure is allowed"},
		{"allow_failure true, timeout", JobPolicy{AllowFailure: true}, timeout, true, JobFailedAllowed, "a timeout is a failure too"},
		{"allow_failure true, bare ErrJobFailed", JobPolicy{AllowFailure: true}, fmt.Errorf("x: %w", ErrJobFailed), true, JobFailedAllowed, "any failure is allowed"},
		{"allow_failure true, runner system failure", JobPolicy{AllowFailure: true}, RunnerSystem(errors.New("zzz")), false, JobFailed, "ADR-0318 D7: stays the environment's"},
		{"allow_failure true, unclassified error", JobPolicy{AllowFailure: true}, errors.New("zzz"), false, JobFailed, "an environment error is never allowed"},
		{"exit_codes hit", JobPolicy{AllowFailureExitCodes: []int{1, 137}}, script(137), true, JobFailedAllowed, "the code is in the list"},
		{"exit_codes miss", JobPolicy{AllowFailureExitCodes: []int{137}}, script(1), false, JobFailed, "the code is not in the list"},
		{"exit_codes, timeout has no code", JobPolicy{AllowFailureExitCodes: []int{137}}, timeout, false, JobFailed, "no exit code is a plain failure"},
		{"exit_codes zero never matches no code", JobPolicy{AllowFailureExitCodes: []int{0}}, timeout, false, JobFailed, "no code matches nothing, 0 included"},
		{"exit_codes, bare ErrJobFailed", JobPolicy{AllowFailureExitCodes: []int{1}}, fmt.Errorf("x: %w", ErrJobFailed), false, JobFailed, "no code known"},
		{"exit_codes, runner system failure", JobPolicy{AllowFailureExitCodes: []int{1}}, RunnerSystem(errors.New("zzz")), false, JobFailed, "ADR-0318 D7"},
		{"wrapped hit", JobPolicy{AllowFailureExitCodes: []int{5}}, fmt.Errorf("zzz: %w", script(5)), true, JobFailedAllowed, "errors.As sees through wrapping"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := failureAllowed(tc.p, tc.err); got != tc.wantAllowed {
				t.Errorf("failureAllowed = %t, want %t: %s", got, tc.wantAllowed, tc.why)
			}
			if got := jobStatus(tc.p, tc.err); got != tc.wantStatus {
				t.Errorf("jobStatus = %d, want %d: %s", got, tc.wantStatus, tc.why)
			}
		})
	}
}

func TestRetries(t *testing.T) {
	t.Parallel()

	script := func(code int) Failure { return Failure{ScriptFailure, code} }
	timeout := Failure{Reason: JobExecutionTimeout}
	system := Failure{Reason: RunnerSystemFailure}
	tests := []struct {
		name string
		r    model.Retry
		f    Failure
		done int
		want bool
		why  string
	}{
		{"no max, no filter", model.Retry{}, script(1), 0, false, "no max is no retries"},
		{"no max with exit_codes", model.Retry{ExitCodes: []int{137}}, script(137), 0, false, "exit_codes alone retries nothing"},
		{"no max with when", model.Retry{When: []string{"always"}}, script(1), 0, false, "when alone retries nothing"},
		{"max 2, first failure", model.Retry{Max: 2}, script(1), 0, true, "up to 3 attempts"},
		{"max 2, second failure", model.Retry{Max: 2}, script(1), 1, true, "up to 3 attempts"},
		{"max 2, third failure", model.Retry{Max: 2}, script(1), 2, false, "max counts retries, the third attempt is the last"},
		{"default when retries a timeout", model.Retry{Max: 1}, timeout, 0, true, "default when is always"},
		{"default when retries a runner failure", model.Retry{Max: 1}, system, 0, true, "default when is always"},
		{"when holds the reason", model.Retry{Max: 1, When: []string{"script_failure"}}, script(1), 0, true, "reason in when"},
		{"when lacks the reason", model.Retry{Max: 1, When: []string{"runner_system_failure"}}, script(1), 0, false, "reason not in when"},
		{"when holds always", model.Retry{Max: 1, When: []string{"zzz", "always"}}, timeout, 0, true, "always matches every reason"},
		{"when holds an unknown word only", model.Retry{Max: 1, When: []string{"zzz"}}, script(1), 0, false, "an unknown word matches nothing"},
		{"when timeout", model.Retry{Max: 1, When: []string{"job_execution_timeout"}}, timeout, 0, true, "reason in when"},
		{"exit_codes hit, when defaults to empty", model.Retry{Max: 1, ExitCodes: []int{137}}, script(137), 0, true, "code in exit_codes"},
		{"exit_codes miss, when defaults to empty", model.Retry{Max: 1, ExitCodes: []int{137}}, script(1), 0, false, "default when is [] when exit_codes is set"},
		{"exit_codes, timeout has no code", model.Retry{Max: 1, ExitCodes: []int{137}}, timeout, 0, false, "no code never matches"},
		{"exit_codes zero never matches no code", model.Retry{Max: 1, ExitCodes: []int{0}}, timeout, 0, false, "no code matches nothing, 0 included"},
		{"exit_codes, runner failure", model.Retry{Max: 1, ExitCodes: []int{137}}, system, 0, false, "no code never matches"},
		{"or: reason matches", model.Retry{Max: 1, When: []string{"runner_system_failure"}, ExitCodes: []int{137}}, system, 0, true, "when OR exit_codes"},
		{"or: code matches", model.Retry{Max: 1, When: []string{"runner_system_failure"}, ExitCodes: []int{137}}, script(137), 0, true, "when OR exit_codes"},
		{"or: neither matches", model.Retry{Max: 1, When: []string{"runner_system_failure"}, ExitCodes: []int{137}}, script(1), 0, false, "when OR exit_codes"},
		{"or: max still binds", model.Retry{Max: 1, When: []string{"always"}, ExitCodes: []int{137}}, script(137), 1, false, "max counts retries"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := retries(tc.r, tc.f, tc.done); got != tc.want {
				t.Errorf("retries(%+v, %+v, %d) = %t, want %t: %s", tc.r, tc.f, tc.done, got, tc.want, tc.why)
			}
		})
	}
}

func TestRetryingString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		r    Retrying
		want string
	}{
		{"with a code", Retrying{Attempt: 1, Max: 2, Failure: Failure{ScriptFailure, 137}}, "attempt 1 failed (script_failure, exit code 137), retrying (1 of 2)"},
		{"without a code", Retrying{Attempt: 2, Max: 3, Failure: Failure{Reason: RunnerSystemFailure}}, "attempt 2 failed (runner_system_failure), retrying (2 of 3)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.r.String(); got != tc.want {
				t.Errorf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}

type attemptLog struct {
	mu     sync.Mutex
	events []string
	seen   []Retrying
}

func (l *attemptLog) note(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, s)
}

func (l *attemptLog) retrying(r Retrying) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, r)
	l.events = append(l.events, fmt.Sprintf("retrying %d", r.Attempt))
}

func scripted(l *attemptLog, results ...error) (func(context.Context) error, func() int) {
	calls := 0

	run := func(context.Context) error {
		l.note(fmt.Sprintf("run %d", calls+1))
		err := results[min(calls, len(results)-1)]
		calls++

		return err
	}

	return run, func() int { return calls }
}

func TestAttempts(t *testing.T) {
	t.Parallel()

	fail := func(code int) error { return &JobFailure{Reason: ScriptFailure, ExitCode: code} }
	system := RunnerSystem(errors.New("zzz daemon"))
	tests := []struct {
		name       string
		p          JobPolicy
		results    []error
		wantEvents []string
		wantSeen   []Retrying
		wantLast   int
		why        string
	}{
		{
			name:       "success needs one run",
			p:          JobPolicy{Retry: model.Retry{Max: 2}},
			results:    []error{nil},
			wantEvents: []string{"run 1"},
			why:        "control: nothing to retry",
		},
		{
			name:       "no retry configured",
			results:    []error{fail(1)},
			wantEvents: []string{"run 1"},
			wantLast:   1,
			why:        "no max is one attempt",
		},
		{
			name:       "always failing runs max+1 times and returns the last error",
			p:          JobPolicy{Retry: model.Retry{Max: 2}},
			results:    []error{fail(11), fail(12), fail(13)},
			wantEvents: []string{"run 1", "retrying 1", "run 2", "retrying 2", "run 3"},
			wantSeen: []Retrying{
				{Attempt: 1, Max: 2, Failure: Failure{ScriptFailure, 11}},
				{Attempt: 2, Max: 2, Failure: Failure{ScriptFailure, 12}},
			},
			wantLast: 13,
			why:      "only the last attempt decides; the callback gets the failed attempt's own failure",
		},
		{
			name:       "passes on the last retry",
			p:          JobPolicy{Retry: model.Retry{Max: 2}},
			results:    []error{fail(1), fail(2), nil},
			wantEvents: []string{"run 1", "retrying 1", "run 2", "retrying 2", "run 3"},
			wantSeen: []Retrying{
				{Attempt: 1, Max: 2, Failure: Failure{ScriptFailure, 1}},
				{Attempt: 2, Max: 2, Failure: Failure{ScriptFailure, 2}},
			},
			why: "the job passes if the last attempt does",
		},
		{
			name:       "allow_failure does not stop the retries",
			p:          JobPolicy{AllowFailure: true, Retry: model.Retry{Max: 1}},
			results:    []error{fail(1), fail(2)},
			wantEvents: []string{"run 1", "retrying 1", "run 2"},
			wantSeen:   []Retrying{{Attempt: 1, Max: 1, Failure: Failure{ScriptFailure, 1}}},
			wantLast:   2,
			why:        "retry ignores allow_failure",
		},
		{
			name:       "allow_failure exit_codes does not stop the retries",
			p:          JobPolicy{AllowFailureExitCodes: []int{1}, Retry: model.Retry{Max: 1}},
			results:    []error{fail(1), nil},
			wantEvents: []string{"run 1", "retrying 1", "run 2"},
			wantSeen:   []Retrying{{Attempt: 1, Max: 1, Failure: Failure{ScriptFailure, 1}}},
			why:        "retry ignores allow_failure",
		},
		{
			name:       "when filter refuses the reason",
			p:          JobPolicy{Retry: model.Retry{Max: 2, When: []string{"runner_system_failure"}}},
			results:    []error{fail(1), nil},
			wantEvents: []string{"run 1"},
			wantLast:   1,
			why:        "script_failure is not in when",
		},
		{
			name:       "when filter takes the reason",
			p:          JobPolicy{Retry: model.Retry{Max: 2, When: []string{"runner_system_failure"}}},
			results:    []error{system, nil},
			wantEvents: []string{"run 1", "retrying 1", "run 2"},
			wantSeen:   []Retrying{{Attempt: 1, Max: 2, Failure: Failure{Reason: RunnerSystemFailure}}},
			why:        "runner_system_failure is in when",
		},
		{
			name:       "exit_codes retries on a listed code only",
			p:          JobPolicy{Retry: model.Retry{Max: 2, ExitCodes: []int{137}}},
			results:    []error{fail(137), fail(1), nil},
			wantEvents: []string{"run 1", "retrying 1", "run 2"},
			wantSeen:   []Retrying{{Attempt: 1, Max: 2, Failure: Failure{ScriptFailure, 137}}},
			wantLast:   1,
			why:        "the second code is not listed",
		},
		{
			name:       "unclassified error is never retried",
			p:          JobPolicy{Retry: model.Retry{Max: 2}},
			results:    []error{errors.New("zzz services are not implemented"), nil},
			wantEvents: []string{"run 1"},
			why:        "lead decision: services, no image and the like stay the environment's",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			l := &attemptLog{}
			run, calls := scripted(l, tc.results...)
			err := Attempts(t.Context(), tc.p, run, l.retrying)

			if diff := cmp.Diff(tc.wantEvents, l.events); diff != "" {
				t.Errorf("order of runs and callbacks (-want +got), %s:\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.wantSeen, l.seen, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("retrying calls (-want +got), %s:\n%s", tc.why, diff)
			}
			last := tc.results[min(calls(), len(tc.results))-1]
			if err != last {
				t.Errorf("err = %v, want the error of the last run %v (%s)", err, last, tc.why)
			}
			if tc.wantLast != 0 {
				if f, _ := FailureOf(err); f.ExitCode != tc.wantLast {
					t.Errorf("last exit code = %d, want %d (%s)", f.ExitCode, tc.wantLast, tc.why)
				}
			}
		})
	}
}

func TestAttemptsStopOnceTheContextIsDone(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l := &attemptLog{}
	failure := &JobFailure{Reason: ScriptFailure, ExitCode: 1}
	run := func(context.Context) error {
		l.note("run")
		cancel()

		return failure
	}

	err := Attempts(ctx, JobPolicy{Retry: model.Retry{Max: 5}}, run, l.retrying)
	if err != failure {
		t.Errorf("err = %v, want the failure of the run that saw the cancellation", err)
	}
	if diff := cmp.Diff([]string{"run"}, l.events); diff != "" {
		t.Errorf("events (-want +got), a canceled run must not be retried:\n%s", diff)
	}

	control := &attemptLog{}
	controlRun, _ := scripted(control, failure, failure, nil)
	if err := Attempts(t.Context(), JobPolicy{Retry: model.Retry{Max: 5}}, controlRun, control.retrying); err != nil {
		t.Errorf("control: err = %v, want nil", err)
	}
	if len(control.seen) != 2 {
		t.Errorf("control: %d retries, want 2: the same failure is retried while the context lives", len(control.seen))
	}
}

func TestAttemptsHandTheContextToEveryRun(t *testing.T) {
	t.Parallel()

	type key struct{}
	ctx := context.WithValue(t.Context(), key{}, "zzz")
	var got []any
	run := func(ctx context.Context) error {
		got = append(got, ctx.Value(key{}))

		return &JobFailure{Reason: ScriptFailure, ExitCode: 1}
	}

	_ = Attempts(ctx, JobPolicy{Retry: model.Retry{Max: 1}}, run, func(Retrying) {})
	if diff := cmp.Diff([]any{"zzz", "zzz"}, got); diff != "" {
		t.Errorf("context values seen by the runs (-want +got):\n%s", diff)
	}
}

func failureSchedule(t *testing.T, stages []string, specs []whenSpec, codes map[string][]int, failures map[string]error) map[string]JobStatus {
	t.Helper()

	g, plan := whenBuild(t, stages, specs, 1)
	for name, c := range codes {
		plan.Jobs[schedNode(t, g, name)].AllowFailureExitCodes = c
	}
	run := func(_ context.Context, node int) error { return failures[g.Nodes[node].Name] }
	st, err := whenSchedule(t, g, plan, run)
	if err != nil {
		t.Fatalf("Schedule error: %v", err)
	}

	return whenByName(g, st)
}

func TestScheduleAllowedFailureInTheAncestorAggregate(t *testing.T) {
	t.Parallel()

	abc := []string{"a", "b", "c"}
	dag := []string{}
	boom := &JobFailure{Reason: ScriptFailure, ExitCode: 1}
	tests := []struct {
		name  string
		specs []whenSpec
		codes map[string][]int
		fail  error
		want  map[string]JobStatus
		why   string
	}{
		{
			name: "stage: on_success runs, on_failure stays out",
			specs: []whenSpec{
				{name: "flaky", stage: "a", allowFailure: true},
				{name: "next", stage: "b"},
				{name: "cleanup", stage: "b", when: model.WhenOnFailure},
			},
			fail: boom,
			want: map[string]JobStatus{"flaky": JobFailedAllowed, "next": JobSucceeded, "cleanup": JobSkipped},
			why:  "an allowed failure is success in the aggregate",
		},
		{
			name: "stage control: a plain failure flips both",
			specs: []whenSpec{
				{name: "flaky", stage: "a"},
				{name: "next", stage: "b"},
				{name: "cleanup", stage: "b", when: model.WhenOnFailure},
			},
			fail: boom,
			want: map[string]JobStatus{"flaky": JobFailed, "next": JobSkipped, "cleanup": JobSucceeded},
			why:  "control: the same fixture without allow_failure",
		},
		{
			name: "DAG: on_success runs, on_failure stays out",
			specs: []whenSpec{
				{name: "flaky", stage: "a", needs: dag, allowFailure: true},
				{name: "next", stage: "b", needs: []string{"flaky"}},
				{name: "cleanup", stage: "b", needs: []string{"flaky"}, when: model.WhenOnFailure},
			},
			fail: boom,
			want: map[string]JobStatus{"flaky": JobFailedAllowed, "next": JobSucceeded, "cleanup": JobSkipped},
			why:  "an allowed failure is success in the aggregate",
		},
		{
			name: "DAG control: a plain failure flips both",
			specs: []whenSpec{
				{name: "flaky", stage: "a", needs: dag},
				{name: "next", stage: "b", needs: []string{"flaky"}},
				{name: "cleanup", stage: "b", needs: []string{"flaky"}, when: model.WhenOnFailure},
			},
			fail: boom,
			want: map[string]JobStatus{"flaky": JobFailed, "next": JobSkipped, "cleanup": JobSucceeded},
			why:  "control: the same fixture without allow_failure",
		},
		{
			name: "stage: always runs after an allowed failure",
			specs: []whenSpec{
				{name: "flaky", stage: "a", allowFailure: true},
				{name: "tail", stage: "b", when: model.WhenAlways},
			},
			fail: boom,
			want: map[string]JobStatus{"flaky": JobFailedAllowed, "tail": JobSucceeded},
			why:  "SPEC 13.2: always takes success",
		},
		{
			name: "exit_codes hit lets the descendant run",
			specs: []whenSpec{
				{name: "flaky", stage: "a"},
				{name: "next", stage: "b"},
				{name: "cleanup", stage: "b", when: model.WhenOnFailure},
			},
			codes: map[string][]int{"flaky": {1}},
			fail:  boom,
			want:  map[string]JobStatus{"flaky": JobFailedAllowed, "next": JobSucceeded, "cleanup": JobSkipped},
			why:   "code 1 is in the list",
		},
		{
			name: "exit_codes miss is a plain failure",
			specs: []whenSpec{
				{name: "flaky", stage: "a"},
				{name: "next", stage: "b"},
				{name: "cleanup", stage: "b", when: model.WhenOnFailure},
			},
			codes: map[string][]int{"flaky": {137}},
			fail:  boom,
			want:  map[string]JobStatus{"flaky": JobFailed, "next": JobSkipped, "cleanup": JobSucceeded},
			why:   "code 1 is not in the list",
		},
		{
			name: "exit_codes with no code is a plain failure",
			specs: []whenSpec{
				{name: "flaky", stage: "a"},
				{name: "next", stage: "b"},
			},
			codes: map[string][]int{"flaky": {1, 137}},
			fail:  &JobFailure{Reason: JobExecutionTimeout},
			want:  map[string]JobStatus{"flaky": JobFailed, "next": JobSkipped},
			why:   "a timeout reports no code",
		},
		{
			name: "allowed runner system failure is still failed",
			specs: []whenSpec{
				{name: "flaky", stage: "a", allowFailure: true},
				{name: "next", stage: "b"},
			},
			fail: RunnerSystem(errors.New("zzz daemon")),
			want: map[string]JobStatus{"flaky": JobFailed, "next": JobSkipped},
			why:  "ADR-0318 D7",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := failureSchedule(t, abc, tc.specs, tc.codes, map[string]error{"flaky": tc.fail})
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("statuses (-want +got), %s:\n%s", tc.why, diff)
			}
		})
	}
}

func TestScheduleUnplayedManualByTheFormOfAllowFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		af   model.AllowFailure
		want map[string]JobStatus
		why  string
	}{
		{
			name: "allow_failure true is ignored",
			af:   model.AllowFailure{Allowed: true},
			want: map[string]JobStatus{"gate": JobManual, "after": JobSucceeded, "tail": JobSucceeded},
			why:  "an unplayed manual with allow_failure: true does not block",
		},
		{
			name: "exit_codes form blocks",
			af:   model.AllowFailure{Allowed: true, ExitCodes: []int{137}},
			want: map[string]JobStatus{"gate": JobManual, "after": JobBlocked, "tail": JobBlocked},
			why:  "the exit_codes form does not unblock",
		},
		{
			name: "allow_failure false blocks",
			af:   model.AllowFailure{},
			want: map[string]JobStatus{"gate": JobManual, "after": JobBlocked, "tail": JobBlocked},
			why:  "control",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mk := func(name, stage string, when model.When, af model.AllowFailure) model.ResolvedJob {
				return model.ResolvedJob{
					Job: &model.Job{Name: name, Stage: stage}, Name: name, Included: true,
					EffectiveWhen: when, EffectiveAllowFailure: af,
				}
			}
			jobs := []model.ResolvedJob{
				mk("gate", "a", model.WhenManual, tc.af),
				mk("after", "b", model.WhenOnSuccess, model.AllowFailure{}),
				mk("tail", "c", model.WhenAlways, model.AllowFailure{}),
			}
			g := graph.Build(graph.ComposeStages([]string{"a", "b", "c"}), jobs)
			plan := Plan{Concurrency: 1, Jobs: JobPolicies(g, jobs)}

			st, err := whenSchedule(t, g, plan, func(context.Context, int) error { return nil })
			if err != nil {
				t.Fatalf("Schedule error: %v", err)
			}
			if diff := cmp.Diff(tc.want, whenByName(g, st)); diff != "" {
				t.Errorf("statuses (-want +got), %s:\n%s", tc.why, diff)
			}
		})
	}
}

func TestJobPoliciesMapsRetry(t *testing.T) {
	t.Parallel()

	jobs := []model.ResolvedJob{
		{Job: &model.Job{Retry: &model.Retry{Max: 2, When: []string{"script_failure"}, ExitCodes: []int{137}}}},
		{Job: &model.Job{}},
		{},
	}
	g := &graph.Graph{Nodes: []graph.Node{{Job: 2}, {Job: 0}, {Job: 1}}}

	got := JobPolicies(g, jobs)
	want := []model.Retry{{}, {Max: 2, When: []string{"script_failure"}, ExitCodes: []int{137}}, {}}
	if len(got) != len(want) {
		t.Fatalf("policies = %d, want %d", len(got), len(want))
	}
	for i := range got {
		if diff := cmp.Diff(want[i], got[i].Retry); diff != "" {
			t.Errorf("node %d: Retry (-want +got):\n%s", i, diff)
		}
	}
}
