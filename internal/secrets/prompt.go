package secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/term"
)

const EnvMasterPassword = "GLCI_MASTER_PASSWORD"

const passwordPrompt = "glci master password: "

var (
	ErrNoPassword          = errors.New("no master password: set GLCI_MASTER_PASSWORD or run glci in a terminal")
	ErrPasswordCommandInCI = errors.New("password command is refused under GITLAB_CI=true: set GLCI_MASTER_PASSWORD instead")
	ErrPasswordCommand     = errors.New("password command failed")
)

type CommandRunner func(ctx context.Context, command string) ([]byte, error)

type Terminal interface {
	IsTerminal() bool
	ReadPassword(prompt string) ([]byte, error)
}

func StdTerminal(ctx context.Context) Terminal {
	return stdTerminal{ctx: ctx}
}

func StdoutIsTerminal() bool {
	return term.IsTerminal(int(os.Stdout.Fd()))
}

type stdTerminal struct {
	ctx context.Context
}

func (stdTerminal) IsTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// The read itself cannot be interrupted: on cancellation the terminal gets its echo back and the reading goroutine is left to the exiting process
func (t stdTerminal) ReadPassword(prompt string) ([]byte, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := fmt.Fprint(os.Stderr, prompt); err != nil {
		return nil, err
	}
	fd := int(os.Stdin.Fd())
	state, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}
	type read struct {
		pw  []byte
		err error
	}
	done := make(chan read, 1)
	go func() {
		pw, err := term.ReadPassword(fd)
		done <- read{pw: pw, err: err}
	}()
	select {
	case r := <-done:
		_, _ = fmt.Fprintln(os.Stderr)

		return r.pw, r.err
	case <-t.ctx.Done():
		_ = term.Restore(fd, state)
		_, _ = fmt.Fprintln(os.Stderr)

		return nil, t.ctx.Err()
	}
}

// Reading commands never run password_command, SPEC §24.2, ADR-0023
func ReadingCommandPassword(lookup func(string) (string, bool), tty Terminal, interactive bool) ([]byte, error) {
	return envOrTerminal(lookup, tty, interactive)
}

func StorePassword(lookup func(string) (string, bool), tty Terminal, interactive bool) ([]byte, error) {
	pw, err := envOrTerminal(lookup, tty, interactive)
	if err == nil && pw == nil {
		return nil, ErrNoPassword
	}

	return pw, err
}

func RunPassword(ctx context.Context, command string, run CommandRunner, lookup func(string) (string, bool), tty Terminal, interactive bool) ([]byte, error) {
	if command == "" {
		return StorePassword(lookup, tty, interactive)
	}
	if v, ok := lookup("GITLAB_CI"); ok && v == "true" {
		return nil, ErrPasswordCommandInCI
	}

	out, err := run(ctx, command)
	if err != nil {
		clear(out)

		return nil, fmt.Errorf("%w: %w", ErrPasswordCommand, err)
	}
	pw := bytes.TrimSuffix(out, []byte("\n"))
	pw = bytes.TrimSuffix(pw, []byte("\r"))
	if len(pw) == 0 {
		clear(out)

		return nil, fmt.Errorf("%w: the command printed no password", ErrPasswordCommand)
	}

	return pw, nil
}

func envOrTerminal(lookup func(string) (string, bool), tty Terminal, interactive bool) ([]byte, error) {
	if v, ok := lookup(EnvMasterPassword); ok && v != "" {
		return []byte(v), nil
	}
	if !interactive || tty == nil || !tty.IsTerminal() {
		return nil, nil
	}

	pw, err := tty.ReadPassword(passwordPrompt)
	if err != nil {
		clear(pw)

		return nil, fmt.Errorf("cannot read the master password: %w", err)
	}
	if len(pw) == 0 {
		return nil, nil
	}

	return pw, nil
}
