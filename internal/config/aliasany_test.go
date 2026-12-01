package config_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

func TestParseConfigAliasToACollectionUnderAnyTakesTheTypeOfItsPlace(t *testing.T) {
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
			name: "mapping alias into a profile", why: "the copy under the profile type keeps 1.10 as text",
			src: "version: 1\ntemplate: {inputs: {p: &p {variables: {V: 1.10}}}}\nprofiles: {ci: *p}\n",
			check: func(t *testing.T, cfg config.Config) {
				t.Helper()

				if got := cfg.Profiles["ci"].Variables["V"]; got != "1.10" {
					t.Errorf("profiles.ci.variables.V = %q, want %q", got, "1.10")
				}
				p, _ := cfg.Template.Inputs["p"].(map[string]any)
				vars, _ := p["variables"].(map[string]any)
				if got := vars["V"]; got != float64(1.1) {
					t.Errorf("template.inputs.p.variables.V = %#v, want float64 1.1: the original under any is not mutated", got)
				}
			},
		},
		{
			name: "mapping alias with a fractional integer field", why: "the whole under the alias is judged as the place says",
			src:   "version: 1\ntemplate: {inputs: {r: &r {concurrency: 1.5}}}\nruntime: *r\n",
			alias: "*r", wantErr: "runtime.concurrency must be an integer",
		},
		{
			name: "merge key", why: "an alias behind << is retyped under the type of the merging mapping",
			src: "version: 1\ntemplate: {inputs: {b: &b {variables: {V: 1.10}}}}\nprofiles: {ci: {<<: *b}}\n",
			check: func(t *testing.T, cfg config.Config) {
				t.Helper()

				if got := cfg.Profiles["ci"].Variables["V"]; got != "1.10" {
					t.Errorf("profiles.ci.variables.V = %q, want %q", got, "1.10")
				}
			},
		},
		{
			name: "sequence alias", why: "a sequence of scalars under any keeps its text in a []string field",
			src: "version: 1\ntemplate: {inputs: {l: &l [1.10, 010]}}\nprofiles: {ci: {changes: *l}}\n",
			check: func(t *testing.T, cfg config.Config) {
				t.Helper()

				if diff := cmp.Diff([]string{"1.10", "010"}, cfg.Profiles["ci"].Changes); diff != "" {
					t.Errorf("profiles.ci.changes (-want +got):\n%s", diff)
				}
			},
		},
		{
			name: "control: anchor and alias under the same type", why: "the plain case still works",
			src: "version: 1\nprofiles: {a: &a {variables: {V: 1.10}}, b: *a}\n",
			check: func(t *testing.T, cfg config.Config) {
				t.Helper()

				for _, name := range []string{"a", "b"} {
					if got := cfg.Profiles[name].Variables["V"]; got != "1.10" {
						t.Errorf("profiles.%s.variables.V = %q, want %q", name, got, "1.10")
					}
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
				if at := strings.Index(l, ": "+tc.alias); at >= 0 && at+2+len(tc.alias) == len(l) {
					line, col = i+1, at+3
				}
			}
			if e.Pos.File != ".glci/config.yml" || e.Pos.Line != line || e.Pos.Col != col {
				t.Errorf("the error is at %v, want .glci/config.yml:%d:%d (the alias %s)\nwhy: %s", e.Pos, line, col, tc.alias, tc.why)
			}
		})
	}
}

func TestParseConfigMergeKeySequenceOfAliasesUnderAny(t *testing.T) {
	t.Parallel()

	const control = "version: 1\nprofiles: {b: &b {variables: {V: 1}}, c: &c {description: x}, ci: {<<: [*b, *c]}}\n"
	const src = "version: 1\ntemplate: {inputs: {b: &b {variables: {V: 1.10}}, c: &c {description: x}}}\nprofiles: {ci: {<<: [*b, *c]}}\n"

	if _, _, d := config.ParseConfig(".glci/config.yml", []byte(control)); !d.Errors.IsEmpty() {
		t.Skipf("the YAML library refuses <<: [*b, *c] even with anchors of the profile type (%v); pinning its answer would fix the defect as a rule", d.Errors)
	}
	cfg, _, d := config.ParseConfig(".glci/config.yml", []byte(src))
	wantNoDiagnostics(t, "errors", d.Errors)
	if got := cfg.Profiles["ci"].Variables["V"]; got != "1.10" {
		t.Errorf("profiles.ci.variables.V = %q, want %q", got, "1.10")
	}
	if got := cfg.Profiles["ci"].Description; got != "x" {
		t.Errorf("profiles.ci.description = %q, want %q", got, "x")
	}
}
