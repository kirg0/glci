package app

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/agent"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

const (
	minAgentTTL = time.Minute
	maxAgentTTL = 24 * time.Hour
)

var errAgentInCI = errors.New("glci agent start is refused under GITLAB_CI=true: set GLCI_MASTER_PASSWORD instead")

// KeyAgent keeps the keys of stores between commands. Key returns nil without an error when it has none
type KeyAgent interface {
	Key(ctx context.Context, id [32]byte) ([]byte, error)
	Keep(ctx context.Context, id [32]byte, key []byte) error
}

type AgentState = agent.Status

func AgentDir(environ []string) (string, error) {
	return agent.Dir(runtime.GOOS, func(name string) (string, bool) {
		for _, entry := range environ {
			if namesEnv(entry, name) {
				_, value, _ := strings.Cut(entry, "=")

				return value, true
			}
		}

		return "", false
	})
}

func namesEnv(entry, name string) bool {
	given, _, ok := strings.Cut(entry, "=")
	if runtime.GOOS == "windows" {
		return ok && strings.EqualFold(given, name)
	}

	return ok && given == name
}

func AgentAt(dir string) KeyAgent { return agent.New(dir) }

func ParseAgentTTL(text string) (time.Duration, error) {
	ttl, err := time.ParseDuration(text)
	if err != nil || ttl < minAgentTTL || ttl > maxAgentTTL {
		return 0, fmt.Errorf("invalid value %q for --ttl: a duration from 1m to 24h, for example 8h", text)
	}

	return ttl, nil
}

func refuseAgentInCI(environ []string) error {
	if vars.InsideCI(vars.LookupIn(environ)) {
		return errAgentInCI
	}

	return nil
}

func ServeAgent(ctx context.Context, environ []string, dir string, ttl time.Duration, ready func(AgentState)) error {
	if err := refuseAgentInCI(environ); err != nil {
		return err
	}

	return agent.Serve(ctx, agent.Options{Dir: dir, TTL: ttl}, ready)
}

// SpawnAgent returns the line the new agent printed, or the state of the one that already runs and no line
func SpawnAgent(ctx context.Context, environ []string, dir string, ttl time.Duration) (line string, already AgentState, err error) {
	if err := refuseAgentInCI(environ); err != nil {
		return "", AgentState{}, err
	}
	already, running, err := AgentStatus(ctx, dir)
	if err != nil || running {
		return "", already, err
	}
	passed := slices.DeleteFunc(slices.Clone(environ), func(entry string) bool { return namesEnv(entry, secrets.EnvMasterPassword) })
	line, err = agent.Spawn(ctx, dir, passed, []string{"agent", "start", "--foreground", "--ttl", ttl.String()})
	if err != nil {
		// Another glci agent start can have been faster
		if already, running, _ = AgentStatus(ctx, dir); running {
			return "", already, nil
		}
	}

	return line, AgentState{}, err
}

func AgentStatus(ctx context.Context, dir string) (st AgentState, running bool, err error) {
	st, err = agent.New(dir).Status(ctx)
	running, err = agentAnswer(err)

	return st, running, err
}

func StopAgent(ctx context.Context, dir string) (running bool, err error) {
	return agentAnswer(agent.New(dir).Stop(ctx))
}

func agentAnswer(err error) (running bool, _ error) {
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, agent.ErrNotRunning):
		return false, nil
	default:
		return false, fmt.Errorf("cannot use the glci agent: %w", err)
	}
}

// agentUse is the agent as one command sees it: after the first failure nothing more is asked of it or given to it
type agentUse struct {
	agent KeyAgent
	told  func(error)
	err   error
}

func useAgent(environ []string, a KeyAgent) *agentUse {
	if a == nil || vars.InsideCI(vars.LookupIn(environ)) {
		return nil
	}

	return &agentUse{agent: a}
}

func (u *agentUse) failure() error {
	if u == nil {
		return nil
	}

	return u.err
}

func (u *agentUse) fail(ctx context.Context, err error) {
	if err == nil || ctx.Err() != nil {
		return
	}
	u.err = err
	if u.told != nil {
		u.told(err)
	}
}

func (u *agentUse) keyFor(ctx context.Context, root string, f *secrets.File) func() []byte {
	if u == nil {
		return nil
	}

	return func() []byte {
		if u.err != nil {
			return nil
		}
		key, err := u.agent.Key(ctx, f.KeyID(fsguard.RealRoot(root)))
		u.fail(ctx, err)
		if err != nil || !f.Fits(key) {
			clear(key)

			return nil
		}

		return key
	}
}

func (u *agentUse) keep(ctx context.Context, root string, v *secrets.Vault) {
	if u == nil || u.err != nil {
		return
	}
	u.fail(ctx, u.agent.Keep(ctx, v.KeyID(fsguard.RealRoot(root)), v.Key()))
}

func agentWarning(err error) errs.Error {
	return errs.New(string(check.SecStore), errs.Position{}, "the glci agent is not used: "+oneLine(err.Error()))
}
