package config

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

const configVersion = 1

func validateConfig(cfg Config, keys Keys, d *Diags) {
	validateVersion(cfg, keys, d)
	validateGitLab(cfg, keys, d)
	validateIncludes(cfg, keys, d)
	validateSecrets(cfg, keys, d)
	validateRuntime(cfg, keys, d)
	validateTemplate(cfg, keys, d)
	validateChecks(cfg, keys, d)
	validateIgnoreVars(cfg, keys, d)
}

func validateVersion(cfg Config, keys Keys, d *Diags) {
	if cfg.Version != 0 && cfg.Version != configVersion {
		d.Errors.Add(diag(keys.Pos("version"),
			"unsupported configuration version %d, this release reads version %d", cfg.Version, configVersion))
	}
}

func validateGitLab(cfg Config, keys Keys, d *Diags) {
	limits := cfg.GitLab.Limits
	if limits.CIMaxIncludes < 0 {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.ci_max_includes"), "gitlab.limits.ci_max_includes must not be negative"))
	}
	if negative(limits.CINeedsSizeLimit) {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.ci_needs_size_limit"), "gitlab.limits.ci_needs_size_limit must not be negative"))
	}
	if limits.CIMaxTotalYAMLSizeBytes < 0 {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.ci_max_total_yaml_size_bytes"),
			"gitlab.limits.ci_max_total_yaml_size_bytes must not be negative"))
	}
	if negative(limits.DotenvVariables) {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.dotenv_variables"), "gitlab.limits.dotenv_variables must not be negative"))
	}
	if negative(limits.DotenvSize) {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.dotenv_size"), "gitlab.limits.dotenv_size must not be negative"))
	}
	if limits.MaxArtifactsSize < 0 {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.max_artifacts_size"), "gitlab.limits.max_artifacts_size must not be negative"))
	}
	if limits.MaxYAMLSizeBytes < 0 {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.max_yaml_size_bytes"), "gitlab.limits.max_yaml_size_bytes must not be negative"))
	}
	if limits.MaxYAMLDepth < 0 {
		d.Errors.Add(diag(keys.Pos("gitlab.limits.max_yaml_depth"), "gitlab.limits.max_yaml_depth must not be negative"))
	}
}

func negative[T int | int64](limit *T) bool {
	return limit != nil && *limit < 0
}

func validateIncludes(cfg Config, keys Keys, d *Diags) {
	for i, inc := range cfg.Includes {
		at := fmt.Sprintf("includes[%d]", i)
		if inc.Match == "" {
			d.Errors.Add(diag(keys.Pos(at), "an include rule needs a match"))
		}
		if inc.Strategy != "" && !inc.Strategy.Valid() {
			d.Errors.Add(diag(keys.Pos(at+".strategy"),
				"unknown include strategy %q, expected one of %s", string(inc.Strategy), oneOf(Strategies())))

			continue
		}
		validateStrategyFields(inc, keys, at, d)
	}
}

func (s Strategy) fields() (required, read []string) {
	switch s {
	case StrategyLocalFile:
		return []string{"path"}, []string{"path"}
	case StrategyHTTP:
		return nil, []string{"headers", "token_secret", "tls"}
	case StrategyGitLabAPI:
		return []string{"url"}, []string{"url", "token_secret"}
	case StrategyProxy:
		return []string{"proxy"}, []string{"proxy", "token_secret"}
	case StrategyMirror:
		return []string{"url"}, []string{"url", "headers", "token_secret"}
	case StrategyPinned:
		return []string{"file", "sha256"}, []string{"file", "sha256"}
	case StrategySkip:
		return nil, []string{"reason"}
	default:
		return nil, nil
	}
}

func (inc Include) field(name string) string {
	switch name {
	case "path":
		return inc.Path
	case "url":
		return inc.URL
	case "proxy":
		return inc.Proxy
	case "file":
		return inc.File
	case "sha256":
		return inc.SHA256
	default:
		return ""
	}
}

func validateStrategyFields(inc Include, keys Keys, at string, d *Diags) {
	strategy := inc.Strategy
	if strategy == "" {
		strategy = StrategyDirect
	}
	required, read := strategy.fields()
	for _, name := range []string{"path", "url", "token_secret", "headers", "tls", "proxy", "file", "sha256", "reason"} {
		if keys.Has(at+"."+name) && !slices.Contains(read, name) {
			d.Errors.Add(diag(keys.Pos(at+"."+name), "%s.%s is not read by strategy %q", at, name, string(strategy)))
		}
	}
	for _, name := range required {
		if strings.TrimSpace(inc.field(name)) == "" {
			pos := keys.Pos(at)
			if keys.Has(at + "." + name) {
				pos = keys.Pos(at + "." + name)
			}
			d.Errors.Add(diag(pos, "%s.%s is required by strategy %q", at, name, string(strategy)))
		}
	}
	if slices.Contains(read, "url") && inc.URL != "" && !webURL(inc.URL, "http", "https") {
		d.Errors.Add(diag(keys.Pos(at+".url"), "%s.url must be an http or https URL with a host, got %q", at, RedactAddr(inc.URL)))
	}
	if slices.Contains(read, "proxy") && inc.Proxy != "" {
		switch u, err := url.Parse(inc.Proxy); {
		case err == nil && u.User != nil:
			d.Errors.Add(diag(keys.Pos(at+".proxy"), "%s.proxy must not carry a user or a password: the credentials come from token_secret", at))
		case !webURL(inc.Proxy, "http", "https", "socks5"):
			d.Errors.Add(diag(keys.Pos(at+".proxy"), "%s.proxy must be an http, https or socks5 URL with a host, got %q", at, RedactAddr(inc.Proxy)))
		}
	}
	if slices.Contains(read, "sha256") && inc.SHA256 != "" && !sha256Hex(inc.SHA256) {
		d.Errors.Add(diag(keys.Pos(at+".sha256"), "%s.sha256 must be 64 hexadecimal digits", at))
	}
}

func webURL(addr string, schemes ...string) bool {
	u, err := url.Parse(addr)

	return err == nil && slices.Contains(schemes, u.Scheme) && u.Hostname() != ""
}

func sha256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}

	return strings.Trim(strings.ToLower(s), "0123456789abcdef") == ""
}

// No message here repeats a name it refuses: a token is easily written where its name belongs, and output is kept in logs
func validateSecrets(cfg Config, keys Keys, d *Diags) {
	declared := make(map[string]int, len(cfg.Secrets))
	for i, s := range cfg.Secrets {
		at := fmt.Sprintf("secrets[%d]", i)
		switch first, seen := declared[s.Name]; {
		case s.Name == "":
			pos := keys.Pos(at)
			if keys.Has(at + ".name") {
				pos = keys.Pos(at + ".name")
			}
			d.Errors.Add(diag(pos, "secret needs a name"))
		case !vars.ValidName(s.Name):
			d.Errors.Add(diag(keys.Pos(at+".name"), "%s.name is not a valid variable name; it takes the name of a secret, the value is set with glci secrets set NAME", at))
		case looksSecret(s.Name):
			d.Errors.Add(diag(keys.Pos(at+".name"),
				"%s.name looks like the value of a secret, not its name: revoke the value if the file was ever committed or shared, then set the new one with glci secrets set NAME", at))
		case seen:
			d.Errors.Add(diag(keys.Pos(at+".name"), "%s.name is already declared at secrets[%d]", at, first))
		}
		if _, seen := declared[s.Name]; s.Name != "" && !seen {
			declared[s.Name] = i
		}
		if s.Type != "" && !s.Type.Valid() {
			d.Errors.Add(diag(keys.Pos(at+".type"),
				"unknown secret type, expected one of %s", oneOf(SecretTypes())))
		}
	}

	tokenSecret := func(dotted, name string) {
		if _, ok := declared[name]; name != "" && !ok {
			d.Errors.Add(diag(keys.Pos(dotted), "%s names a secret that is not declared in secrets; it takes a name, not the value", dotted))
		}
	}
	tokenSecret("gitlab.token_secret", cfg.GitLab.TokenSecret)
	for i, inc := range cfg.Includes {
		tokenSecret(fmt.Sprintf("includes[%d].token_secret", i), inc.TokenSecret)
	}
}

func looksSecret(s string) bool {
	return len(secrets.ScanLeaks([]byte(s))) > 0
}

func validateRuntime(cfg Config, keys Keys, d *Diags) {
	if cfg.Runtime.Prefer != "" && !cfg.Runtime.Prefer.Valid() {
		d.Errors.Add(diag(keys.Pos("runtime.prefer"),
			"unknown value %q for runtime.prefer, expected one of %s", string(cfg.Runtime.Prefer), oneOf(Prefers())))
	}
	if cfg.Runtime.Pull != "" && !cfg.Runtime.Pull.Valid() {
		d.Errors.Add(diag(keys.Pos("runtime.pull"),
			"unknown value %q for runtime.pull, expected one of %s", string(cfg.Runtime.Pull), oneOf(Pulls())))
	}
	if cfg.Runtime.Concurrency < 0 {
		d.Errors.Add(diag(keys.Pos("runtime.concurrency"), "runtime.concurrency must not be negative"))
	}
}

func validateTemplate(cfg Config, keys Keys, d *Diags) {
	for i, f := range cfg.Template.Fixtures {
		at := fmt.Sprintf("template.fixtures[%d]", i)
		if f.Path == "" {
			d.Errors.Add(diag(keys.Pos(at), "a fixture needs a path"))
		}
		if f.Profile != "" {
			if mixed := fixtureFields(keys, at); len(mixed) > 0 {
				d.Errors.Add(diag(keys.Pos(at+".profile"),
					"a fixture names profile %q and also states %s, which are two ways of saying the same thing",
					f.Profile, strings.Join(mixed, ", ")))
			}
		}
		validateFixtureVariables(f.Variables, keys, at+".variables", d)
	}
}

func fixtureFields(keys Keys, at string) []string {
	var written []string
	for _, key := range []string{"source", "ref", "tag", "protected", "base_ref", "changes", "variables"} {
		if keys.Has(at + "." + key) {
			written = append(written, key)
		}
	}

	return written
}

func validateFixtureVariables(v FlatVariables, keys Keys, at string, d *Diags) {
	if v.NotMapping {
		d.Errors.Add(diag(keys.Pos(at),
			"%s must be a flat mapping of variable names to values", at))
	}
	for _, name := range v.Nested {
		dotted := at + "." + name
		d.Errors.Add(diag(keys.Pos(dotted),
			"%s must be a string, a number or a boolean: fixture variables are a flat mapping, without nesting or inheritance",
			dotted))
	}
}

func validateChecks(cfg Config, keys Keys, d *Diags) {
	if cfg.Checks.FailOn != "" && !cfg.Checks.FailOn.Valid() {
		d.Errors.Add(diag(keys.Pos("checks.fail_on"),
			"unknown value %q for checks.fail_on, expected one of %s", string(cfg.Checks.FailOn), oneOf(FailOns())))
	}
	if raw := cfg.Checks.NetworkTTL; raw != "" {
		switch ttl, err := time.ParseDuration(raw); {
		case err != nil:
			d.Errors.Add(diag(keys.Pos("checks.network_ttl"),
				"checks.network_ttl is not a duration: %q, expected a value such as 15m or 1h30m", raw))
		case ttl < 0:
			d.Errors.Add(diag(keys.Pos("checks.network_ttl"), "checks.network_ttl must not be negative"))
		}
	}
}

func validateIgnoreVars(cfg Config, keys Keys, d *Diags) {
	for i, pattern := range cfg.IgnoreVars {
		if pattern == "" {
			d.Errors.Add(diag(keys.Pos(fmt.Sprintf("ignore_vars[%d]", i)), "ignore_vars must not hold an empty pattern"))
		}
	}
}

func ValidateCheckIDs(cfg Config, keys Keys, known func(id string) bool) errs.List {
	var list errs.List
	if known == nil {
		return list
	}
	for i, id := range cfg.Checks.Skip {
		if !known(id) {
			list.Add(diag(keys.Pos(fmt.Sprintf("checks.skip[%d]", i)), "unknown check id %q in checks.skip", id))
		}
	}
	return list
}

func ValidatePaths(root string, cfg Config, keys Keys) errs.List {
	var list errs.List
	inRepo := func(dotted, p string) {
		if p == "" {
			return
		}
		if _, err := fsguard.ResolveInRepo(root, p); err != nil {
			list.Add(diag(keys.Pos(dotted), "%s is not a path inside the repository: %v", dotted, err))
		}
	}
	for i, inc := range cfg.Includes {
		at := fmt.Sprintf("includes[%d]", i)
		inRepo(at+".path", inc.Path)
		inRepo(at+".file", inc.File)
	}
	// A glob, yet ResolveInRepo and not GlobInRepo: the question is whether it can leave the repository
	for i, f := range cfg.Template.Fixtures {
		inRepo(fmt.Sprintf("template.fixtures[%d].path", i), f.Path)
	}
	inRepo("template.baseline", cfg.Template.Baseline)
	return list
}
