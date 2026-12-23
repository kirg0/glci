package resolve_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const scriptCasesDir = "../../testdata/typed/script"

var scriptCodes = []struct {
	text string
	code string
}{
	{"config these keys cannot be used together: ", "cfg.script"},
	{"config should contain either a trigger or a needs:pipeline", "cfg.script"},
	{"config should implement the script:, run:, or trigger: keyword", "cfg.script"},
	{"config contains unknown keys: ", "cfg.schema"},
	{"script can't be blank", "cfg.schema"},
	{"config should be a hash or a string", "cfg.schema"},
	{" name can't be blank", "cfg.schema"},
	{" name can contain only letters", "cfg.schema"},
	{" when should be a string", "cfg.schema"},
	{" when should be one of: ", "cfg.schema"},
	{"cannot use \"parallel: <number>\"", "cfg.schema"},
	{"must be greater than or equal to 1", "cfg.schema"},
	{"jobs config should contain at least one visible job", "cfg.jobs"},
	{" name should be a symbol", "cfg.jobname"},
	{" rules should be an array containing hashes and arrays of hashes", "cfg.schema"},
	{" resource group should be a string", "cfg.schema"},
	{" publish can only be used within a `pages` job", "cfg.schema"},
	{" allow failure should be a hash or a boolean value", "cfg.schema"},
	{"config key may not be used with `rules`: ", "cfg.schema"},
	{" start in must be blank", "cfg.delayed"},
	{" start in should be a duration", "cfg.duration"},
	{" start in should not exceed the limit", "cfg.duration"},
	{"config should be a string or a nested array of strings up to 10 levels deep", "cfg.schema"},
}

func scriptCodeOf(text string) string {
	for _, c := range scriptCodes {
		if strings.Contains(text, c.text) {
			return c.code
		}
	}

	return ""
}

type scriptDivergence struct {
	serverOnly []string
	glciSays   []string
	tail       int
	why        string
}

var scriptDivergences = map[string]scriptDivergence{
	"27_needs_bridge_child_error": {
		serverOnly: []string{
			"jobs:build:environment name can't be blank",
			"jobs:build:environment name can contain only letters, digits, '-', '_', '/', '$', '{', '}', '.', and spaces, but it cannot start or end with '/'",
		},
		tail: 599,
		why:  "ADR-0426: glci stops an environment given as a list at the form sentence and adds no sentences about the name",
	},
	"29_bridge_when_delayed_start_in": {
		serverOnly: []string{"jobs:build config should contain either a trigger or a needs:pipeline"},
		tail:       601,
		why:        "ADR-0426 D6: glci does not compose the trigger sentence for a bridge that has trigger",
	},
	"30_bridge_when_int": {
		serverOnly: []string{"jobs:build config should contain either a trigger or a needs:pipeline"},
		tail:       601,
		why:        "ADR-0426 D6: glci does not compose the trigger sentence for a bridge that has trigger",
	},
	"31_script_false": {
		glciSays: []string{"jobs:j:script config should be a string or a nested array of strings up to 10 levels deep"},
		tail:     246,
		why:      "script: false: the server says the key is blank, glci refuses the form",
	},
	"32_script_empty_map": {
		glciSays: []string{"jobs:j:script config should be a string or a nested array of strings up to 10 levels deep"},
		tail:     246,
		why:      "script: {}: the server says the key is blank, glci refuses the form",
	},
	"33_script_spaces": {
		serverOnly: []string{"jobs:j script can't be blank"},
		tail:       246,
		why:        "script: \" \": the server strips the string and calls it blank, glci accepts it",
	},
	"39_order_unknown_when": {
		glciSays: []string{
			"jobs:j when should be one of: on_success, on_failure, always, manual, delayed",
			"jobs:j config contains unknown keys: foo",
		},
		tail: 193,
		why:  "the server says the unknown keys before the entry's own errors, glci after",
	},
	"40_order_rules_only_unknown": {
		glciSays: []string{
			"jobs:j config contains unknown keys: foo",
			"jobs:j config key may not be used with `rules`: only",
		},
		tail: 193,
		why:  "the server says the rules mix before the unknown keys, glci after",
	},
	"41_order_run_unknown_when": {
		glciSays: []string{
			"jobs:j when should be one of: on_success, on_failure, always, manual, delayed",
			"jobs:j config contains unknown keys: foo",
			"jobs:j config these keys cannot be used together: script, run",
		},
		tail: 193,
		why:  "the server says the unknown keys, the exclusive keys, then the entry's own errors; glci the entry's own errors first",
	},
	"42_order_blank_when_allow_failure": {
		glciSays: []string{
			"jobs:j when should be one of: on_success, on_failure, always, manual, delayed",
			"jobs:j script can't be blank",
		},
		tail: 193,
		why:  "the server says the blank script first and refuses allow_failure: maybe; glci does not refuse it and says the blank script last",
	},
	"44_order_delayed_start_in_allow_failure": {
		serverOnly: []string{"jobs:j allow failure should be a hash or a boolean value"},
		tail:       193,
		why:        "glci does not refuse allow_failure: maybe beside a delayed job",
	},
	"45_order_publish_when": {
		serverOnly: []string{"jobs:j publish can only be used within a `pages` job"},
		tail:       193,
		why:        "glci accepts publish on a job that is not pages and says it only in a warning",
	},
	"46_order_resource_group_unknown": {
		glciSays: []string{
			"jobs:j:resource_group config should be a scalar",
			"jobs:j config contains unknown keys: foo",
		},
		tail: 193,
		why:  "a list for resource_group: glci says the form, the server says the key should be a string",
	},
}

// Ratchet: changes with scriptDivergences in one diff; growth moves the border
const knownScriptDivergences = 13

func TestScriptAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, scriptCasesDir)
	if len(scriptDivergences) != knownScriptDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff", len(scriptDivergences), knownScriptDivergences)
	}
	for name := range scriptDivergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, scriptCasesDir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d script cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), len(scriptDivergences))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.oracle.Pending != "" {
				t.Skip(tc.oracle.Pending)
			}
			if !signedByOracleInstance(t, tc) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)",
					tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			want := distinctTexts(tc.oracle.Response.Errors)
			for _, s := range want {
				if scriptCodeOf(s) == "" {
					t.Fatalf("the answer holds %q, a sentence scriptCodes does not map to an ID", s)
				}
			}
			div, diverges := scriptDivergences[tc.name]
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence of tail %d lists %q, which the answer no longer holds: drop the entry (%s)", div.tail, s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}

			st, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})
			got := diagMessages(st.Diag)

			if div.glciSays != nil {
				if diff := cmp.Diff(div.glciSays, got); diff != "" {
					t.Errorf("glci no longer says what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				if slices.Equal(want, got) {
					t.Errorf("glci says what the server says: drop the divergence of tail %d and close it", div.tail)
				}
			} else if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			for _, s := range div.serverOnly {
				if slices.Contains(got, s) {
					t.Errorf("glci now says %q: the divergence of tail %d is gone, drop it from scriptDivergences and close the tail", s, div.tail)
				}
			}
			if !diverges {
				if empty := st.Diag.IsEmpty(); empty != tc.oracle.Response.Valid {
					t.Errorf("no errors = %v, oracle valid = %v", empty, tc.oracle.Response.Valid)
				}
			}
			for i, e := range st.Diag.Errs {
				if code := scriptCodeOf(e.Msg); div.glciSays == nil && e.Code != code {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, code)
				}
				if e.Pos.File != rootFile || e.Pos.Line == 0 {
					t.Errorf("errors[%d] %q is positioned at %q, want a line of %s", i, e.Msg, e.Pos.String(), rootFile)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}

			if div.glciSays != nil {
				return
			}

			var laxErrs, laxWarns []string
			for _, s := range want {
				if strings.Contains(s, "config contains unknown keys: ") {
					laxWarns = append(laxWarns, s)
				} else {
					laxErrs = append(laxErrs, s)
				}
			}
			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(laxErrs, diagMessages(lax.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-want +glci):\n%s\nthe flag lowers an unknown key only; cfg.script stays an error (SPEC §9.8)", diff)
			}
			if diff := cmp.Diff(laxWarns, oracleWarnings(lax.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings with --allow-unknown-keys (-want +glci):\n%s", diff)
			}
		})
	}
}
