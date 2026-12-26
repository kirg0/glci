package resolve

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
)

func isWithheld(c vars.Collection, name string) bool {
	v, ok := c.Lookup(name)

	return ok && v.Withheld
}

func withheldRef(refs []vars.Ref, c vars.Collection) string {
	for _, ref := range refs {
		if isWithheld(c, ref.Name) {
			return ref.Name
		}
	}

	return ""
}

func (d Directive) hides(text string) bool {
	return d.secret != "" && strings.Contains(text, vars.MaskText)
}

func (d Directive) projectPath(written string) string {
	path := strings.ToLower(written)
	if d.secret != "" {
		path = strings.ReplaceAll(path, strings.ToLower(vars.MaskText), vars.MaskText)
	}

	return path
}

func (d Directive) source(fetch func() ([]byte, error)) func() ([]byte, error) {
	if d.secret == "" {
		return fetch
	}

	return func() ([]byte, error) {
		return nil, errors.New("its address names secret " + strconv.Quote(d.secret) + ", whose value is not sent")
	}
}

// A copy and a mirror are read from an address of config.yml, not from that of the include
func (f *fetcher) addressWithheld(d Directive, form Form, rule IncludeRule, shown, what string) bool {
	if d.secret == "" || rule.Strategy.copied() || rule.Strategy == StrategyMirror {
		return false
	}
	before := f.diags.Len()
	f.refuseWithheld(form, d, d.secret, what)
	f.unfetchable(d, form, shown, before)

	return true
}

func (f *fetcher) refuseWithheld(form Form, d Directive, secret, what string) {
	hint := "pass --var " + secret + "=VALUE"
	if form != FormLocal {
		hint = "send it with an include strategy and token_secret, or " + hint
	}
	f.diags.Add(errs.New(formCode(form), d.Pos,
		what+" names secret "+strconv.Quote(secret)+": its value is not sent in an include address").WithHint(hint))
}

func ruleComparisons(raw vars.Collection, d model.RuleDecision, at func(rule int) errs.Position, target gitlabver.Target, noted map[string]bool) errs.List {
	var out errs.List
	for _, ev := range d.Evaluations {
		if slices.ContainsFunc(ev.Clauses, func(c model.ClauseVerdict) bool { return c.Kind == model.ClauseIf }) {
			out.Append(secretComparisons(raw, ev.Variables, []string{ev.Condition}, at(ev.Index), target, noted))
		}
	}

	return out
}

func policyComparisons(raw vars.Collection, filter *model.Filter, verdicts []model.PolicyVerdict, err error, at errs.Position, target gitlabver.Target, noted map[string]bool) errs.List {
	var out errs.List
	for _, v := range verdicts {
		if v.Kind != model.PolicyVariables {
			continue
		}
		read := filter.Variables
		if v.Satisfied {
			read = read[:slices.Index(read, v.Match)+1]
		} else if pe, ok := errors.AsType[*rules.PolicyError](err); ok {
			read = read[:pe.Index+1]
		}
		out.Append(secretComparisons(raw, v.Variables, read, at, target, noted))
	}

	return out
}

func secretComparisons(raw vars.Collection, read []model.ConditionVariable, exprs []string, at errs.Position, target gitlabver.Target, noted map[string]bool) errs.List {
	var out errs.List
	if !slices.ContainsFunc(read, func(v model.ConditionVariable) bool { return !v.Input && isWithheld(raw, v.Name) }) {
		return out
	}
	for _, expr := range exprs {
		tree, err := rules.ParseExpr(expr, ruleTarget(target))
		if err != nil {
			continue
		}
		for _, name := range rules.ComparedVariables(tree) {
			msg := "secret " + strconv.Quote(name) + " is compared in a rule, but its value takes no part: the comparison sees " + vars.MaskText
			if !isWithheld(raw, name) || noted[msg] {
				continue
			}
			noted[msg] = true
			out.Add(errs.New("", at, msg).WithHint("pass --var " + name + "=VALUE to compare the value"))
		}
	}

	return out
}
