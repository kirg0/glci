package exec

import (
	"errors"
	"fmt"
	"slices"
)

type FailureReason string

const (
	ScriptFailure            FailureReason = "script_failure"
	JobExecutionTimeout      FailureReason = "job_execution_timeout"
	RunnerSystemFailure      FailureReason = "runner_system_failure"
	MissingDependencyFailure FailureReason = "missing_dependency_failure"
)

// ExitCode 0 is no exit code: a failed process never exits 0, and a timed-out job reports none
type Failure struct {
	Reason   FailureReason
	ExitCode int
}

func (f Failure) String() string {
	if f.ExitCode == 0 {
		return string(f.Reason)
	}

	return fmt.Sprintf("%s, exit code %d", f.Reason, f.ExitCode)
}

type JobFailure struct {
	Reason   FailureReason
	ExitCode int
	Cause    error
}

func (e *JobFailure) Error() string {
	switch {
	case e.Cause != nil:
		return fmt.Sprintf("%v: %v", ErrJobFailed, e.Cause)
	case e.ExitCode == 0:
		return fmt.Sprintf("%v: %s", ErrJobFailed, e.reason())
	}

	return fmt.Sprintf("%v: exit code %d", ErrJobFailed, e.ExitCode)
}

func (e *JobFailure) reason() FailureReason {
	if e.Reason == "" {
		return ScriptFailure
	}

	return e.Reason
}

func (e *JobFailure) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrJobFailed}
	}

	return []error{ErrJobFailed, e.Cause}
}

type RunnerSystemError struct {
	Err error
}

func (e *RunnerSystemError) Error() string {
	return e.Err.Error()
}

func (e *RunnerSystemError) Unwrap() error {
	return e.Err
}

func RunnerSystem(err error) error {
	if err == nil {
		return nil
	}

	return &RunnerSystemError{Err: err}
}

func FailureOf(err error) (Failure, bool) {
	if jf, ok := errors.AsType[*JobFailure](err); ok {
		return Failure{Reason: jf.reason(), ExitCode: jf.ExitCode}, true
	}
	if errors.Is(err, ErrJobFailed) {
		return Failure{Reason: ScriptFailure}, true
	}
	if _, ok := errors.AsType[*RunnerSystemError](err); ok {
		return Failure{Reason: RunnerSystemFailure}, true
	}

	return Failure{}, false
}

// ADR-0318 D7: a runner system failure stays the environment's whatever allow_failure says
func failureAllowed(p JobPolicy, err error) bool {
	if !errors.Is(err, ErrJobFailed) {
		return false
	}
	if p.AllowFailure {
		return true
	}
	f, _ := FailureOf(err)

	return f.ExitCode != 0 && slices.Contains(p.AllowFailureExitCodes, f.ExitCode)
}

func jobStatus(p JobPolicy, err error) JobStatus {
	switch {
	case err == nil:
		return JobSucceeded
	case failureAllowed(p, err):
		return JobFailedAllowed
	}

	return JobFailed
}
