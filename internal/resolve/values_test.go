package resolve_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const valuesCasesDir = "../../testdata/typed/values"

var valuesOutOfReach = map[string]string{
	"include_rules_when": "include:rules: does not reach phase 8: phase 3 consumes include: and drops it from the tree " +
		"(internal/resolve/include.go), which validates the rules of an include where it reads the entry; " +
		"the answer is held against phase 3 by TestIncludeRefusesARuleWhenOutsideItsList (rulesif_test.go)",
	"include_rules_when_on_failure": "include:rules: does not reach phase 8, as in include_rules_when; " +
		"the row also holds the fact that on_failure is not a value an include's rule takes, " +
		"held against phase 3 by TestIncludeRefusesARuleWhenOutsideItsList",
	"spec_inputs_type": "the header is validated by phase 3b, which answers a type it does not know in its own words " +
		"(internal/resolve/spec.go) and, unlike ci/lint, says a second sentence about the input left without a value. " +
		"Comparing the two texts here would freeze a disagreement that is phase 3b's to settle",
}

var ruleWhenCases = map[string]bool{
	"job_rules_when":                true,
	"workflow_rules_when":           true,
	"workflow_rules_when_manual":    true,
	"trigger_include_rules_when":    true,
	"include_rules_when":            true,
	"include_rules_when_on_failure": true,
}

func TestValuesAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, valuesCasesDir)
	applicable, skipped := 0, 0
	for _, tc := range cases {
		switch {
		case valuesOutOfReach[tc.name] != "" || tc.oracle.Pending != "":
			skipped++
		case signedByOracleInstance(t, tc):
			applicable++
		}
	}
	t.Logf("%d/%d values cases applicable on oracle instance %s, %d out of reach of phase 8",
		applicable, len(cases), gitlabver.OracleInstance(), skipped)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if reason := valuesOutOfReach[tc.name]; reason != "" {
				t.Skip(reason)
			}
			if tc.oracle.Pending != "" {
				t.Skip(tc.oracle.Pending)
			}
			if !signedByOracleInstance(t, tc) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)",
					tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			st, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})

			want := distinctTexts(tc.oracle.Response.Errors)
			if diff := cmp.Diff(want, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle, each text once +glci):\n%s", diff)
			}
			if got := st.Diag.IsEmpty(); got != tc.oracle.Response.Valid {
				t.Errorf("no errors = %v, oracle valid = %v", got, tc.oracle.Response.Valid)
			}
			wantCode := "cfg.schema"
			if ruleWhenCases[tc.name] {
				wantCode = "cfg.rules"
			}
			for i, e := range st.Diag.Errs {
				if e.Code != wantCode {
					t.Errorf("errors[%d] %q has code %q, want %s (SPEC §5.4): a value outside a closed list is cfg.schema (ADR-0136), except the when: of a rule, which is cfg.rules", i, e.Msg, e.Code, wantCode)
				}
				if e.Pos.File != rootFile || e.Pos.Line == 0 {
					t.Errorf("errors[%d] %q is positioned at %q, want a line of %s", i, e.Msg, e.Pos.String(), rootFile)
				}
			}
			if diff := cmp.Diff(distinctTexts(tc.oracle.Response.Warnings), oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}

			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(st.Diag, lax.Diag); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-without +with):\n%s\nthe flag downgrades an unknown key; a value outside a closed list is a value of a key glci knows and stays an error (ADR-0136)", diff)
			}
			if diff := cmp.Diff(st.Warnings, lax.Warnings); diff != "" {
				t.Errorf("warnings with --allow-unknown-keys (-without +with):\n%s", diff)
			}
		})
	}
}

func TestValuesOfATopLevelKeyAreReportedWhereWritten(t *testing.T) {
	t.Parallel()

	src := "" +
		"image:\n" +
		"  name: golang\n" +
		"  pull_policy: bogus\n" +
		"build:\n" +
		"  script: [make]\n" +
		"test:\n" +
		"  script: [make]\n"

	st, _ := resolveThroughTyped(t, []byte(src), resolve.TypedPhaseOptions{})

	want := []string{"image:pull_policy config is not included in the list"}
	if diff := cmp.Diff(want, diagMessages(st.Diag)); diff != "" {
		t.Errorf("errors (-want +got):\n%s\nthe value is reported once, where it was written; the two jobs hold a copy phase 7 handed them", diff)
	}
	for _, e := range st.Diag.Errs {
		if e.Pos.Line != 3 {
			t.Errorf("%q is reported on line %d, want 3 - the line pull_policy: is written on", e.Msg, e.Pos.Line)
		}
		if strings.HasPrefix(e.Msg, "jobs:") {
			t.Errorf("%q is addressed to a job; the value sits at the root of the document", e.Msg)
		}
	}
}
