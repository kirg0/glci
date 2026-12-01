package rules

import (
	"errors"
	"fmt"
	"slices"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
)

type Context struct {
	Env        Env
	Target     gitlabver.Target
	Conditions *Conditions
	Changes    *Changes
	Exists     *Exists
	Expand     Expander
	Masked     func(name string) bool
	MaskText   func(string) string
}

func (c Context) mask(s string) string {
	if c.MaskText == nil || s == "" {
		return s
	}
	return c.MaskText(s)
}

type RuleError struct {
	Index int
	Err   error
}

func (e *RuleError) Error() string { return e.Err.Error() }

func (e *RuleError) Unwrap() error { return e.Err }

func (e *RuleError) SeedText(job string) string {
	return "Failed to parse rule for " + job + ": " + e.Err.Error()
}

type ConditionError struct {
	Index int
	Err   error
}

func (e *ConditionError) Error() string { return e.Err.Error() }

func (e *ConditionError) Unwrap() error { return e.Err }

func defaultClauses(r *model.Rule) []model.ClauseKind {
	var out []model.ClauseKind
	if r.If != "" {
		out = append(out, model.ClauseIf)
	}
	if r.Changes != nil {
		out = append(out, model.ClauseChanges)
	}
	if r.Exists != nil {
		out = append(out, model.ClauseExists)
	}
	return out
}

func clauseOrder(r *model.Rule) ([]model.ClauseKind, error) {
	if r.Clauses == nil {
		return defaultClauses(r), nil
	}
	var seen [model.ClauseExists + 1]bool
	for _, k := range r.Clauses {
		if k < model.ClauseIf || k > model.ClauseExists {
			return nil, fmt.Errorf("rules: clause kind %d is not a clause", k)
		}
		if seen[k] {
			return nil, fmt.Errorf("rules: clause %s is listed twice", k)
		}
		seen[k] = true
	}
	switch {
	case seen[model.ClauseChanges] != (r.Changes != nil):
		return nil, errors.New("rules: Clauses disagrees with the rule about changes")
	case seen[model.ClauseExists] != (r.Exists != nil):
		return nil, errors.New("rules: Clauses disagrees with the rule about exists")
	case r.If != "" && !seen[model.ClauseIf]:
		return nil, errors.New("rules: Clauses leaves out the rule's if")
	}
	// No check for a listed if with an empty condition: that is if: "" as written, ADR-0172 D2
	return r.Clauses, nil
}

func Decide(rules []model.Rule, ctx Context) (model.RuleDecision, error) {
	d := model.RuleDecision{Index: -1}
	if ctx.Env == nil {
		ctx.Env = MapEnv{}
	}
	conds := ctx.Conditions
	if conds == nil {
		conds = NewConditions(ctx.Target)
	}
	for i := range rules {
		r := &rules[i]
		ev, err := evaluate(i, r, ctx, conds)
		d.Evaluations = append(d.Evaluations, ev)
		if err != nil {
			return d, err
		}
		if ev.Satisfied {
			d.Matched, d.Index, d.Rule = true, i, r
			return d, nil
		}
	}
	return d, nil
}

// Conditions reads each rules:if text once for a target; the tokens and the tree are shared read-only
type Conditions struct {
	target gitlabver.Target
	table  []lexeme
	memo   map[string]*condition
}

type condition struct {
	tokens []Token
	err    error
	parsed bool
	node   *Node
	perr   error
}

func NewConditions(t gitlabver.Target) *Conditions {
	return &Conditions{target: t, memo: map[string]*condition{}}
}

func (c *Conditions) of(expr string) *condition {
	if cond, ok := c.memo[expr]; ok {
		return cond
	}
	if c.table == nil {
		c.table = lexemes(c.target)
	}
	cond := &condition{}
	cond.tokens, cond.err = lex(c.table, expr, c.target)
	c.memo[expr] = cond

	return cond
}

func (c *condition) parse() (*Node, error) {
	if !c.parsed {
		c.node, c.perr = parseLexed(c.tokens, c.err)
		c.parsed = true
	}

	return c.node, c.perr
}

func evaluate(i int, r *model.Rule, ctx Context, conds *Conditions) (model.RuleEvaluation, error) {
	ev := model.RuleEvaluation{Index: i, Condition: r.If}
	order, err := clauseOrder(r)
	if err != nil {
		return ev, err
	}
	var cond *condition
	if slices.Contains(order, model.ClauseIf) {
		cond = conds.of(r.If)
		ev.Variables = conditionVariables(cond, ctx)
	}
	for _, k := range order {
		v, err := clause(i, k, r, cond, ctx)
		if v.Kind != 0 {
			ev.Clauses = append(ev.Clauses, v)
		}
		if err != nil {
			return ev, err
		}
		if !v.Satisfied {
			return ev, nil
		}
	}
	ev.Satisfied = true
	return ev, nil
}

func clause(i int, k model.ClauseKind, r *model.Rule, cond *condition, ctx Context) (model.ClauseVerdict, error) {
	switch k {
	case model.ClauseIf:
		return ifClause(i, cond, ctx)
	case model.ClauseChanges:
		if ctx.Changes == nil {
			return model.ClauseVerdict{}, fmt.Errorf("rules: rule %d has changes but the context has no Changes", i)
		}
		cd, err := ctx.Changes.Eval(*r.Changes, ctx.Expand)
		if err != nil {
			return model.ClauseVerdict{Kind: k, Reason: ctx.mask(err.Error())}, &RuleError{Index: i, Err: err}
		}
		return model.ClauseVerdict{Kind: k, Satisfied: cd.Satisfied, Reason: ctx.mask(cd.Reason), Pattern: ctx.mask(cd.Pattern), Path: ctx.mask(cd.Path)}, nil
	case model.ClauseExists:
		if ctx.Exists == nil {
			return model.ClauseVerdict{}, fmt.Errorf("rules: rule %d has exists but the context has no Exists", i)
		}
		ed := ctx.Exists.Eval(*r.Exists, ctx.Expand)
		return model.ClauseVerdict{Kind: k, Satisfied: ed.Satisfied, Reason: ctx.mask(ed.Reason), Pattern: ctx.mask(ed.Pattern), Path: ctx.mask(ed.Path)}, nil
	default:
		return model.ClauseVerdict{}, fmt.Errorf("rules: clause kind %d is not a clause", k)
	}
}

func ifClause(i int, cond *condition, ctx Context) (model.ClauseVerdict, error) {
	v := model.ClauseVerdict{Kind: model.ClauseIf}
	node, err := cond.parse()
	if err != nil {
		v.Reason = err.Error()
		return v, nil
	}
	ok, err := Truthful(node, ctx.Env)
	if err != nil {
		v.Reason = err.Error()
		return v, &ConditionError{Index: i, Err: err}
	}
	v.Satisfied = ok
	return v, nil
}

func conditionVariables(cond *condition, ctx Context) []model.ConditionVariable {
	if cond.err != nil {
		return nil
	}
	tokens := cond.tokens
	type key struct {
		input bool
		name  string
	}
	seen := map[key]bool{}
	var out []model.ConditionVariable
	for _, tok := range tokens {
		if tok.Kind != KindVariable && tok.Kind != KindInput {
			continue
		}
		input := tok.Kind == KindInput
		if seen[key{input, tok.Value}] {
			continue
		}
		seen[key{input, tok.Value}] = true

		cv := model.ConditionVariable{Name: tok.Value, Input: input}
		var raw any
		if input {
			raw = ctx.Env.Input(tok.Value)
		} else {
			raw = ctx.Env.Variable(tok.Value)
		}
		if raw != nil {
			cv.Defined = true
			if !input && ctx.Masked != nil && ctx.Masked(tok.Value) {
				cv.Masked = true
			} else {
				cv.Value = rubyToS(raw)
			}
		}
		out = append(out, cv)
	}
	return out
}
