package resolve_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/rules"
)

const limitsCode = "cfg.limits"

const tooManyTokens = "Too many tokens!"

func tokenExpr(t *testing.T, n int) string {
	t.Helper()

	comparisons := func(k int) string {
		return strings.TrimSuffix(strings.Repeat(`$A == "x" && `, k), " && ")
	}
	var expr string
	switch n {
	case rules.MaxTokens - 1:
		expr = comparisons(25)
	case rules.MaxTokens:
		expr = "!$B && $C && " + comparisons(24)
	default:
		t.Fatalf("tokenExpr(%d): only the two sides of MaxTokens are built", n)
	}

	newest := gitlabver.Target{Version: gitlabver.LatestKnown()}
	tokens, err := rules.Lex(expr, newest)
	switch {
	case n < rules.MaxTokens && (err != nil || len(tokens) != n):
		t.Fatalf("the fixture of %d tokens lexes to %d tokens, err %v", n, len(tokens), err)
	case n >= rules.MaxTokens && !rules.IsTooManyTokens(err):
		t.Fatalf("the fixture of %d tokens lexes with err %v, want %q", n, err, tooManyTokens)
	}
	if n == rules.MaxTokens {
		if _, err := rules.Lex(strings.TrimPrefix(expr, "!"), newest); err != nil {
			t.Fatalf("the fixture of %d tokens without its unary not does not lex: %v", n, err)
		}
	}

	return expr
}

type ruleTokensSite struct {
	name string
	// Derived from cfg.rules' location, not measured (oracle-open)
	loc  string
	line int
	run  func(t *testing.T, cond string) (diags, warns errs.List)
}

func ruleTokensSites() []ruleTokensSite {
	typed := func(src string) func(t *testing.T, cond string) (errs.List, errs.List) {
		return func(t *testing.T, cond string) (errs.List, errs.List) {
			t.Helper()

			parsed, diags := resolve.Parse("ci.yml", []byte(fmt.Sprintf(src, cond)))
			if !diags.IsEmpty() {
				t.Fatalf("parse: %v", diags.Error())
			}
			res, diags := runTyped(t, "ci.yml", parsed.Body, typedOptions{})

			return diags, res.Warnings
		}
	}

	return []ruleTokensSite{
		{
			name: "a job rule (phase 8)", loc: "jobs:build:rules:rule", line: 4,
			run: typed("build:\n  script: [make]\n  rules:\n    - if: '%s'\n"),
		},
		{
			name: "a workflow rule (phase 8)", loc: "workflow:rules:rule", line: 3,
			run: typed("workflow:\n  rules:\n    - if: '%s'\nbuild:\n  script: [make]\n"),
		},
		{
			name: "a rule of trigger include (phase 8)", loc: "jobs:build:trigger:include:include:rules:rule", line: 6,
			run: typed("build:\n  trigger:\n    include:\n      - local: child.yml\n        rules:\n          - if: '%s'\n"),
		},
		{
			name: "a rule of include (phase 3a)", loc: "include:rule", line: 4,
			run: func(t *testing.T, cond string) (errs.List, errs.List) {
				t.Helper()

				src := "include:\n  - local: inc.yml\n    rules:\n      - if: '" + cond + "'\nbuild:\n  script: [make]\n"
				root := repo(t, map[string]string{"inc.yml": "test:\n  script: [make test]\n"})
				res, diags := run(t, root, src)
				if res.Refused {
					t.Errorf("phase 3 halted the run on %v; a cfg.limits warning stops nothing", diagMessages(diags))
				}

				return diags, res.Warnings
			},
		},
		{
			name: "a rule of spec inputs (phase 3b)", loc: "spec:inputs:x:rules", line: 7,
			run: func(t *testing.T, cond string) (errs.List, errs.List) {
				t.Helper()

				header := "spec:\n  inputs:\n    mode:\n      default: a\n" +
					"    x:\n      rules:\n" +
					"        - if: '" + cond + "'\n          default: b\n"
				res, diags := readSpec(t, header, "")

				return diags, res.Warnings
			},
		},
	}
}

func TestRuleIfTokenLimitIsCfgLimits(t *testing.T) {
	t.Parallel()

	if spec, ok := check.Find(check.ID(limitsCode)); !ok || spec.Severity != check.SeverityWarn {
		t.Fatalf("%s is not a Warn check of the catalog (SPEC §5.4)", limitsCode)
	}

	for _, site := range ruleTokensSites() {
		t.Run(site.name, func(t *testing.T) {
			t.Parallel()

			t.Run("99 tokens", func(t *testing.T) {
				t.Parallel()

				diags, warns := site.run(t, tokenExpr(t, rules.MaxTokens-1))
				if !diags.IsEmpty() || !warns.IsEmpty() {
					t.Errorf("an if: of 99 tokens drew errors %v and warnings %v, want nothing: MAX_TOKENS refuses 100",
						diagMessages(diags), diagMessages(warns))
				}
			})

			t.Run("100 tokens", func(t *testing.T) {
				t.Parallel()

				diags, warns := site.run(t, tokenExpr(t, rules.MaxTokens))
				if !diags.IsEmpty() {
					t.Errorf("errors = %v, want none: the token limit is a cfg.limits warning, not cfg.rules (SPEC §5.4)", diagMessages(diags))
				}
				if warns.Len() != 1 {
					t.Fatalf("warnings = %v, want one cfg.limits about the if:", diagMessages(warns))
				}
				w := warns.Errs[0]
				if w.Code != limitsCode {
					t.Errorf("code = %q, want %s", w.Code, limitsCode)
				}
				if w.Pos.Line != site.line {
					t.Errorf("positioned at %s, want line %d - the if: value", w.Pos.String(), site.line)
				}
				if !strings.Contains(w.Hint, tooManyTokens) {
					t.Errorf("hint = %q, want the lexer's %q", w.Hint, tooManyTokens)
				}
				if !strings.HasPrefix(w.Msg, site.loc+" if ") {
					t.Errorf("message = %q, want it located at %q, the rule cfg.rules names", w.Msg, site.loc)
				}
			})
		})
	}
}

func includeRuleLimitLoc(t *testing.T) string {
	t.Helper()

	const derived = "include:rule"
	for _, tc := range loadLintCases(t, valuesCasesDir) {
		if tc.name != includeRuleWhenOracle || !signedByOracleInstance(t, tc) || len(tc.oracle.Response.Errors) != 1 {
			continue
		}
		if loc, ok := strings.CutSuffix(tc.oracle.Response.Errors[0], " when unknown value: bogus"); ok {
			return loc
		}
	}
	t.Logf("no answer %s of the oracle instance %s; the location is glci's %q", includeRuleWhenOracle, gitlabver.OracleInstance(), derived)

	return derived
}

func TestIncludeRulePathsLimit(t *testing.T) {
	t.Parallel()

	loc := includeRuleLimitLoc(t)
	paths := func(n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf("f%02d", i+1)
		}

		return "[" + strings.Join(items, ", ") + "]"
	}

	existsArray := func(n int) string { return "exists:\n          " + paths(n) }
	existsPaths := func(n int) string { return "exists:\n          paths:\n            " + paths(n) }
	changesArray := func(n int) string { return "changes:\n          " + paths(n) }
	changesPaths := func(n int) string {
		return "changes:\n          paths:\n            " + paths(n) + "\n          compare_to: main"
	}

	tests := []struct {
		name string
		rule func(n int) string
		n    int
		want string
		line int
	}{
		{name: "an exists array of 51 has no limit", rule: existsArray, n: 51},
		{name: "an exists array of 200 has no limit", rule: existsArray, n: 200},
		{name: "exists paths of 50", rule: existsPaths, n: 50},
		{
			name: "exists paths of 51", rule: existsPaths, n: 51,
			want: loc + ":exists paths has too many entries (maximum 50)", line: 6,
		},
		{name: "a changes array of 50", rule: changesArray, n: 50},
		{
			name: "a changes array of 51", rule: changesArray, n: 51,
			want: loc + ":changes config has too many entries (maximum 50)", line: 5,
		},
		{name: "changes paths of 50 with compare_to", rule: changesPaths, n: 50},
		{
			name: "changes paths of 51 with compare_to", rule: changesPaths, n: 51,
			want: loc + ":changes paths has too many entries (maximum 50)", line: 6,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "include:\n  - local: inc.yml\n    rules:\n      - " + tt.rule(tt.n) + "\nbuild:\n  script: [make]\n"
			root := repo(t, map[string]string{"inc.yml": "test:\n  script: [make test]\n"})

			res, diags := run(t, root, src)
			if !diags.IsEmpty() {
				t.Errorf("errors = %v, want none: the paths limit is a warning", diagMessages(diags))
			}
			if res.Refused {
				t.Error("phase 3 halted the run; a cfg.limits warning stops nothing")
			}
			got := codeOnly(res.Warnings, limitsCode)
			if tt.want == "" {
				if len(got) != 0 {
					t.Errorf("warnings = %v, want no cfg.limits", diagMessages(res.Warnings))
				}

				return
			}
			if len(got) != 1 {
				t.Fatalf("warnings = %v, want one cfg.limits about the list", diagMessages(res.Warnings))
			}
			if got[0].Msg != tt.want {
				t.Errorf("message = %q, want %q (derived, oracle-open)", got[0].Msg, tt.want)
			}
			if got[0].Pos.File != rootFile || got[0].Pos.Line != tt.line {
				t.Errorf("positioned at %s, want %s:%d - the list", got[0].Pos.String(), rootFile, tt.line)
			}
		})
	}
}

func TestIncludeRulePathsLimitInAnIncludedFile(t *testing.T) {
	t.Parallel()

	items := make([]string, 51)
	for i := range items {
		items[i] = fmt.Sprintf("f%02d", i+1)
	}
	inc := "include:\n  - local: deep.yml\n    rules:\n      - changes:\n          [" + strings.Join(items, ", ") + "]\n" +
		"test:\n  script: [make test]\n"
	root := repo(t, map[string]string{
		"inc.yml":  inc,
		"deep.yml": "deep:\n  script: [make deep]\n",
	})

	res, diags := run(t, root, "include:\n  - local: inc.yml\nbuild:\n  script: [make]\n")
	if !diags.IsEmpty() {
		t.Errorf("errors = %v, want none", diagMessages(diags))
	}
	got := codeOnly(res.Warnings, limitsCode)
	if len(got) != 1 {
		t.Fatalf("warnings = %v, want one cfg.limits in inc.yml", diagMessages(res.Warnings))
	}
	if !strings.HasSuffix(got[0].Pos.File, "inc.yml") || got[0].Pos.Line != 5 {
		t.Errorf("positioned at %s, want inc.yml:5 - the list in the file that wrote it", got[0].Pos.String())
	}
}

func codeOnly(l errs.List, code string) []errs.Error {
	var out []errs.Error
	for _, e := range l.Errs {
		if e.Code == code {
			out = append(out, e)
		}
	}

	return out
}
