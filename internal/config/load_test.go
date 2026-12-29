package config_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

func TestParseFullConfig(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/full.yml")
	cfg, keys, d := config.ParseConfig(".glci/config.yml", src)

	wantNoDiagnostics(t, "errors of the full configuration", d.Errors)
	wantNoDiagnostics(t, "warnings of the full configuration", d.Warnings)

	want := config.Config{
		Version: 1,
		GitLab: config.GitLab{
			URL:         "https://gitlab.example.com",
			TokenSecret: "GITLAB_TOKEN",
			Version:     "17.11",
			Limits: config.Limits{
				CIMaxIncludes:           150,
				CINeedsSizeLimit:        new(50),
				CIMaxTotalYAMLSizeBytes: 314572800,
				DotenvVariables:         new(20),
				DotenvSize:              new(int64(5120)),
				MaxArtifactsSize:        100,
				MaxYAMLSizeBytes:        2097152,
				MaxYAMLDepth:            100,
			},
		},
		Includes: []config.Include{
			{
				Match:    "https://raw.corp.local/shared/ci.yml",
				Strategy: config.StrategyLocalFile,
				Path:     "vendor/shared-ci/ci.yml",
			},
			{
				Match:       "https://corp.local/*/ci.yml",
				Strategy:    config.StrategyHTTP,
				TokenSecret: "CORP_TOKEN",
				Headers:     map[string]string{"X-Corp-Auth": "@secret:CORP_TOKEN"},
				TLS:         config.TLS{CAFile: "vendor/corp-ca.pem"},
			},
			{
				Match:    "https://old.example.com/ci.yml",
				Strategy: config.StrategyPinned,
				File:     "vendor/pinned/old-ci.yml",
				SHA256:   "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
			{
				Match:    "https://slow.example.com/ci.yml",
				Strategy: config.StrategyProxy,
				Proxy:    "socks5://127.0.0.1:1080",
			},
			{
				Match:    "https://moved.example.com/ci.yml",
				Strategy: config.StrategyMirror,
				URL:      "https://mirror.example.com/ci.yml",
			},
			{
				Match:       "https://api.example.com/ci.yml",
				Strategy:    config.StrategyGitLabAPI,
				URL:         "https://gitlab.example.com/api/v4",
				TokenSecret: "API_TOKEN",
			},
			{Match: "https://cached.example.com/ci.yml", Strategy: config.StrategyCached},
			{Match: "https://direct.example.com/ci.yml", Strategy: config.StrategyDirect},
			{
				Match:    "https://unreachable.example.com/ci.yml",
				Strategy: config.StrategySkip,
				Reason:   "the host is not reachable from this network",
			},
		},
		Runtime: config.Runtime{
			Prefer:      config.PreferAuto,
			Pull:        config.PullMissing,
			Concurrency: 4,
		},
		Variables: map[string]config.Variable{
			"DEPLOY_HOST": {Description: "the host to deploy to", Required: true, Default: "staging.local"},
			"SENTRY_DSN":  {Description: "the DSN of the project in Sentry"},
		},
		Secrets: []config.Secret{
			{Name: "DOCKER_AUTH_CONFIG", Description: "auth for the private registry", Masked: true},
			{Name: "SSH_PRIVATE_KEY", Type: "file", Masked: true},
			{Name: "GITLAB_TOKEN", Description: "token of the GitLab API"},
			{Name: "CORP_TOKEN", Description: "token of the corporate include host"},
			{Name: "API_TOKEN", Description: "token of the include API"},
		},
		IgnoreVars: []string{"BASH_*", "npm_config_*"},
		Template: config.Template{
			AsTemplate: true,
			Fixtures: []config.Fixture{
				{Path: "fixtures/*.yml"},
				{Path: "fixtures/mr.yml", Profile: "mr-to-main"},
				{Path: "fixtures/tag.yml", Source: "push", Ref: "v1.2.3"},
			},
			Baseline: "ci-baseline.json",
			Inputs: map[string]any{
				"stage":    "test",
				"replicas": uint64(3),
				"debug":    false,
				"regions":  []any{"eu", "us"},
			},
		},
		Profiles: map[string]config.Profile{
			"default": {Source: "push", Ref: "HEAD"},
			"mr-to-main": {
				Description: "merge request into main",
				Source:      "merge_request_event",
				Ref:         "feature/tui",
				BaseRef:     "origin/main",
				Variables: map[string]string{
					"CI_MERGE_REQUEST_TARGET_BRANCH_NAME": "main",
					"CI_MERGE_REQUEST_IID":                "42",
				},
				Manual: []string{"deploy:production"},
			},
			"nightly": {
				Extends:   "default",
				Source:    "schedule",
				Ref:       "main",
				Tag:       new(false),
				Protected: new(true),
				Changes:   []string{"docs/**", "README.md"},
				Unset:     []string{"CI_MERGE_REQUEST_IID"},
			},
		},
		Checks: config.Checks{
			Skip:       []string{"cfg.crlf", "job.needs.excluded"},
			NetworkTTL: "15m",
			FailOn:     config.FailOnBlock,
		},
	}

	if diff := cmp.Diff(want, cfg); diff != "" {
		t.Errorf("the full configuration of SPEC §6.1 decoded differently (-want +got):\n%s", diff)
	}
	if got := keys.File(); got != ".glci/config.yml" {
		t.Errorf("Keys.File() = %q, want %q", got, ".glci/config.yml")
	}
}

func TestKeysPointAtTheFileTheyCameFrom(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/full.yml")
	_, keys, d := config.ParseConfig(".glci/config.yml", src)
	wantNoDiagnostics(t, "errors", d.Errors)

	cases := []struct{ dotted, key string }{
		{dotted: "version", key: "version:"},
		{dotted: "checks.fail_on", key: "fail_on:"},
		{dotted: "checks.network_ttl", key: "network_ttl:"},
		{dotted: "checks.skip[1]", key: "job.needs.excluded"},
		{dotted: "gitlab.limits.ci_max_includes", key: "ci_max_includes:"},
		{dotted: "template.baseline", key: "baseline:"},
		{dotted: "template.fixtures[2].ref", key: "ref:"},
		{dotted: "profiles.nightly.protected", key: "protected:"},
		{dotted: "includes[0].strategy", key: "strategy:"},
	}
	for _, tc := range cases {
		pos := keys.Pos(tc.dotted)
		if pos.File != ".glci/config.yml" {
			t.Errorf("Pos(%q).File = %q, want %q", tc.dotted, pos.File, ".glci/config.yml")
		}
		pointsAt(t, "Pos("+tc.dotted+")", src, pos, tc.key)
	}

	absent := keys.Pos("checks.no_such_key")
	if absent.File != ".glci/config.yml" || absent.Line != 0 || absent.Col != 0 {
		t.Errorf("Pos of an absent key = %v, want the file name alone", absent)
	}
}

func TestLoadWithoutEitherFile(t *testing.T) {
	t.Parallel()

	res, list := config.Loader{
		Root: repoWith(t, map[string]string{".gitlab-ci.yml": "stages: [test]\n"}),
		Git:  &fakeTracker{state: config.TrackUntracked},
		Env:  noEnv(),
	}.Load()

	wantNoDiagnostics(t, "errors", list)
	wantNoDiagnostics(t, "warnings", res.Warnings)
	if res.ConfigFound {
		t.Error("ConfigFound = true, want false")
	}
	if diff := cmp.Diff(config.Config{}, res.Config); diff != "" {
		t.Errorf("Config (-want zero +got): the zero value is a valid configuration\n%s", diff)
	}
	if res.LocalStatus != config.LocalAbsent {
		t.Errorf("LocalStatus = %s, want %s", res.LocalStatus, config.LocalAbsent)
	}
	if got, want := res.ConfigFile, ".glci/config.yml"; got != want {
		t.Errorf("ConfigFile = %q, want %q", got, want)
	}
	if got, want := res.LocalFile, ".glci/local.yml"; got != want {
		t.Errorf("LocalFile = %q, want %q", got, want)
	}
}

func TestLoadFullConfigAndLocal(t *testing.T) {
	t.Parallel()

	root := repoWith(t, map[string]string{
		".glci/config.yml": string(fixture(t, "config/full.yml")),
		".glci/local.yml":  string(fixture(t, "local/full.yml")),
	})
	res, list := config.Loader{
		Root: root,
		Git:  &fakeTracker{state: config.TrackUntracked},
		Env:  noEnv(),
	}.Load()

	wantNoDiagnostics(t, "errors", list)
	wantNoDiagnostics(t, "warnings", res.Warnings)
	if !res.ConfigFound {
		t.Error("ConfigFound = false, want true")
	}
	if res.LocalStatus != config.LocalTrusted {
		t.Errorf("LocalStatus = %s, want %s", res.LocalStatus, config.LocalTrusted)
	}
	if res.Config.Checks.FailOn != config.FailOnBlock || res.Local.DefaultBranch != markerDefaultBranch {
		t.Errorf("the two files did not both arrive: checks.fail_on = %q, local.default_branch = %q",
			res.Config.Checks.FailOn, res.Local.DefaultBranch)
	}
	if got := res.ConfigKeys.File(); got != ".glci/config.yml" {
		t.Errorf("ConfigKeys.File() = %q, want %q", got, ".glci/config.yml")
	}
	if got := res.LocalKeys.File(); got != ".glci/local.yml" {
		t.Errorf("LocalKeys.File() = %q, want %q", got, ".glci/local.yml")
	}
}

func TestLoadFromACustomDirectory(t *testing.T) {
	t.Parallel()

	root := repoWith(t, map[string]string{"tools/glci/config.yml": "version: 1\nchecks:\n  fail_on: warn\n"})
	res, list := config.Loader{Root: root, Dir: "tools/glci", Git: &fakeTracker{}, Env: noEnv()}.Load()

	wantNoDiagnostics(t, "errors", list)
	if !res.ConfigFound || res.Config.Checks.FailOn != config.FailOnWarn {
		t.Errorf("the configuration was not read from tools/glci: found = %v, fail_on = %q", res.ConfigFound, res.Config.Checks.FailOn)
	}
	if got, want := res.ConfigFile, "tools/glci/config.yml"; got != want {
		t.Errorf("ConfigFile = %q, want %q: diagnostics name the file with forward slashes on every platform", got, want)
	}
}

func TestUnknownKeysAreAllReportedWithPositions(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/unknown-keys.yml")
	cfg, keys, d := config.ParseConfig(".glci/config.yml", src)

	wantKeys := []string{"gitlbe", "tokensecret", "ci_max_include", "startegy", "timeout"} //nolint:misspell // deliberate typos of testdata/config/unknown-keys.yml
	if d.Errors.Len() != len(wantKeys) {
		t.Fatalf("%d errors, want %d, one per unknown key\n%s", d.Errors.Len(), len(wantKeys), report("errors", d.Errors))
	}
	for _, key := range wantKeys {
		e := wantMessage(t, "errors", d.Errors, `unknown key "`+key+`"`)
		pointsAt(t, "the diagnostic about "+key, src, e.Pos, key)
	}

	if cfg.Version != 1 || cfg.GitLab.URL != "https://gitlab.example.com" {
		t.Errorf("decoded %+v, want the keys that are spelled correctly to survive", cfg)
	}
	if cfg.Checks.FailOn != config.FailOnBlock {
		t.Errorf("checks.fail_on = %q, want %q: the last occurrence of a duplicate key wins", cfg.Checks.FailOn, config.FailOnBlock)
	}
	dup := only(t, "warnings", d.Warnings)
	if !strings.Contains(dup.Msg, `duplicate key "fail_on"`) {
		t.Errorf("the warning reads %q, want it to name the duplicate key", dup.Msg)
	}
	pointsAt(t, "the duplicate warning", src, dup.Pos, "fail_on:")
	if got := keys.File(); got != ".glci/config.yml" {
		t.Errorf("Keys.File() = %q, want %q", got, ".glci/config.yml")
	}
}

func TestUnknownKeyOrderIsDeterministic(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/unknown-keys.yml")

	var first []string
	const runs = 20
	for run := range runs {
		_, _, d := config.ParseConfig(".glci/config.yml", src)
		got := messages(d.Errors)
		if run == 0 {
			first = got

			continue
		}
		if diff := cmp.Diff(first, got); diff != "" {
			t.Fatalf("run %d reported the unknown keys in a different order (-run0 +run%d):\n%s", run, run, diff)
		}
	}
	t.Logf("diagnostic order: %d runs over a file with 5 unknown keys, identical every time:\n%s", runs, strings.Join(first, "\n"))
}

func TestParseConfigSyntaxError(t *testing.T) {
	t.Parallel()

	const src = "version: 1\nchecks: {skip: [a, b\n"
	cfg, keys, d := config.ParseConfig(".glci/config.yml", []byte(src))

	e := only(t, "errors", d.Errors)
	if e.Pos.File != ".glci/config.yml" || e.Pos.Line != 2 || e.Pos.Col != 16 {
		t.Errorf("the syntax error is at %v, want .glci/config.yml:2:16", e.Pos)
	}
	if diff := cmp.Diff(config.Config{}, cfg); diff != "" {
		t.Errorf("Config (-want zero +got): a file that did not parse yields nothing\n%s", diff)
	}
	if got := keys.File(); got != ".glci/config.yml" {
		t.Errorf("Keys.File() = %q, want %q", got, ".glci/config.yml")
	}
	if pos := keys.Pos("checks.fail_on"); pos.File != ".glci/config.yml" || pos.Line != 0 {
		t.Errorf("Pos on the index of an unparsed file = %v, want the file name alone", pos)
	}
}

func TestParseConfigTypeErrorNamesTheKey(t *testing.T) {
	t.Parallel()

	const src = "version: 1\nruntime:\n  concurrency: four\n"
	_, _, d := config.ParseConfig(".glci/config.yml", []byte(src))

	e := only(t, "errors", d.Errors)
	if e.Pos.File != ".glci/config.yml" || e.Pos.Line != 3 || e.Pos.Col != 16 {
		t.Errorf("the type error is at %v, want .glci/config.yml:3:16", e.Pos)
	}
	if want := "runtime.concurrency must be an integer"; e.Msg != want {
		t.Errorf("Msg = %q, want %q", e.Msg, want)
	}
}

func TestLoadConfigWithBOMAndCRLF(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/bom-crlf.yml")

	if len(src) < 3 || src[0] != 0xEF || src[1] != 0xBB || src[2] != 0xBF {
		t.Fatalf("testdata/config/bom-crlf.yml starts with % x, want a UTF-8 BOM (ef bb bf); git normalised the fixture, and .gitattributes has to keep testdata/** out of it", src[:min(3, len(src))])
	}
	if !strings.Contains(string(src), "\r\n") {
		t.Fatal("testdata/config/bom-crlf.yml holds no CRLF; git normalised the line endings of a fixture whose subject is its line endings")
	}

	root := repoWith(t, map[string]string{".glci/config.yml": string(src)})
	res, list := config.Loader{Root: root, Git: &fakeTracker{}, Env: noEnv()}.Load()

	wantNoDiagnostics(t, "errors", list)
	wantNoDiagnostics(t, "warnings", res.Warnings)
	if res.Config.Version != 1 || res.Config.Checks.FailOn != config.FailOnWarn {
		t.Errorf("decoded %+v, want version 1 and checks.fail_on warn out of a BOM-prefixed CRLF file", res.Config)
	}
	if ttl, ok := res.Config.Checks.TTL(); !ok || ttl.Minutes() != 15 {
		t.Errorf("checks.network_ttl = %v (usable = %v), want 15m: a carriage return left inside the scalar makes the duration unparsable", ttl, ok)
	}
}

func TestParseLocalUnknownKeyIsAnError(t *testing.T) {
	t.Parallel()

	const src = "default_branch: main\npassword_comand: \"pass show glci\"\n"
	local, _, d := config.ParseLocal(".glci/local.yml", []byte(src))

	e := only(t, "errors", d.Errors)
	if !strings.Contains(e.Msg, `unknown key "password_comand"`) {
		t.Errorf("the diagnostic reads %q, want it to name the misspelled key", e.Msg)
	}
	if local.DefaultBranch != "main" {
		t.Errorf("default_branch = %q, want %q: the keys that are spelled correctly are still read", local.DefaultBranch, "main")
	}
}

func TestParseLocalAppliesNoTrustRule(t *testing.T) {
	t.Parallel()

	local, _, d := config.ParseLocal(".glci/local.yml", fixture(t, "local/full.yml"))

	wantNoDiagnostics(t, "errors", d.Errors)
	if local.PasswordCommand == "" || len(local.AllowSecretHosts) == 0 {
		t.Errorf("ParseLocal dropped keys: %+v; the trust rules belong to Loader.Load, which decides before the file is opened", local)
	}
}

func TestLoadDiagnosticsDoNotLeakTheHostPath(t *testing.T) {
	t.Parallel()

	root := repoWith(t, map[string]string{
		".glci/config.yml": string(fixture(t, "config/escaping-paths.yml")),
		".glci/local.yml":  string(fixture(t, "local/full.yml")),
	})
	res, list := config.Loader{Root: root, Git: &fakeTracker{state: config.TrackTracked}, Env: noEnv()}.Load()

	if list.IsEmpty() {
		t.Fatal("no diagnostics were produced; this case needs some to inspect")
	}
	for _, e := range append(append([]string{}, messages(list)...), messages(res.Warnings)...) {
		if strings.Contains(e, root) || strings.Contains(e, strings.ReplaceAll(root, "\\", "/")) {
			t.Errorf("the diagnostic %q holds the repository root %q", e, root)
		}
		if strings.ContainsAny(e, "\r\n") {
			t.Errorf("the diagnostic %q spans more than one line", e)
		}
	}
}

func TestParseConfigScalarsKeepTheirText(t *testing.T) {
	t.Parallel()

	const src = "version: 1\n" +
		"gitlab:\n  version: 17.10\n" +
		"variables:\n  X:\n    default: 010\n  Y:\n    default: true\n  Z:\n    default: null\n" +
		"profiles:\n  1.10:\n    variables:\n      V: 1.10\n      W: 0.50\n"
	cfg, _, d := config.ParseConfig(".glci/config.yml", []byte(src))

	wantNoDiagnostics(t, "errors", d.Errors)
	wantNoDiagnostics(t, "warnings", d.Warnings)

	if cfg.GitLab.Version != "17.10" {
		t.Errorf("gitlab.version = %q, want %q: a float rewrite drops the trailing zero of a version", cfg.GitLab.Version, "17.10")
	}
	for name, want := range map[string]string{"X": "010", "Y": "true", "Z": ""} {
		if got := cfg.Variables[name].Default; got != want {
			t.Errorf("variables.%s.default = %q, want %q", name, got, want)
		}
	}
	prof, ok := cfg.Profiles["1.10"]
	if !ok {
		var names []string
		for n := range cfg.Profiles {
			names = append(names, n)
		}
		t.Fatalf("profiles = %q, want a profile named %q: a mapping key that looks like a number keeps its text", names, "1.10")
	}
	if diff := cmp.Diff(map[string]string{"V": "1.10", "W": "0.50"}, prof.Variables); diff != "" {
		t.Errorf("profiles.1.10.variables (-want +got):\n%s", diff)
	}
}

func TestParseConfigIntegerFieldRefusesNonIntegers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		src   string
		token string
		path  string
	}{
		{name: "fraction", why: "1.5 is not an integer scalar", src: "version: 1\nruntime:\n  concurrency: 1.5\n", token: "1.5", path: "runtime.concurrency"},
		{name: "float spelling of a whole number", why: "2.0 is a float scalar even when it is whole", src: "version: 1\nruntime:\n  concurrency: 2.0\n", token: "2.0", path: "runtime.concurrency"},
		{name: "quoted", why: "a quoted scalar is a string", src: "version: 1\nruntime:\n  concurrency: \"4\"\n", token: `"4"`, path: "runtime.concurrency"},
		{name: "exponent", why: "1e3 is a float scalar", src: "version: 1\ngitlab:\n  limits:\n    ci_max_includes: 1e3\n", token: "1e3", path: "gitlab.limits.ci_max_includes"},
		{name: "boolean", why: "true is not an integer scalar", src: "version: 1\nruntime:\n  concurrency: true\n", token: "true", path: "runtime.concurrency"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, _, d := config.ParseConfig(".glci/config.yml", []byte(tc.src))

			e := only(t, "errors", d.Errors)
			if want := tc.path + " must be an integer"; e.Msg != want {
				t.Errorf("Msg = %q, want %q\nwhy: %s", e.Msg, want, tc.why)
			}
			line, col := locate(t, tc.src, tc.token)
			if e.Pos.File != ".glci/config.yml" || e.Pos.Line != line || e.Pos.Col != col {
				t.Errorf("the error is at %v, want .glci/config.yml:%d:%d (the value token %s)\nwhy: %s", e.Pos, line, col, tc.token, tc.why)
			}
		})
	}

	t.Run("control: hexadecimal is an integer", func(t *testing.T) {
		t.Parallel()

		cfg, _, d := config.ParseConfig(".glci/config.yml", []byte("version: 1\nruntime:\n  concurrency: 0x10\n"))

		wantNoDiagnostics(t, "errors", d.Errors)
		if cfg.Runtime.Concurrency != 16 {
			t.Errorf("runtime.concurrency = %d, want 16", cfg.Runtime.Concurrency)
		}
	})
}

func TestParseLocalScalarsKeepTheirText(t *testing.T) {
	t.Parallel()

	local, _, d := config.ParseLocal(".glci/local.yml", []byte("default_branch: 1.10\n"))

	wantNoDiagnostics(t, "errors", d.Errors)
	if local.DefaultBranch != "1.10" {
		t.Errorf("default_branch = %q, want %q", local.DefaultBranch, "1.10")
	}
}

func locate(t *testing.T, src, token string) (line, col int) {
	t.Helper()

	for i, l := range strings.Split(src, "\n") {
		if at := strings.LastIndex(l, token); at >= 0 && strings.Contains(l, ": ") {
			return i + 1, at + 1
		}
	}
	t.Fatalf("the fixture %q holds no line with the token %q", src, token)

	return 0, 0
}

func TestParseConfigAliasesFollowTheScalarRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		src     string
		alias   string
		wantErr string
		check   func(t *testing.T, cfg config.Config)
	}{
		{
			name: "float anchor into an integer field", why: "the alias is as fractional as its anchor",
			src:   "version: 1\nvariables: {X: {default: &n 1.5}}\nruntime: {concurrency: *n}\n",
			alias: "*n", wantErr: "runtime.concurrency must be an integer",
		},
		{
			name: "float anchor under template.inputs into an integer field", why: "an anchor in an any-typed target still decides the alias",
			src:   "version: 1\ntemplate: {inputs: {a: &n 1.5}}\nruntime: {concurrency: *n}\n",
			alias: "*n", wantErr: "runtime.concurrency must be an integer",
		},
		{
			name: "version anchor into a string field", why: "the alias keeps the text of the anchored scalar",
			src: "version: 1\ntemplate: {inputs: {a: &v 1.10}}\ngitlab: {version: *v}\n",
			check: func(t *testing.T, cfg config.Config) {
				t.Helper()

				if cfg.GitLab.Version != "1.10" {
					t.Errorf("gitlab.version = %q, want %q", cfg.GitLab.Version, "1.10")
				}
			},
		},
		{
			name: "control: integer anchor into an integer field", why: "a whole number through an alias stays valid",
			src: "version: 1\nvariables: {Y: {default: &n 4}}\nruntime: {concurrency: *n}\n",
			check: func(t *testing.T, cfg config.Config) {
				t.Helper()

				if cfg.Runtime.Concurrency != 4 {
					t.Errorf("runtime.concurrency = %d, want 4", cfg.Runtime.Concurrency)
				}
			},
		},
		{
			name: "merge key", why: "a value reached through << keeps its text",
			src: "version: 1\nprofiles: {p: {<<: {variables: {V: 1.10}}}}\n",
			check: func(t *testing.T, cfg config.Config) {
				t.Helper()

				if got := cfg.Profiles["p"].Variables["V"]; got != "1.10" {
					t.Errorf("profiles.p.variables.V = %q, want %q", got, "1.10")
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg, _, d := config.ParseConfig(".glci/config.yml", []byte(tc.src))

			if tc.wantErr == "" {
				wantNoDiagnostics(t, "errors", d.Errors)
				tc.check(t, cfg)

				return
			}
			e := only(t, "errors", d.Errors)
			if e.Msg != tc.wantErr {
				t.Errorf("Msg = %q, want %q\nwhy: %s", e.Msg, tc.wantErr, tc.why)
			}
			var line, col int
			for i, l := range strings.Split(tc.src, "\n") {
				if at := strings.Index(l, ": "+tc.alias+"}"); at >= 0 {
					line, col = i+1, at+3
				}
			}
			if e.Pos.File != ".glci/config.yml" || e.Pos.Line != line || e.Pos.Col != col {
				t.Errorf("the error is at %v, want .glci/config.yml:%d:%d (the alias %s)\nwhy: %s", e.Pos, line, col, tc.alias, tc.why)
			}
		})
	}
}

func TestParseKeepsAZeroPlanLimitApartFromAnAbsentOne(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want config.Limits
	}{
		{name: "zero stated", src: "version: 1\ngitlab:\n  limits:\n    ci_needs_size_limit: 0\n    dotenv_variables: 0\n    dotenv_size: 0\n",
			want: config.Limits{CINeedsSizeLimit: new(0), DotenvVariables: new(0), DotenvSize: new(int64(0))}},
		{name: "keys left out", src: "version: 1\ngitlab:\n  limits:\n    ci_max_includes: 10\n", want: config.Limits{CIMaxIncludes: 10}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg, _, d := config.ParseConfig(".glci/config.yml", []byte(tc.src))
			wantNoDiagnostics(t, "errors", d.Errors)
			if diff := cmp.Diff(tc.want, cfg.GitLab.Limits); diff != "" {
				t.Errorf("gitlab.limits (-want +got):\n%s", diff)
			}
		})
	}
}
