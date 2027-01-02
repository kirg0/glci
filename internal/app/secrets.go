package app

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

const (
	MasterPasswordField = check.MasterPasswordField
	SecretsPermsField   = check.SecretsPermsField
	EgressAllow         = check.EgressAllow
	EgressRefuse        = check.EgressRefuse
	LeakMove            = check.LeakMove
	LeakNameField       = check.LeakNameField
)

func ParseEgressField(field string) (secret, host string, ok bool) {
	return check.ParseEgressField(field)
}

type SessionSecrets struct {
	Password []byte
	Save     []SessionSecret
	Saved    []string
}

type SessionSecret struct {
	Name  string
	Value []byte
}

func MasterPasswordFor(root string, environ []string, nonInteractive bool, term secrets.Terminal, agentKey func() []byte) (check.SecretsState, error) {
	present, err := config.SecretsStorePresent(root)
	if err != nil || !present {
		return check.SecretsState{}, err
	}

	cred, err := secrets.ReadingCommandPassword(secrets.Sources{
		Lookup: vars.LookupIn(environ), Agent: agentKey, Terminal: term, Interactive: !nonInteractive,
	})

	return withCredential(check.SecretsState{StorePresent: true}, cred), err
}

func withCredential(st check.SecretsState, cred secrets.Credential) check.SecretsState {
	st.Password, st.Key, st.Typed = cred.Password, cred.Key, cred.Typed

	return st
}

// The input form is the no-echo slot of SPEC §6.4: a password from the environment and a key of the agent still come first
func checkPassword(root string, environ []string, flags CheckFlags, term secrets.Terminal, agentKey func() []byte) (check.SecretsState, error) {
	st, err := MasterPasswordFor(root, environ, flags.NonInteractive, term, agentKey)
	if err != nil || !st.StorePresent || len(st.Password) > 0 || len(st.Key) > 0 {
		return st, err
	}
	if flags.Session != nil && flags.Prompt && !flags.NonInteractive && len(flags.Session.Password) > 0 {
		st.Password, st.FormPassword = slices.Clone(flags.Session.Password), true
	}

	return st, nil
}

func SecretsStorePresent(opts LintOptions) bool {
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return false
	}
	present, err := config.SecretsStorePresent(root)

	return err == nil && present
}

func restrictStore(opts LintOptions) errs.List {
	var warnings errs.List
	root, err := fsguard.ProjectRoot(opts.Root)
	if err == nil {
		err = config.RestrictToOwner(config.SecretsStorePath(root))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		warnings.Addf(string(check.SecPerms), errs.Position{}, "permissions of %s/%s are not changed: %s", config.DefaultDir, config.SecretsFileName, oneLine(err.Error()))
	}

	return warnings
}

// The form writes nothing until the store is open: a value typed before the password stays in the session
func saveSession(ctx context.Context, root string, v *secrets.Vault, s *SessionSecrets) errs.List {
	var warnings errs.List
	if s == nil || v == nil {
		return warnings
	}
	now := time.Now().UTC()
	var entries []namedSecret
	var names []string
	for _, e := range s.Save {
		if !slices.Contains(s.Saved, e.Name) {
			entries = append(entries, namedSecret{name: e.Name, secret: secrets.Secret{Value: e.Value, Updated: now}})
			names = append(names, e.Name)
		}
	}
	if len(entries) == 0 {
		return warnings
	}
	err := saveSecrets(ctx, root, v, false, entries)
	_, marked := errors.AsType[serialMarkError](err)
	switch {
	case marked:
		warnings.Addf(string(check.SecStore), errs.Position{}, "saved %s to secrets.enc, but the %s mark is not updated: %s", strings.Join(names, ", "), config.SecretsSerialFileName, err)
	case err != nil:
		warnings.Addf(string(check.SecStore), errs.Position{}, "cannot save %s to secrets.enc, kept for this session only: %s", strings.Join(names, ", "), err)
		return warnings
	}
	s.Saved = append(s.Saved, names...)

	return warnings
}

func askedNames(vs []vars.Var) []string {
	var out []string
	for _, v := range vs {
		if v.Source == vars.SourceAsked {
			out = append(out, v.Name)
		}
	}

	return out
}

// Level 4 of SPEC §11.1; a value that does not open is left to sec.weak, which reports it
func vaultVars(v *secrets.Vault) []vars.Var {
	if v == nil {
		return nil
	}
	names := v.Names()
	out := make([]vars.Var, 0, len(names))
	for _, name := range names {
		s, ok, err := v.Get(name)
		if err != nil || !ok {
			continue
		}
		out = append(out, vars.Var{
			Name:   name,
			Value:  string(s.Value),
			Masked: true,
			Level:  vars.LevelSecret,
			Source: vars.SourceSecrets,
			Origin: config.SecretsFileName,
		})
		clear(s.Value)
	}

	return out
}

// The store stays closed for these: its names are readable without the password
func secretPlaceholders(names []string, cfg config.Config) []vars.Var {
	var out []vars.Var
	for _, name := range declaredSecrets(cfg) {
		if !slices.Contains(names, name) {
			continue
		}
		out = append(out, vars.Var{
			Name:     name,
			Value:    vars.MaskText,
			Masked:   true,
			Withheld: true,
			Level:    vars.LevelSecret,
			Source:   vars.SourceSecrets,
			Origin:   config.SecretsFileName,
		})
	}

	return out
}

func fromFormSecret(v vars.Var) bool {
	return v.Source == vars.SourceAsked && v.Masked
}

func typedSecrets(list []vars.Var) map[string][]byte {
	var out map[string][]byte
	for _, v := range list {
		if !fromFormSecret(v) {
			continue
		}
		if out == nil {
			out = map[string][]byte{}
		}
		out[v.Name] = []byte(v.Value)
	}

	return out
}

func withoutFormSecrets(list []vars.Var) []vars.Var {
	out := slices.Clone(list)
	for i, v := range out {
		if fromFormSecret(v) {
			out[i].Value, out[i].Withheld = vars.MaskText, true
		}
	}

	return out
}

type passwordSource func(root string, f *secrets.File) (check.SecretsState, error)

// The format is checked before the password is asked: a file that does not parse needs none
func openSecretsFor(ctx context.Context, root string, declared []string, agent *agentUse, password passwordSource) (st check.SecretsState, err error) {
	st.Declared = declared
	f, present, known, err := readSnapshot(ctx, root)
	var serialErr error
	if errors.Is(err, config.ErrSecretsSerial) {
		serialErr, err = err, nil
	}
	_, locked := errors.AsType[secretsLockError](err)
	switch {
	case !present, locked:
		return st, err
	case err != nil:
		st.StorePresent, st.Err = true, err
		return st, nil
	}

	st.StorePresent = true
	pw, err := password(root, f)
	defer pw.Wipe()
	defer func() { st.AgentErr = agent.failure() }()
	switch {
	case IsSecretStoreError(err):
		st.File, st.Err = f, err
		return st, nil
	case err != nil:
		return st, err
	}
	st.File, st.FormPassword = f, pw.FormPassword
	// The key was taken for a file that has been rewritten since: no password, not a wrong one
	if len(pw.Password) == 0 && !f.Fits(pw.Key) {
		return st, nil
	}
	if serialErr != nil {
		st.Err = serialErr
		return st, nil
	}
	st.Vault, st.Err = openVault(f, secrets.Credential{Password: pw.Password, Key: pw.Key}, known)
	if st.Vault != nil && (pw.Typed || pw.FormPassword) {
		agent.keep(ctx, root, st.Vault)
	}

	return st, nil
}

func declaredSecrets(cfg config.Config) []string {
	names := make([]string, 0, len(cfg.Secrets))
	for _, s := range cfg.Secrets {
		names = append(names, s.Name)
	}

	return names
}

func withEgress(st *check.SecretsState, loaded config.Result, asked map[string][]string) {
	st.Egress = loaded.Config.SecretEgress()
	st.AllowHosts = loaded.Local.AllowSecretHosts
	st.AllowlistIgnored = loaded.AllowSecretHostsIgnored
	st.SessionHosts = asked
}

func StdTerminal(ctx context.Context) secrets.Terminal {
	return secrets.StdTerminal(ctx)
}
