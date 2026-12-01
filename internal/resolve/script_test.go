package resolve_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/resolve"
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
	{"jobs config should contain at least one visible job", "cfg.jobs"},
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
	tail       int
	why        string
}

var scriptDivergences = map[string]scriptDivergence{}

// Ratchet: changes with scriptDivergences in one diff; growth moves the border
const knownScriptDivergences = 0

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

			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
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
				if code := scriptCodeOf(e.Msg); e.Code != code {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, code)
				}
				if e.Pos.File != rootFile || e.Pos.Line == 0 {
					t.Errorf("errors[%d] %q is positioned at %q, want a line of %s", i, e.Msg, e.Pos.String(), rootFile)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, diagMessages(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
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
			if diff := cmp.Diff(laxWarns, diagMessages(lax.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings with --allow-unknown-keys (-want +glci):\n%s", diff)
			}
		})
	}
}
