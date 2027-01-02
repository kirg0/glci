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

type Credential struct {
	Password []byte
	Key      []byte
	Typed    bool
}

func (c *Credential) Wipe() {
	clear(c.Password)
	clear(c.Key)
	*c = Credential{}
}

type Sources struct {
	Lookup      func(string) (string, bool)
	Agent       func() []byte
	Terminal    Terminal
	Interactive bool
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
func ReadingCommandPassword(from Sources) (Credential, error) {
	return from.credential()
}

func StorePassword(from Sources) (Credential, error) {
	cred, err := from.credential()
	if err == nil && len(cred.Password) == 0 && len(cred.Key) == 0 {
		return Credential{}, ErrNoPassword
	}

	return cred, err
}

func RunPassword(ctx context.Context, command string, run CommandRunner, from Sources) (Credential, error) {
	if command == "" {
		return StorePassword(from)
	}
	if v, ok := from.Lookup("GITLAB_CI"); ok && v == "true" {
		return Credential{}, ErrPasswordCommandInCI
	}

	out, err := run(ctx, command)
	if err != nil {
		clear(out)

		return Credential{}, fmt.Errorf("%w: %w", ErrPasswordCommand, err)
	}
	pw := bytes.TrimSuffix(out, []byte("\n"))
	pw = bytes.TrimSuffix(pw, []byte("\r"))
	if len(pw) == 0 {
		clear(out)

		return Credential{}, fmt.Errorf("%w: the command printed no password", ErrPasswordCommand)
	}

	return Credential{Password: pw}, nil
}

func (s Sources) credential() (Credential, error) {
	if v, ok := s.Lookup(EnvMasterPassword); ok && v != "" {
		return Credential{Password: []byte(v)}, nil
	}
	if s.Agent != nil {
		if key := s.Agent(); len(key) > 0 {
			return Credential{Key: key}, nil
		}
	}
	if !s.Interactive || s.Terminal == nil || !s.Terminal.IsTerminal() {
		return Credential{}, nil
	}

	pw, err := s.Terminal.ReadPassword(passwordPrompt)
	if err != nil {
		clear(pw)

		return Credential{}, fmt.Errorf("cannot read the master password: %w", err)
	}
	if len(pw) == 0 {
		return Credential{}, nil
	}

	return Credential{Password: pw, Typed: true}, nil
}
