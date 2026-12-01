package exec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const DefaultAfterScriptTimeout = 5 * time.Minute

type Stages struct {
	Script            []string
	AfterScript       []string
	AfterTimeout      time.Duration
	IgnoreAfterErrors bool
}

type Outcome struct {
	ScriptCode    int
	AfterRan      bool
	AfterCode     int
	AfterTimedOut bool
	Failed        bool
	Warnings      []error
}

func RunStages(ctx context.Context, s Session, st Stages) (Outcome, error) {
	var out Outcome

	code, err := s.Run(ctx, PhaseScript, st.Script)
	out.ScriptCode = code
	out.Failed = code != 0
	if err != nil {
		out.Failed = true
		return out, err
	}
	if err := ctx.Err(); err != nil {
		out.Failed = true
		return out, fmt.Errorf("job ended before %s: %w", PhaseAfter, err)
	}
	if len(st.AfterScript) == 0 {
		return out, nil
	}

	timeout := st.AfterTimeout
	if timeout <= 0 {
		timeout = DefaultAfterScriptTimeout
	}
	afterCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out.AfterRan = true
	code, err = s.Run(afterCtx, PhaseAfter, st.AfterScript)
	out.AfterCode = code
	if jobErr := ctx.Err(); err != nil && jobErr != nil {
		out.Failed = true
		return out, fmt.Errorf("job ended during %s: %w", PhaseAfter, errors.Join(jobErr, err))
	}

	var afterErr error
	switch {
	case err != nil && errors.Is(afterCtx.Err(), context.DeadlineExceeded):
		out.AfterTimedOut = true
		afterErr = fmt.Errorf("%s timed out after %s: %w", PhaseAfter, timeout, err)
	case err != nil:
		afterErr = err
	case code != 0:
		afterErr = fmt.Errorf("exit code %d", code)
	}
	if afterErr == nil {
		return out, nil
	}

	if st.IgnoreAfterErrors {
		out.Warnings = append(out.Warnings, fmt.Errorf("after_script failed, but job will continue unaffected: %w", afterErr))
	} else {
		out.Failed = true
	}

	return out, nil
}

const afterScriptTimeoutVar = "RUNNER_AFTER_SCRIPT_TIMEOUT"

func AfterScriptTimeout(raw string, remaining time.Duration) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return DefaultAfterScriptTimeout, nil
	}

	d, err := time.ParseDuration(raw)
	switch {
	case err != nil:
		return DefaultAfterScriptTimeout, fmt.Errorf("ignoring malformed %s timeout: %s", afterScriptTimeoutVar, raw)
	case d < 0:
		return DefaultAfterScriptTimeout, fmt.Errorf("ignoring relative %s timeout: %s", afterScriptTimeoutVar, raw)
	case d == 0:
		return DefaultAfterScriptTimeout, nil
	case remaining > 0 && d > remaining:
		return d, fmt.Errorf("%s timeout: %s is longer than job timeout. Setting to job timeout", afterScriptTimeoutVar, raw)
	}

	return d, nil
}

func AfterScriptIgnoreErrors(raw string) bool {
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return true
	}

	return v
}
