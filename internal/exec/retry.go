package exec

import (
	"context"
	"fmt"
	"slices"

	"github.com/kirg0/glci/internal/model"
)

const retryAlways = "always"

type Retrying struct {
	Attempt int
	Max     int
	Failure Failure
}

func (r Retrying) String() string {
	return fmt.Sprintf("attempt %d failed (%s), retrying (%d of %d)", r.Attempt, r.Failure, r.Attempt, r.Max)
}

// GitLab's AutoRetry RETRY_OVERRIDES: these reasons ignore retry:max
func retryOverrides() map[FailureReason]int {
	return map[FailureReason]int{
		MissingDependencyFailure: 0,
	}
}

func maxRetries(r model.Retry, reason FailureReason) int {
	if n, ok := retryOverrides()[reason]; ok {
		return n
	}

	return r.Max
}

// GitLab's AutoRetry: max counts retries, not runs; when and exit_codes share it
func retries(r model.Retry, f Failure, done int) bool {
	if done >= maxRetries(r, f.Reason) {
		return false
	}
	when := r.When
	if when == nil && r.ExitCodes == nil {
		when = []string{retryAlways}
	}
	if slices.Contains(when, retryAlways) || slices.Contains(when, string(f.Reason)) {
		return true
	}

	return f.ExitCode != 0 && slices.Contains(r.ExitCodes, f.ExitCode)
}

// Ignores allow_failure, as GitLab does
func Attempts(ctx context.Context, p JobPolicy, run func(context.Context) error, retrying func(Retrying)) error {
	for done := 0; ; done++ {
		err := run(ctx)
		if err == nil || ctx.Err() != nil {
			return err
		}
		f, ok := FailureOf(err)
		if !ok || !retries(p.Retry, f, done) {
			return err
		}
		retrying(Retrying{Attempt: done + 1, Max: p.Retry.Max, Failure: f})
	}
}
