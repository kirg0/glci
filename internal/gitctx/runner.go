package gitctx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Runner interface {
	Run(ctx context.Context, dir string, args ...string) (stdout string, err error)
}

type StatusError struct {
	Args   []string
	Code   int
	Stderr string
}

func (e *StatusError) Error() string {
	msg := fmt.Sprintf("git %s: exit status %d", strings.Join(e.Args, " "), e.Code)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

// A grandchild holding the pipes would keep Wait forever. After a normal exit the limit is long: on a loaded machine glci itself
// reads the pipes late, and a short one turns an answer of git into an error. After a cancellation the budget of SPEC §25.1 is 2 s
const (
	exitWait   = 10 * time.Second
	cancelWait = time.Second
)

type CLI struct {
	Binary string
}

func (c CLI) Run(ctx context.Context, dir string, args ...string) (string, error) {
	binary := c.Binary
	if binary == "" {
		binary = "git"
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = exitWait
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	cmd.Stdin = nil
	var out, fail bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &fail

	done := make(chan error, 1)
	go func() { done <- cmd.Run() }()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		// The buffers still belong to the command if it is not done by then
		select {
		case err = <-done:
		case <-time.After(cancelWait):
			return "", fmt.Errorf("%s %s: %w", binary, strings.Join(args, " "), ctx.Err())
		}
	}
	if err == nil {
		return out.String(), nil
	}
	if ctx.Err() != nil {
		return out.String(), fmt.Errorf("%s %s: %w", binary, strings.Join(args, " "), ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.String(), &StatusError{
			Args:   append([]string(nil), args...),
			Code:   exit.ExitCode(),
			Stderr: oneLine(fail.String()),
		}
	}
	return out.String(), fmt.Errorf("%s %s: %w", binary, strings.Join(args, " "), err)
}

// Local reads only: a network command such as fetch --deepen needs GIT_SSH_COMMAND and proxies back, ADR-0154
func gitEnv(environ []string) []string {
	const (
		noPrompt = "GIT_TERMINAL_PROMPT=0"
		noLocks  = "GIT_OPTIONAL_LOCKS=0"
		noPager  = "GIT_PAGER=cat"
	)
	kept := make([]string, 0, len(environ)+3)
	for _, entry := range environ {
		if isGitVar(entry) {
			continue
		}
		kept = append(kept, entry)
	}
	return append(kept, noPrompt, noLocks, noPager)
}

func isGitVar(entry string) bool {
	name, _, ok := strings.Cut(entry, "=")
	if !ok {
		return false
	}
	const prefix = "GIT_"
	return len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix)
}

func status(err error) (int, bool) {
	var exit *StatusError
	if errors.As(err, &exit) {
		return exit.Code, true
	}
	return 0, false
}

func why(err error) string {
	var exit *StatusError
	if errors.As(err, &exit) {
		if exit.Stderr != "" {
			return exit.Stderr
		}
		return fmt.Sprintf("git exited with status %d", exit.Code)
	}
	return oneLine(err.Error())
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func firstLine(out string) string {
	if i := strings.IndexByte(out, '\n'); i >= 0 {
		out = out[:i]
	}
	return strings.TrimRight(out, "\r")
}
