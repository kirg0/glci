package resolve_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const invalidExpression = " if invalid expression syntax"

const (
	adviceReference  = "a variable in rules:if is referenced only as $VAR"
	adviceNumber     = "GitLab has no number literal in rules:if"
	adviceRelational = "GitLab does not support comparing values in rules:if"
)

func TestRulesIfAgainstTheOracle(t *testing.T) {
	t.Parallel()

	const name = "neg.rules-if-literal"
	dir := filepath.FromSlash(needsCasesDir + "/" + name)

	var o needsOracleAnswer
	decodeOracleFile(t, filepath.Join(dir, "oracle.json"), &o)
	if o.Signature.Case != name {
		t.Fatalf("oracle.json is signed for case %q", o.Signature.Case)
	}
	v, err := gitlabver.Parse(o.Signature.Instance.Version)
	if err != nil {
		t.Fatalf("signature version %q: %v", o.Signature.Instance.Version, err)
	}
	if !v.Equal(gitlabver.OracleInstance()) {
		t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)", v, gitlabver.OracleInstance())
	}
	if diff := cmp.Diff(o.ResponseStatic.Errors, o.ResponseSimulated.Errors, cmpopts.EquateEmpty()); diff != "" {
		t.Fatalf("the two answers disagree (-static +simulated):\n%s\na config-scoped error is the same in both", diff)
	}

	src, err := os.ReadFile(filepath.Join(dir, "input", ".gitlab-ci.yml"))
	if err != nil {
		t.Fatalf("read input: %v", err)
	}
	st, _ := resolveThroughTyped(t, src, resolve.TypedPhaseOptions{})

	if diff := cmp.Diff(distinctTexts(o.ResponseStatic.Errors), diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("errors (-oracle, each text once +glci):\n%s", diff)
	}
	if diff := cmp.Diff(o.ResponseStatic.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("warnings (-oracle +glci):\n%s", diff)
	}

	line := lineOf(t, src, "- if:")
	for i, e := range st.Diag.Errs {
		if e.Code != "cfg.rules" {
			t.Errorf("errors[%d] %q has code %q, want cfg.rules (SPEC §5.4)", i, e.Msg, e.Code)
		}
		if spec, ok := check.Find(check.ID(e.Code)); !ok || spec.Severity != check.SeverityBlock {
			t.Errorf("errors[%d] %q: %s is not a Block check of the catalog", i, e.Msg, e.Code)
		}
		if e.Pos.File != rootFile || e.Pos.Line != line {
			t.Errorf("errors[%d] %q is positioned at %q, want %s:%d - the rule whose if: does not parse", i, e.Msg, e.Pos.String(), rootFile, line)
		}
		if !strings.Contains(e.Hint, adviceNumber) {
			t.Errorf("errors[%d] hint = %q, want the number advice of ADR-0168 (%q)", i, e.Hint, adviceNumber)
		}
	}
}

func TestSpecRefusesARuleIfThatDoesNotParse(t *testing.T) {
	t.Parallel()

	header := func(cond string) string {
		return "spec:\n  inputs:\n    mode:\n      default: a\n" +
			"    x:\n      rules:\n" +
			"        - if: '" + cond + "'\n          default: b\n"
	}

	tests := []struct {
		name    string
		cond    string
		version string
		hint    string
	}{
		{name: "a percent reference", cond: `%MODE% == "a"`, hint: adviceReference},
		{name: "a braced reference", cond: `${MODE} == "a"`, hint: adviceReference},
		{name: "a bare number", cond: `$[[ inputs.mode ]] == 5`, hint: adviceNumber},
		{name: "a relational operator", cond: `$[[ inputs.mode ]] > "a"`, hint: adviceRelational},
		{name: "an unclosed parenthesis", cond: `($[[ inputs.mode ]] == "a"`, hint: "Unprocessable token found in parse tree"},
		{name: "an empty condition", cond: ``, hint: "at offset"},
		{name: "a unary not below its release", cond: `!$[[ inputs.mode ]]`, version: "18.10",
			hint: "is available since GitLab 18.11, target version is 18.10"},
		{name: "a comparison of an input with a string", cond: `$[[ inputs.mode ]] == "a"`},
		{name: "a regex match", cond: `$[[ inputs.mode ]] =~ /^a/`},
		{name: "a unary not on the newest release", cond: `!$[[ inputs.mode ]]`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := specOf(t, header(tt.cond), tt.version)
			if tt.hint == "" {
				if !diags.IsEmpty() {
					t.Fatalf("phase 3b reported %v, want nothing: the condition parses", messages(diags))
				}

				return
			}
			if len(diags.Errs) != 1 {
				t.Fatalf("phase 3b reported %v, want one cfg.rules about the condition", messages(diags))
			}
			e := diags.Errs[0]
			if e.Code != "cfg.rules" {
				t.Errorf("code = %q, want cfg.rules - the check of the expression, not cfg.spec (SPEC §5.4)", e.Code)
			}
			if !strings.HasSuffix(e.Msg, invalidExpression) {
				t.Errorf("message = %q, want it to end with %q, the server's sentence", e.Msg, invalidExpression)
			}
			if e.Pos.Line != 7 {
				t.Errorf("positioned at %s, want line 7 - the rule, not the input or the rules: key", e.Pos.String())
			}
			if !strings.Contains(e.Hint, tt.hint) {
				t.Errorf("hint = %q, want it to hold %q", e.Hint, tt.hint)
			}
		})
	}
}

const includeRuleWhenOracle = "include_rules_when"

func includeRuleLocation(t *testing.T) (string, lintCase) {
	t.Helper()

	for _, tc := range loadLintCases(t, valuesCasesDir) {
		if tc.name != includeRuleWhenOracle {
			continue
		}
		if !signedByOracleInstance(t, tc) {
			t.Skipf("answer %s taken on %s, the oracle instance is %s: not applicable (ADR-0082)",
				tc.name, tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
		}
		if len(tc.oracle.Response.Errors) != 1 {
			t.Fatalf("answer %s holds %d errors, want the one about when:", tc.name, len(tc.oracle.Response.Errors))
		}
		text := tc.oracle.Response.Errors[0]
		loc, ok := strings.CutSuffix(text, " when unknown value: bogus")
		if !ok {
			t.Fatalf("answer %s says %q, want a sentence about when: bogus", tc.name, text)
		}

		return loc, tc
	}
	t.Fatalf("no answer %s under %s", includeRuleWhenOracle, valuesCasesDir)

	return "", lintCase{}
}

func TestIncludeRefusesARuleWhenOutsideItsList(t *testing.T) {
	t.Parallel()

	for _, tc := range loadLintCases(t, valuesCasesDir) {
		if tc.name != includeRuleWhenOracle && tc.name != "include_rules_when_on_failure" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if !signedByOracleInstance(t, tc) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)",
					tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			_, diags := run(t, repo(t, nil), string(tc.input))
			got := rulesDiags(diags)
			if diff := cmp.Diff(distinctTexts(tc.oracle.Response.Errors), diagMessages(errs.List{Errs: got})); diff != "" {
				t.Errorf("cfg.rules of phase 3 (-oracle +glci):\n%s\nall of phase 3: %v", diff, diagMessages(diags))
			}
		})
	}
}

func TestIncludeRefusesARuleIfThatDoesNotParse(t *testing.T) {
	t.Parallel()

	loc, _ := includeRuleLocation(t)
	t.Logf("oracle open: the if: sentence of an include rule is derived as %q", loc+invalidExpression)

	tests := []struct {
		name string
		cond string
		hint string
	}{
		{name: "a braced reference", cond: `${INCLUDE_IT} == "yes"`, hint: adviceReference},
		{name: "a relational operator", cond: `$N > "1"`, hint: adviceRelational},
		{name: "an empty condition", cond: ``, hint: "at offset"},
		{name: "a condition that parses", cond: `$INCLUDE_IT == "yes"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "include:\n  - local: inc.yml\n    rules:\n      - if: '" + tt.cond + "'\n" +
				"build:\n  script: [make]\n"
			root := repo(t, map[string]string{"inc.yml": "test:\n  script: [make test]\n"})

			_, diags := run(t, root, src)
			got := rulesDiags(diags)
			if tt.hint == "" {
				if len(got) != 0 {
					t.Fatalf("phase 3 reported %v under cfg.rules, want none: the condition parses", diagMessages(errs.List{Errs: got}))
				}

				return
			}
			if len(got) != 1 {
				t.Fatalf("phase 3 reported %v, want one cfg.rules about the condition", diagMessages(diags))
			}
			e := got[0]
			if want := loc + invalidExpression; e.Msg != want {
				t.Errorf("message = %q, want %q - the location the oracle gives a rule of include:", e.Msg, want)
			}
			if e.Pos.Line != 4 {
				t.Errorf("positioned at %s, want line 4 - the rule", e.Pos.String())
			}
			if !strings.Contains(e.Hint, tt.hint) {
				t.Errorf("hint = %q, want it to hold %q", e.Hint, tt.hint)
			}
		})
	}
}

func rulesDiags(l errs.List) []errs.Error {
	var out []errs.Error
	for _, e := range l.Errs {
		if e.Code == "cfg.rules" {
			out = append(out, e)
		}
	}

	return out
}

func lineOf(t *testing.T, src []byte, sub string) int {
	t.Helper()

	for i, line := range strings.Split(string(src), "\n") {
		if strings.Contains(line, sub) {
			return i + 1
		}
	}
	t.Fatalf("the input holds no line with %q", sub)

	return 0
}
