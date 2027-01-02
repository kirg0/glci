package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

type MasterPassword struct {
	opts           LintOptions
	command        string
	nonInteractive bool
	term           secrets.Terminal
	agent          *agentUse

	ahead bool
	asked bool
	cred  secrets.Credential
	err   error
}

func NewMasterPassword(opts LintOptions, command string, nonInteractive bool, term secrets.Terminal) (*MasterPassword, error) {
	if command != "" && vars.InsideCI(vars.LookupIn(opts.Environ)) {
		return nil, secrets.ErrPasswordCommandInCI
	}

	return &MasterPassword{opts: opts, command: command, nonInteractive: nonInteractive, term: term, agent: useAgent(opts.Environ, opts.Agent)}, nil
}

// AskAhead runs before the screen opens: once it is drawn, neither a prompt nor a password command can have the terminal.
// A store or a configuration that does not load asks nothing, the run reports it
func (p *MasterPassword) AskAhead(ctx context.Context) {
	p.ahead = true
	root, err := fsguard.ProjectRoot(p.opts.Root)
	if err != nil {
		return
	}
	f, present, _, err := readSnapshot(ctx, root)
	if !present || (err != nil && !errors.Is(err, config.ErrSecretsSerial)) {
		return
	}
	p.ask(ctx, root, f)
}

func (p *MasterPassword) Wipe() { p.cred.Wipe() }

func (p *MasterPassword) ask(ctx context.Context, root string, f *secrets.File) {
	loaded, _, diags := loadConfig(ctx, root, p.opts)
	if !diags.IsEmpty() {
		return
	}
	p.asked = true
	p.cred, p.err = RunMasterPassword(ctx, p.command, loaded.Local.PasswordCommand, p.opts.Environ, p.nonInteractive, p.term, p.agent.keyFor(ctx, root, f))
}

func (p *MasterPassword) get(ctx context.Context, root string, f *secrets.File) (check.SecretsState, error) {
	st := check.SecretsState{StorePresent: true}
	if !p.asked && !p.ahead {
		p.ask(ctx, root, f)
	}
	// glci secrets passwd in another terminal leaves the key behind while the screen is open
	stale := len(p.cred.Key) > 0 && !f.Fits(p.cred.Key)
	if p.asked && !stale {
		return withCredential(st, secrets.Credential{
			Password: slices.Clone(p.cred.Password), Key: slices.Clone(p.cred.Key), Typed: p.cred.Typed,
		}), p.err
	}

	cred, err := RunMasterPassword(ctx, "", "", p.opts.Environ, true, nil, p.agent.keyFor(ctx, root, f))
	if p.ahead && errors.Is(err, secrets.ErrNoPassword) {
		err = fmt.Errorf("%w; it is asked before the screen opens, so start glci run again", err)
	}

	return withCredential(st, cred), err
}

func RunMasterPassword(ctx context.Context, flagCommand, localCommand string, environ []string, nonInteractive bool, term secrets.Terminal, agentKey func() []byte) (secrets.Credential, error) {
	return secrets.RunPassword(ctx, cmp.Or(flagCommand, localCommand), shellCommand, secrets.Sources{
		Lookup: vars.LookupIn(environ), Agent: agentKey, Terminal: term, Interactive: !nonInteractive,
	})
}

const passwordCommandWaitDelay = time.Second

func shellCommand(ctx context.Context, command string) ([]byte, error) {
	cmd := shell(ctx, command)
	cmd.WaitDelay = passwordCommandWaitDelay
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	var out wipingBuffer
	cmd.Stdout = &out

	if err := cmd.Run(); err != nil {
		clear(out.b)

		return nil, err
	}

	return out.b, nil
}

type wipingBuffer struct {
	b []byte
}

func (w *wipingBuffer) Write(p []byte) (int, error) {
	w.reserve(len(p))
	w.b = append(w.b, p...)

	return len(p), nil
}

// ReadFrom keeps io.Copy in os/exec from staging the password in a buffer of its own that nobody wipes
func (w *wipingBuffer) ReadFrom(r io.Reader) (int64, error) {
	var total int64
	for {
		w.reserve(512)
		n, err := r.Read(w.b[len(w.b):cap(w.b)])
		w.b = w.b[:len(w.b)+n]
		total += int64(n)
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

func (w *wipingBuffer) reserve(n int) {
	if cap(w.b)-len(w.b) >= n {
		return
	}
	grown := make([]byte, len(w.b), 2*cap(w.b)+n)
	copy(grown, w.b)
	clear(w.b)
	w.b = grown
}
