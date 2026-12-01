package resolve_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const dateCasesDir = "../../testdata/typed/date"

var disallowedClass = regexp.MustCompile(`^Tried to load unspecified class: (?:Date|Time)$`)

var dateLiteral = regexp.MustCompile(`\d{4}-\d{1,2}-\d{1,2}`)

func firstDateLiteral(src []byte) (line, col int) {
	for i, l := range strings.Split(string(src), "\n") {
		if loc := dateLiteral.FindStringIndex(l); loc != nil {
			return i + 1, loc[0] + 1
		}
	}

	return 0, 0
}

func TestDateAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, dateCasesDir)
	applicable, refused := 0, 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
		if !tc.oracle.Response.Valid {
			refused++
		}
	}
	t.Logf("%d/%d date cases applicable on oracle instance %s, %d refused by the server, 0 known divergences",
		applicable, len(cases), gitlabver.OracleInstance(), refused)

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
			for _, s := range tc.oracle.Response.Errors {
				if !disallowedClass.MatchString(s) {
					t.Fatalf("the answer holds %q, not a sentence of a disallowed class", s)
				}
			}

			st := resolveAsFarAsItGoes(t, tc.input, resolve.TypedPhaseOptions{})
			if diff := cmp.Diff(tc.oracle.Response.Errors, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, serverWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
			line, col := firstDateLiteral(tc.input)
			for i, e := range st.Diag.Errs {
				if e.Code != "cfg.yaml" {
					t.Errorf("errors[%d] %q has code %q, want cfg.yaml (SPEC §5.4)", i, e.Msg, e.Code)
				}
				if spec, ok := check.Find(check.ID(e.Code)); !ok || spec.Severity != check.SeverityBlock || !spec.Implemented {
					t.Errorf("errors[%d] %q: %s is not an implemented Block check of the catalog (SPEC §5.4)", i, e.Msg, e.Code)
				}
				if e.Pos.File != rootFile || e.Pos.Line != line || e.Pos.Col != col {
					t.Errorf("errors[%d] %q is positioned at %q, want %s:%d:%d - the scalar refused",
						i, e.Msg, e.Pos.String(), rootFile, line, col)
				}
			}
			if tc.oracle.Response.Valid && st.Typed == nil {
				t.Errorf("glci stops short of phase 8 on an answer the server accepts")
			}
		})
	}
}

func TestDateSimulatedAgreesWithStatic(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, dateCasesDir)
	same := 0
	for _, tc := range cases {
		sim := loadSimulated(t, dateCasesDir, tc.name)
		if sim.Signature.Instance.Version != tc.oracle.Signature.Instance.Version {
			t.Errorf("%s: simulated answer taken on %s, static on %s; the two modes are compared on one instance",
				tc.name, sim.Signature.Instance.Version, tc.oracle.Signature.Instance.Version)

			continue
		}
		st, ss := tc.oracle.Response, sim.Response
		if ss.Valid != st.Valid || !slices.Equal(ss.Errors, st.Errors) || !slices.Equal(ss.Warnings, st.Warnings) || ss.MergedYAML != st.MergedYAML {
			t.Errorf("%s: the simulated answer differs from the static one: valid %v/%v, errors %q/%q",
				tc.name, ss.Valid, st.Valid, ss.Errors, st.Errors)

			continue
		}
		same++
	}
	t.Logf("%d/%d date cases: the simulated answer is the static one", same, len(cases))
}
