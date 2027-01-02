package check

import (
	"context"
	"errors"
	"fmt"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
)

const (
	MasterPasswordField = "@master_password"
	SecretsPermsField   = "@secrets_perms"
)

type SecretsState struct {
	StorePresent bool
	Password     []byte
	Key          []byte
	Typed        bool
	FormPassword bool
	AgentErr     error
	Declared     []string
	Session      []string
	NotNeeded    []string
	File         *secrets.File
	Vault        *secrets.Vault
	Err          error

	Egress           []config.SecretEgress
	AllowHosts       map[string][]string
	AllowlistIgnored bool
	// Already part of AllowHosts
	SessionHosts map[string][]string
	Moved        []string
}

func (s *SecretsState) Wipe() {
	clear(s.Password)
	clear(s.Key)
	s.Password, s.Key = nil, nil
	if s.Vault != nil {
		s.Vault.Wipe()
		s.Vault = nil
	}
}

// inc.remote has no static edge: it needs the store only under the http strategy, per include
func ConnectionChecks() []Check {
	return []Check{
		connectionCheck(SecStore, nil, runSecStore),
		withResources(connectionCheck(RegAuth, []ID{SecStore}, runRegAuth), regAuthResources),
		withResources(connectionCheck(RegRatelimit, nil, runRegRatelimit), regRatelimitResources),
		connectionCheck(SecEgress, nil, runSecEgress),
	}
}

func withResources(c Check, resources func(*Env) []ResourceKey) Check {
	c.Resources = resources

	return c
}

func connectionCheck(id ID, deps []ID, run func(context.Context, *Env) Result) Check {
	s, ok := Find(id)
	if !ok {
		s = Spec{ID: id}
	}

	return Check{Spec: s, DependsOn: deps, Run: run}
}

func runSecStore(_ context.Context, e *Env) Result {
	sec := e.opts.Secrets
	switch {
	case !sec.StorePresent:
		return Result{Status: StatusSkip, Reason: SkipReasonNotApplicable, Detail: "no .glci/secrets.enc: nothing to open"}
	case errors.Is(sec.Err, secrets.ErrWrongPassword) && sec.FormPassword:
		return Result{
			Status: StatusNeedsInput,
			Detail: "wrong master password",
			Long:   "type the master password again or set GLCI_MASTER_PASSWORD",
			Fixes:  []Fix{passwordFix()},
		}
	case errors.Is(sec.Err, secrets.ErrRollback):
		return failed(sec.Err.Error(), "a file restored on purpose is accepted once "+config.SecretsSerialFileName+" is deleted from "+config.DefaultDir)
	case errors.Is(sec.Err, secrets.ErrNoPassword):
		return failed(sec.Err.Error(), "glci run also takes it from --password-command or password_command in "+config.DefaultDir+"/"+config.LocalFileName)
	case sec.Err != nil:
		return failed(sec.Err.Error(), "")
	case sec.Vault == nil:
		res := Result{
			Status: StatusNeedsInput,
			Detail: "secrets store is locked: master password not provided",
			Long:   "set GLCI_MASTER_PASSWORD or run in a terminal",
		}
		if e.opts.Prompt {
			res.Fixes = []Fix{passwordFix()}
		}

		return res
	default:
		return passed(fmt.Sprintf("secrets.enc opens: %s, serial %d", count(len(sec.Vault.Names()), "secret"), sec.Vault.Serial()))
	}
}

func passwordFix() Fix {
	return Fix{Kind: FixPromptSecret, Field: MasterPasswordField, Label: "master password", Store: StoreSession}
}
