package config_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

func TestValidateReportsEveryBadValueAtOnce(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/bad-values.yml")
	cfg, keys, d := config.ParseConfig(".glci/config.yml", src)
	list := d.Errors
	list.Append(config.ValidateCheckIDs(cfg, keys, knownCheckID))

	wants := []struct {
		substr   string
		key      string
		lineOnly bool
	}{
		{substr: "ci_max_includes must not be negative", key: "ci_max_includes:"},
		{substr: "ci_needs_size_limit must not be negative", key: "ci_needs_size_limit:"},
		{substr: "ci_max_total_yaml_size_bytes must not be negative", key: "ci_max_total_yaml_size_bytes:"},
		{substr: "dotenv_variables must not be negative", key: "dotenv_variables:"},
		{substr: "dotenv_size must not be negative", key: "dotenv_size:"},
		{substr: "max_artifacts_size must not be negative", key: "max_artifacts_size:"},
		{substr: "max_yaml_size_bytes must not be negative", key: "max_yaml_size_bytes:"},
		{substr: "max_yaml_depth must not be negative", key: "max_yaml_depth:"},
		{substr: "an include rule needs a match", key: "strategy: local_file", lineOnly: true},
		{substr: `unknown include strategy "teleport"`, key: "strategy:"},
		{substr: `unknown value "rkt" for runtime.prefer`, key: "prefer:"},
		{substr: `unknown value "sometimes" for runtime.pull`, key: "pull:"},
		{substr: "runtime.concurrency must not be negative", key: "concurrency:"},
		{substr: "ignore_vars must not hold an empty pattern", key: `""`},
		{substr: "a fixture needs a path", key: "profile: mr-to-main", lineOnly: true},
		{substr: "two ways of saying the same thing", key: "profile:"},
		{substr: `checks.network_ttl is not a duration: "15min"`, key: "network_ttl:"},
		{substr: `unknown value "explode" for checks.fail_on`, key: "fail_on:"},
		{substr: `unknown check id "job.nedes.excluded"`, key: "job.nedes.excluded"},
	}

	for _, w := range wants {
		e := wantMessage(t, "errors", list, w.substr)
		if w.lineOnly {
			pointsAtLineHolding(t, "the diagnostic "+w.substr, src, e.Pos, w.key)

			continue
		}
		pointsAt(t, "the diagnostic "+w.substr, src, e.Pos, w.key)
	}
	if got, want := list.Len(), len(wants); got != want {
		t.Errorf("%d diagnostics, want %d: one per mistake, no more and no fewer\n%s", got, want, report("errors", list))
	}

	if e, ok := findMessage(list, "for checks.fail_on"); ok && !strings.Contains(e.Msg, "expected one of block, warn") {
		t.Errorf("the diagnostic about checks.fail_on reads %q, want it to list the allowed values", e.Msg)
	}
	if e, ok := findMessage(list, "for runtime.prefer"); ok && !strings.Contains(e.Msg, "expected one of auto, docker, podman") {
		t.Errorf("the diagnostic about runtime.prefer reads %q, want it to list the allowed values", e.Msg)
	}

	if cfg.Runtime.Prefer != "rkt" || cfg.Checks.NetworkTTL != "15min" {
		t.Errorf("decoded %+v, want the values as written: they are reported, not discarded", cfg.Runtime)
	}
	wantNoDiagnostics(t, "warnings", d.Warnings)
}

func TestValidateVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		src     string
		wantErr bool
	}{
		{name: "absent_is_todays_schema", src: "checks:\n  fail_on: warn\n"},
		{name: "one_is_todays_schema", src: "version: 1\n"},
		{name: "two_is_the_future", src: "version: 2\n", wantErr: true},
		{name: "zero_written_out_is_absent", src: "version: 0\n"},
		{name: "negative", src: "version: -1\n", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, _, d := config.ParseConfig(".glci/config.yml", []byte(tc.src))
			if got := !d.Errors.IsEmpty(); got != tc.wantErr {
				t.Errorf("errors = %v, want %v\n%s", got, tc.wantErr, report("errors", d.Errors))
			}
			if tc.wantErr {
				_ = wantMessage(t, "errors", d.Errors, "unsupported configuration version")
			}
		})
	}
}

func TestValidatePathsRejectsWhatLeavesTheRepository(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/escaping-paths.yml")
	cfg, keys, d := config.ParseConfig(".glci/config.yml", src)
	wantNoDiagnostics(t, "errors of the escaping-paths fixture", d.Errors)

	list := config.ValidatePaths(repoWith(t, nil), cfg, keys)

	wants := []struct{ dotted, key, value string }{
		{dotted: "includes[0].path", key: "path:", value: `"../shared-ci/ci.yml"`},
		{dotted: "includes[1].file", key: "file:", value: `'C:\Windows`},
		{dotted: "includes[2].path", key: "path:", value: `'\\build-server`},
		{dotted: "template.fixtures[1].path", key: "path:", value: `"../../etc/passwd"`},
		{dotted: "template.fixtures[2].path", key: "path:", value: `"**/../../*"`},
		{dotted: "template.baseline", key: "baseline:", value: `"../baselines/ci-baseline.json"`},
	}
	for _, w := range wants {
		e := wantMessage(t, "path diagnostics", list, w.dotted+" is not a path inside the repository")
		pointsAt(t, "the diagnostic about "+w.dotted, src, e.Pos, w.key)
		pointsAtLineHolding(t, "the diagnostic about "+w.dotted, src, e.Pos, w.value)
	}
	if got, want := list.Len(), len(wants); got != want {
		t.Errorf("%d path diagnostics, want %d\n%s", got, want, report("path diagnostics", list))
	}

	wantNoMessage(t, "path diagnostics", list, "includes[3]")
	wantNoMessage(t, "path diagnostics", list, "template.fixtures[0]")

	// Outside the sandbox on purpose: a path to a machine setting, not to pipeline content, ADR-0071
	wantNoMessage(t, "path diagnostics", list, "ca_file")
	if got := cfg.Includes[3].TLS.CAFile; got != "/etc/ssl/certs/corp-ca.pem" {
		t.Errorf("includes[3].tls.ca_file = %q, want the path the fixture wrote", got)
	}
}

func TestValidatePathsAcceptsWhatStaysInside(t *testing.T) {
	t.Parallel()

	const src = "includes:\n" +
		"  - match: \"https://corp.local/ci.yml\"\n" +
		"    strategy: local_file\n" +
		"    path: \"vendor/shared/ci.yml\"\n" +
		"  - match: \"https://corp.local/pinned.yml\"\n" +
		"    strategy: pinned\n" +
		"    file: \"/vendor/pinned/ci.yml\"\n" +
		"    sha256: \"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\"\n" +
		"template:\n" +
		"  fixtures:\n" +
		"    - path: \"fixtures/**/*.yml\"\n" +
		"    - path: \"./fixtures/mr.yml\"\n" +
		"  baseline: \"reports/never-generated.json\"\n"

	cfg, keys, d := config.ParseConfig(".glci/config.yml", []byte(src))
	wantNoDiagnostics(t, "errors", d.Errors)

	list := config.ValidatePaths(repoWith(t, nil), cfg, keys)
	wantNoDiagnostics(t, "path diagnostics", list)
}

func TestValidatePathsRefusesAnEmptyRoot(t *testing.T) {
	t.Parallel()

	const src = "template:\n  fixtures:\n    - path: \"fixtures/a.yml\"\n  baseline: \"baseline.json\"\n"
	cfg, keys, d := config.ParseConfig(".glci/config.yml", []byte(src))
	wantNoDiagnostics(t, "errors", d.Errors)

	if got := config.ValidatePaths("", cfg, keys).Len(); got != 2 {
		t.Errorf("%d diagnostics for an empty root, want 2: neither path may be resolved against the working directory", got)
	}
	if got := config.ValidatePaths(".", cfg, keys).Len(); got != 0 {
		t.Errorf("%d diagnostics for the root \".\", want 0: that is the value Loader.Load supplies when it was given no root", got)
	}
}

// SPEC §24.6 lists template.inputs beside --input-file, but an input is a value: SPEC §9.3.6
func TestTemplateInputsAreValuesAndNotPaths(t *testing.T) {
	t.Parallel()

	const src = "template:\n" +
		"  inputs:\n" +
		"    relative_path: \"../outside/value\"\n" +
		"    drive: 'C:\\Windows'\n"

	cfg, keys, d := config.ParseConfig(".glci/config.yml", []byte(src))
	wantNoDiagnostics(t, "errors", d.Errors)

	list := config.ValidatePaths(repoWith(t, nil), cfg, keys)
	wantNoDiagnostics(t, "path diagnostics about template.inputs", list)
	if got := cfg.Template.Inputs["relative_path"]; got != "../outside/value" {
		t.Errorf("template.inputs.relative_path = %v, want the value as written", got)
	}
}

func TestValidateCheckIDs(t *testing.T) {
	t.Parallel()

	const src = "checks:\n" +
		"  skip:\n" +
		"    - cfg.crlf\n" +
		"    - job.nedes.excluded\n" +
		"    - not.a.check\n"

	cfg, keys, d := config.ParseConfig(".glci/config.yml", []byte(src))
	wantNoDiagnostics(t, "errors", d.Errors)

	t.Run("unknown_ids_are_reported_with_positions", func(t *testing.T) {
		t.Parallel()

		list := config.ValidateCheckIDs(cfg, keys, knownCheckID)
		if got := list.Len(); got != 2 {
			t.Fatalf("%d diagnostics, want 2\n%s", got, report("errors", list))
		}
		for _, id := range []string{"job.nedes.excluded", "not.a.check"} {
			e := wantMessage(t, "errors", list, `unknown check id "`+id+`"`)
			pointsAt(t, "the diagnostic about "+id, []byte(src), e.Pos, id)
		}
		wantNoMessage(t, "errors", list, "cfg.crlf")
	})

	t.Run("a_nil_catalog_gives_no_verdict", func(t *testing.T) {
		t.Parallel()

		wantNoDiagnostics(t, "errors with no catalog", config.ValidateCheckIDs(cfg, keys, nil))
	})

	t.Run("the_loader_wires_the_catalog_through", func(t *testing.T) {
		t.Parallel()

		root := repoWith(t, map[string]string{".glci/config.yml": src})
		_, list := config.Loader{Root: root, Git: &fakeTracker{}, Env: noEnv(), KnownCheckID: knownCheckID}.Load()
		if got := list.Len(); got != 2 {
			t.Errorf("%d diagnostics from Load, want 2: KnownCheckID has to reach ValidateCheckIDs\n%s", got, report("errors", list))
		}

		_, silent := config.Loader{Root: root, Git: &fakeTracker{}, Env: noEnv()}.Load()
		wantNoDiagnostics(t, "errors from a loader with no catalog", silent)
	})
}

func knownCheckID(id string) bool {
	switch id {
	case "cfg.crlf", "cfg.bom", "cfg.spec", "job.needs.excluded", "pipe.empty", "var.undefined":
		return true
	default:
		return false
	}
}

func TestChecksTTL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		written string
		want    string
		ok      bool
	}{
		{name: "absent", written: ""},
		{name: "minutes", written: "15m", want: "15m0s", ok: true},
		{name: "hours_and_minutes", written: "1h30m", want: "1h30m0s", ok: true},
		{name: "zero", written: "0s", want: "0s", ok: true},
		{name: "human_spelling_is_not_a_duration", written: "15min"},
		{name: "bare_number", written: "15"},
		{name: "negative", written: "-1m"},
		{name: "nonsense", written: "later"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ttl, ok := config.Checks{NetworkTTL: tc.written}.TTL()
			if ok != tc.ok {
				t.Errorf("TTL() usable = %v for %q, want %v", ok, tc.written, tc.ok)
			}
			if !tc.ok {
				if ttl != 0 {
					t.Errorf("TTL() = %v for the unusable %q, want 0", ttl, tc.written)
				}

				return
			}
			if got := ttl.String(); got != tc.want {
				t.Errorf("TTL() = %v for %q, want %v", got, tc.written, tc.want)
			}
		})
	}

	for _, written := range []string{"15min", "-1m", "later", "15"} {
		src := "checks:\n  network_ttl: " + written + "\n"
		_, _, d := config.ParseConfig(".glci/config.yml", []byte(src))
		if d.Errors.IsEmpty() {
			t.Errorf("network_ttl %q is unusable to Checks.TTL and produced no diagnostic; the reader would never learn why the cache is ignored", written)
		}
	}
}

func TestEnumerations(t *testing.T) {
	t.Parallel()

	t.Run("strategies_are_the_table_of_SPEC_9_3_4", func(t *testing.T) {
		t.Parallel()

		want := []config.Strategy{"direct", "local_file", "http", "gitlab_api", "proxy", "mirror", "pinned", "cached", "skip"}
		if diff := cmp.Diff(want, config.Strategies()); diff != "" {
			t.Errorf("Strategies() (-want +got): the order is the order of the table in SPEC §9.3.4\n%s", diff)
		}
		for _, s := range config.Strategies() {
			if !s.Valid() {
				t.Errorf("Strategy(%q).Valid() = false, and it is in Strategies()", s)
			}
		}
		for _, s := range []config.Strategy{"", "Direct", "teleport", "local file"} {
			if config.Strategy(s).Valid() {
				t.Errorf("Strategy(%q).Valid() = true", s)
			}
		}
	})

	t.Run("prefers", func(t *testing.T) {
		t.Parallel()

		want := []config.Prefer{"auto", "docker", "podman"}
		if diff := cmp.Diff(want, config.Prefers()); diff != "" {
			t.Errorf("Prefers() (-want +got):\n%s", diff)
		}
		for _, p := range config.Prefers() {
			if !p.Valid() {
				t.Errorf("Prefer(%q).Valid() = false", p)
			}
		}
		for _, p := range []config.Prefer{"", "Docker", "rkt", "containerd"} {
			if p.Valid() {
				t.Errorf("Prefer(%q).Valid() = true", p)
			}
		}
	})

	t.Run("pulls_are_spelled_as_the_flag_spells_them", func(t *testing.T) {
		t.Parallel()

		want := []config.Pull{"always", "missing", "never"}
		if diff := cmp.Diff(want, config.Pulls()); diff != "" {
			t.Errorf("Pulls() (-want +got): the values of --pull and of runtime.pull are one set\n%s", diff)
		}
		for _, p := range config.Pulls() {
			if !p.Valid() {
				t.Errorf("Pull(%q).Valid() = false", p)
			}
		}
		for _, p := range []config.Pull{"", "if-not-present", "Always"} {
			if p.Valid() {
				t.Errorf("Pull(%q).Valid() = true", p)
			}
		}
	})

	t.Run("fail_on_thresholds", func(t *testing.T) {
		t.Parallel()

		want := []config.FailOn{"block", "warn"}
		if diff := cmp.Diff(want, config.FailOns()); diff != "" {
			t.Errorf("FailOns() (-want +got):\n%s", diff)
		}
		for _, f := range config.FailOns() {
			if !f.Valid() {
				t.Errorf("FailOn(%q).Valid() = false", f)
			}
		}
		for _, f := range []config.FailOn{"", "info", "error", "Block"} {
			if f.Valid() {
				t.Errorf("FailOn(%q).Valid() = true", f)
			}
		}
	})

	t.Run("the_lists_return_fresh_slices", func(t *testing.T) {
		t.Parallel()

		first := config.Strategies()
		first[0] = "mutated"
		if config.Strategies()[0] != config.StrategyDirect {
			t.Error("Strategies() hands out a shared slice; a caller that writes to it changes every later diagnostic")
		}
	})
}
