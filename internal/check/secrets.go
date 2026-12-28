package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
)

const (
	fsPermsPrefix  = "fs:perms:"
	minSecretRunes = 8
	noStoreDetail  = "no .glci/secrets.enc"
)

func SecretChecks() []Check {
	return []Check{
		envCheck(SecPerms, nil, permsResources, runSecPerms),
		envCheck(SecMissing, []ID{SecStore}, nil, runSecMissing),
		envCheck(SecWeak, []ID{SecStore}, nil, runSecWeak),
		envCheck(SecLeak, nil, nil, runSecLeak),
	}
}

func (e *Env) storePath() string {
	return config.SecretsStorePath(e.opts.Root)
}

func permsResources(e *Env) []ResourceKey {
	if !e.opts.Secrets.StorePresent {
		return nil
	}

	return []ResourceKey{ResourceKey(fsPermsPrefix + e.storePath())}
}

func runSecPerms(ctx context.Context, e *Env) Result {
	switch {
	case !e.opts.Secrets.StorePresent:
		return notApplicable(noStoreDetail + ": no permissions to check")
	case e.opts.OwnerOnly == nil:
		return failed("no permission probe is configured for checks", "")
	}

	path := e.storePath()
	p, err := e.Resource(ctx, ResourceKey(fsPermsPrefix+path), func(pctx context.Context) (Probe, error) {
		type verdict struct {
			ok     bool
			detail string
		}
		v, err := within(pctx, func() (verdict, error) {
			ok, detail, err := e.opts.OwnerOnly(path)
			return verdict{ok, detail}, err
		})
		switch {
		case errors.Is(err, errors.ErrUnsupported):
			return Probe{Status: StatusSkip, Detail: err.Error()}, nil
		case err != nil:
			return Probe{Status: StatusFail, Detail: err.Error()}, nil
		case !v.ok:
			return Probe{Status: StatusWarn, Detail: v.detail}, nil
		default:
			return Probe{Status: StatusPass}, nil
		}
	})
	switch {
	case err != nil:
		return failed(path+" could not be probed: "+err.Error(), "")
	case p.Status == StatusSkip:
		return notApplicable("owner-only permissions are not checked on this system: " + p.Detail)
	case p.Status == StatusFail:
		return failed(p.Detail, "")
	case p.Status == StatusWarn:
		return Result{Status: StatusWarn, Detail: "secrets.enc is readable by others: " + p.Detail, Long: e.permsHint()}
	default:
		return passed("secrets.enc is readable by its owner only")
	}
}

func (e *Env) permsHint() string {
	if e.goos() == windowsGOOS {
		return "glci secrets rotate writes the store again with an ACL granting its owner only"
	}

	return "chmod 0600 " + config.DefaultDir + "/" + config.SecretsFileName
}

func (s SecretsState) present() []string {
	switch {
	case s.Vault != nil:
		return s.Vault.Names()
	case s.File != nil:
		return s.File.Names()
	default:
		return nil
	}
}

func runSecMissing(_ context.Context, e *Env) Result {
	sec := e.opts.Secrets
	if len(sec.Declared) == 0 {
		return notApplicable("config.yml declares no secrets")
	}

	have := sec.present()
	var missing []string
	typed := false
	needed := 0
	for _, name := range sec.Declared {
		if slices.Contains(sec.NotNeeded, name) {
			continue
		}
		needed++
		switch {
		case slices.Contains(have, name) || slices.Contains(missing, name):
		case slices.Contains(sec.Session, name):
			typed = true
		default:
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		pass := "every one of " + count(needed, "declared secret") + " is in secrets.enc"
		switch {
		case needed == 0:
			pass = "every declared secret is marked protected"
		case typed:
			pass += " or typed in this session"
		}
		if len(sec.NotNeeded) > 0 {
			pass += "; not needed on an unprotected ref: " + shortList(sec.NotNeeded)
		}

		return passed(pass)
	}

	return Result{
		Status: StatusNeedsInput,
		Detail: count(len(missing), "declared secret") + " missing from secrets.enc: " + shortList(missing),
		Long:   "missing: " + strings.Join(missing, ", ") + "\nset each with glci secrets set NAME",
		Fixes:  missingFixes(missing),
	}
}

func missingFixes(missing []string) []Fix {
	out := make([]Fix, 0, len(missing))
	for _, name := range missing {
		out = append(out, Fix{Kind: FixPromptSecret, Field: name, Label: name, Hint: "declared in config.yml secrets", Store: StoreSession})
	}

	return out
}

func runSecWeak(_ context.Context, e *Env) Result {
	sec := e.opts.Secrets
	if !sec.StorePresent || sec.File == nil {
		return notApplicable(noStoreDetail + ": no secrets to check")
	}

	floor := fmt.Sprintf("%d MiB", secrets.DefaultKDF().MemoryKiB/1024)
	var findings []string
	if kdf := sec.File.KDF(); kdf.MemoryKiB < secrets.DefaultKDF().MemoryKiB {
		findings = append(findings, fmt.Sprintf("the key is derived with %d MiB of Argon2id memory, under %s", kdf.MemoryKiB/1024, floor))
	}
	if sec.Vault == nil {
		if len(findings) == 0 {
			return passed("the Argon2id memory is at least " + floor + "; values not checked: secrets store is closed")
		}

		return Result{Status: StatusWarn, Detail: findings[0] + "; values not checked: secrets store is closed"}
	}

	weak, err := weakSecrets(sec.Vault)
	if err != nil {
		return failed(err.Error(), "")
	}
	if len(weak) > 0 {
		findings = append(findings, count(len(weak), "secret")+" mask unreliably, shorter than 8 characters or outside the base64 alphabet: "+shortList(weak))
	}
	if len(findings) == 0 {
		return passed("the Argon2id memory is at least " + floor + " and every secret masks reliably")
	}

	long := strings.Join(findings, "\n")
	if len(weak) > 0 {
		long += "\nweak: " + strings.Join(weak, ", ")
	}

	return Result{Status: StatusWarn, Detail: strings.Join(findings, "; "), Long: long}
}

// Names only: a value or any part of it never leaves this function
func weakSecrets(v *secrets.Vault) ([]string, error) {
	var weak []string
	for _, name := range v.Names() {
		s, _, err := v.Get(name)
		if err != nil {
			return nil, err
		}
		if utf8.RuneCount(s.Value) < minSecretRunes || !inMaskAlphabet(s.Value) {
			weak = append(weak, name)
		}
		clear(s.Value)
	}

	return weak, nil
}

func inMaskAlphabet(value []byte) bool {
	for _, c := range value {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '+', c == '/', c == '=', c == '-', c == '_':
		default:
			return false
		}
	}

	return true
}

func runSecLeak(_ context.Context, e *Env) Result {
	file := e.opts.ConfigFile
	if file == "" {
		return notApplicable("no " + config.DefaultDir + "/" + config.ConfigFileName + ": nothing to scan")
	}

	leaks := secrets.ScanLeaks(e.opts.ConfigSource)
	if len(leaks) == 0 {
		return passed("nothing in " + file + " looks like a secret")
	}

	short := make([]string, len(leaks))
	long := make([]string, len(leaks), len(leaks)+1)
	for i, l := range leaks {
		short[i] = fmt.Sprintf("%s:%d (%s)", file, l.Line, l.Kind)
		long[i] = fmt.Sprintf("%s:%d:%d: %s", file, l.Line, l.Column, l.Kind)
	}
	long = append(long, "move each value into the secret store with glci secrets set NAME and refer to it from "+file+" as @secret:NAME")

	return failed(count(len(leaks), "secret-like value")+": "+shortList(short), strings.Join(long, "\n"))
}

func runSecEgress(_ context.Context, e *Env) Result {
	sec := e.opts.Secrets
	if len(sec.Egress) == 0 {
		return notApplicable("config.yml sends no secret to a host")
	}

	var short, long []string
	if sec.AllowlistIgnored {
		long = append(long, "allow_secret_hosts of local.yml is ignored: whether git tracks the file is unknown")
	}
	unknownHost, unlisted, plain := false, false, false
	for _, eg := range sec.Egress {
		dest := eg.Host
		switch refusal := config.SecretRefusal(sec.AllowHosts, eg.Secret, eg.Addr); {
		case eg.Host == "":
			unknownHost, unlisted = true, true
			dest = config.RedactAddr(eg.Addr) + " (host unknown before expansion)"
		case refusal == config.EgressAllowed:
			continue
		case refusal == config.EgressPlainHTTP:
			plain = true
			dest += " (plain http)"
		default:
			unlisted = true
		}
		short = append(short, eg.Secret+" → "+dest)
		long = append(long, eg.Key+": "+eg.Secret+" → "+dest)
	}
	if len(short) == 0 {
		return passed("every one of " + count(len(sec.Egress), "secret destination") + " is in allow_secret_hosts of local.yml")
	}

	switch {
	case !unlisted:
	case sec.AllowlistIgnored:
		long = append(long, "allow_secret_hosts takes effect once git can confirm it does not track local.yml: run without --no-git where git answers")
	default:
		long = append(long, "allow each host under allow_secret_hosts.NAME in "+config.DefaultDir+"/"+config.LocalFileName)
	}
	if unknownHost {
		long = append(long, "write the address without variables or wildcards in its host so the allowlist can match it")
	}
	if plain {
		long = append(long, "a secret leaves over https only, plain http only to localhost or a loopback address: switch the address to https")
	}

	where := " outside allow_secret_hosts of local.yml: "
	switch {
	case !unlisted:
		where = " over plain http: "
	case plain:
		where = " outside allow_secret_hosts of local.yml or over plain http: "
	}

	return failed(count(len(short), "secret destination")+where+shortList(short), strings.Join(long, "\n"))
}
