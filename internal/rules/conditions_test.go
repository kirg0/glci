package rules_test

import (
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/rules"
)

const conditionsSeed = 20261027

type conditionsCase struct {
	name   string
	why    string
	target string
	rules  []model.Rule
	ctx    func(t *testing.T) rules.Context
}

type conditionsExpr struct {
	name   string
	why    string
	target string
	expr   string
	env    func(t *testing.T) rules.MapEnv
}

func emptyEnv(*testing.T) rules.MapEnv { return rules.MapEnv{} }

func conditionsExprs(t *testing.T) []conditionsExpr {
	t.Helper()

	var out []conditionsExpr
	for _, row := range loadLexerTable(t).Cases {
		out = append(out, conditionsExpr{
			name: "lexer.yaml/" + row.Name, target: row.Target, expr: row.Expr, env: emptyEnv,
			why: "a lexer error is cached with the tokens; a cached text must lex and fail as a fresh one",
		})
	}
	for _, row := range loadParserTable(t).Cases {
		out = append(out, conditionsExpr{
			name: "parser.yaml/" + row.Name, target: row.Target, expr: row.Expr, env: emptyEnv,
			why: "the tree is parsed once per text; a parser error or a version gate must come back the same",
		})
	}
	for _, row := range loadEvalTable(t).Cases {
		out = append(out, conditionsExpr{
			name: "eval.yaml/" + row.Name, expr: row.Expr,
			env: func(t *testing.T) rules.MapEnv { return envOf(t, row) },
			why: "a shared tree is evaluated under another environment each time and must not keep state from the last",
		})
	}

	return out
}

func conditionsCases(t *testing.T) []conditionsCase {
	t.Helper()

	var out []conditionsCase
	for _, row := range loadDecideTable(t).Cases {
		out = append(out, conditionsCase{
			name: "decide.yaml/" + row.Name, rules: rulesOf(row),
			ctx: func(t *testing.T) rules.Context {
				ctx, _, _ := decideContext(t, row)

				return ctx
			},
			why: "a whole decision, clauses and variables included, read through cached conditions",
		})
	}
	for _, e := range conditionsExprs(t) {
		out = append(out, conditionsCase{
			name: e.name, why: e.why, target: e.target, rules: []model.Rule{{If: e.expr}},
			ctx: func(t *testing.T) rules.Context {
				return rules.Context{Env: e.env(t), Target: lexTarget(t, e.target)}
			},
		})
	}

	return out
}

func TestDecideWithSharedConditionsAgreesWithFreshOnes(t *testing.T) {
	t.Parallel()

	cases := conditionsCases(t)
	rng := rand.New(rand.NewPCG(conditionsSeed, conditionsSeed))
	shared := map[string]*rules.Conditions{}
	for pass := 1; pass <= 2; pass++ {
		order := rng.Perm(len(cases))
		for _, i := range order {
			c := cases[i]
			conds, ok := shared[c.target]
			if !ok {
				conds = rules.NewConditions(lexTarget(t, c.target))
				shared[c.target] = conds
			}

			fresh := c.ctx(t)
			want, wantErr := rules.Decide(c.rules, fresh)
			reused := c.ctx(t)
			reused.Conditions = conds
			got, err := rules.Decide(c.rules, reused)

			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("pass %d, %s: Decide with shared Conditions (-fresh +shared):\n%s\nwhy: %s", pass, c.name, diff, c.why)
			}
			if !reflect.DeepEqual(wantErr, err) {
				t.Errorf("pass %d, %s: error with shared Conditions = %#v, fresh %#v\nwhy: %s", pass, c.name, err, wantErr, c.why)
			}
		}
	}
	t.Logf("%d cases, two passes in a seeded order (seed %d), %d targets", len(cases), conditionsSeed, len(shared))
}

func padded(expr string) string { return expr + " " }

func unpadDecision(d model.RuleDecision, expr string) model.RuleDecision {
	d.Rule = nil
	for i := range d.Evaluations {
		if d.Evaluations[i].Condition == padded(expr) {
			d.Evaluations[i].Condition = expr
		}
	}

	return d
}

func TestDecideReadsTheSameTextTwiceInOneCall(t *testing.T) {
	t.Parallel()

	for _, e := range conditionsExprs(t) {
		target := lexTarget(t, e.target)
		ctx := func() rules.Context { return rules.Context{Env: e.env(t), Target: target} }

		twice := []model.Rule{{If: e.expr}, {If: e.expr}}
		apart := []model.Rule{{If: e.expr}, {If: padded(e.expr)}}
		got, err := rules.Decide(twice, ctx())
		want, wantErr := rules.Decide(apart, ctx())

		if got.Matched && got.Index == 1 && got.Rule != &twice[1] {
			t.Errorf("%s: the matched rule is not the second of the call", e.name)
		}
		if diff := cmp.Diff(unpadDecision(want, e.expr), unpadDecision(got, e.expr)); diff != "" {
			t.Errorf("%s: rules [e, e] against [e, e+\" \"] (-apart +twice):\n%s\nwhy: the second text is served from the cache of the call; %s", e.name, diff, e.why)
		}
		if !reflect.DeepEqual(wantErr, err) {
			t.Errorf("%s: error of [e, e] = %#v, of [e, e+\" \"] %#v\nwhy: %s", e.name, err, wantErr, e.why)
		}
	}
}

func unpadVerdicts(vs []model.PolicyVerdict, exprs []string) []model.PolicyVerdict {
	out := make([]model.PolicyVerdict, len(vs))
	for i, v := range vs {
		for _, e := range exprs {
			if v.Match == padded(e) {
				v.Match = e
			}
			v.Reason = strings.ReplaceAll(v.Reason, strconv.Quote(padded(e))+": ", strconv.Quote(e)+": ")
		}
		out[i] = v
	}

	return out
}

func unpadPolicy(d model.PolicyDecision, exprs []string) model.PolicyDecision {
	d.Only = unpadVerdicts(d.Only, exprs)
	d.Except = unpadVerdicts(d.Except, exprs)

	return d
}

func doubledFilter(f *model.Filter, pad bool) *model.Filter {
	if f == nil {
		return nil
	}
	out := *f
	out.Variables = append([]string(nil), f.Variables...)
	for _, e := range f.Variables {
		if pad {
			e = padded(e)
		}
		out.Variables = append(out.Variables, e)
	}

	return &out
}

type policyRun struct {
	name   string
	why    string
	only   *model.Filter
	except *model.Filter
	ctx    func(t *testing.T) rules.PolicyContext
}

func checkPolicyTwice(t *testing.T, r policyRun) {
	t.Helper()

	var exprs []string
	for _, f := range []*model.Filter{r.only, r.except} {
		if f != nil {
			exprs = append(exprs, f.Variables...)
		}
	}
	got, err := rules.DecidePolicy(doubledFilter(r.only, false), doubledFilter(r.except, false), r.ctx(t))
	want, wantErr := rules.DecidePolicy(doubledFilter(r.only, true), doubledFilter(r.except, true), r.ctx(t))
	if diff := cmp.Diff(unpadPolicy(want, exprs), unpadPolicy(got, exprs)); diff != "" {
		t.Errorf("%s: only/except:variables [e..., e...] against [e..., e+\" \"...] (-apart +twice):\n%s\nwhy: %s", r.name, diff, r.why)
	}
	if !reflect.DeepEqual(wantErr, err) {
		t.Errorf("%s: error of the doubled list = %#v, of the padded one %#v\nwhy: %s", r.name, err, wantErr, r.why)
	}
}

func TestOnlyVariablesReadsTheSameTextTwice(t *testing.T) {
	t.Parallel()

	runs := 0
	for _, row := range loadPolicyTable(t).Cases {
		only := filterOf(t, row.Name, "only", row.Only)
		except := filterOf(t, row.Name, "except", row.Except)
		if (only == nil || len(only.Variables) == 0) && (except == nil || len(except.Variables) == 0) {
			continue
		}
		runs++
		checkPolicyTwice(t, policyRun{
			name: "policy.yaml/" + row.Name, only: only, except: except,
			why: "only:variables reads its list through one Conditions (policy.go variablesVerdict); a repeat is served from it",
			ctx: func(t *testing.T) rules.PolicyContext {
				ctx, _ := policyContext(t, row)

				return ctx
			},
		})
	}
	for _, e := range conditionsExprs(t) {
		runs++
		checkPolicyTwice(t, policyRun{
			name: e.name, only: &model.Filter{Variables: []string{e.expr}},
			why: "a lexer or parser error is a reason, not a stop, so the repeat reaches the cached error; " + e.why,
			ctx: func(t *testing.T) rules.PolicyContext {
				return rules.PolicyContext{Ref: "main", Source: "push", Env: e.env(t), Target: lexTarget(t, e.target)}
			},
		})
	}
	if runs == 0 {
		t.Fatal("no row reached only:variables; the property was checked on nothing")
	}
	t.Logf("%d filters with variables, each doubled", runs)
}
