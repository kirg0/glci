package resolve

import (
	"errors"
	"maps"
	"slices"
	"strconv"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
)

func inputContext(spec *model.Spec, sources []ValueSource, settled map[string]any, done []string) map[string]any {
	ctx := make(map[string]any)
	for _, src := range slices.Backward(sources) {
		for _, name := range slices.Sorted(maps.Keys(src.Values)) {
			ctx[name] = src.Values[name]
		}
	}
	for _, name := range done {
		value, has := settled[name]
		if !has {
			delete(ctx, name)

			continue
		}
		if in := spec.Inputs[name]; in != nil {
			value = coerceForType(in.Type, value)
		}
		ctx[name] = value
	}

	return ctx
}

type inputEnv map[string]any

func (e inputEnv) Variable(name string) any {
	if name == "inputs" {
		return map[string]any(e)
	}

	return nil
}

func (e inputEnv) Input(name string) any {
	return e[name]
}

func (v *values) matchedRule(name string, in *model.Input, env rules.Env) (*model.InputRule, int) {
	for i := range in.Rules {
		rule := &in.Rules[i]
		if rule.If == "" {
			return rule, i + 1
		}
		if _, verdict := statementDefect(rule.If, v.target); verdict != exprValid {
			continue
		}
		node, err := rules.ParseExpr(rule.If, v.target)
		if err != nil {
			continue
		}
		holds, err := rules.Truthful(node, env)
		var evalErr *rules.EvalError
		if errors.As(err, &evalErr) {
			v.diags.Add(errs.Newf("inc.inputs", rulePos(rule), "rule %d of input %s cannot be evaluated: %s",
				i+1, strconv.Quote(name), evalErr.Error()).WithHint(evalFailureHint(evalErr)))

			return nil, 0
		}
		if holds {
			return rule, i + 1
		}
	}

	return nil, 0
}

func (v *values) ruleDefault(name string, in *model.Input, rule *model.InputRule, n int) {
	if rule == nil || !rule.HasDefault || rule.Default == nil {
		return
	}
	at := defaultPos(rule)
	if !isType(v.target, in.Type, rule.Default) {
		v.report(at, "the default of rule %d of input %s is not %s",
			n, strconv.Quote(name), article(in.Type))
		v.server(rankDefaultType, "`"+name+"` input: default value is not "+article(in.Type))
	}
	if rule.Options != nil && !slices.Contains(optionTypes(v.target), in.Type) {
		v.report(at, "%s", typeTakesNoOptions(name, v.target))
		v.server(rankDefaultOptions, typeTakesNoOptions(name, v.target))
	}
	if !matchesRegex(v.target, in, rule.Default) {
		v.report(at, "the default of rule %d of input %s does not match its regex %s",
			n, strconv.Quote(name), strconv.Quote(in.Regex))
		v.server(rankDefaultRegex, "`"+name+"` input: default value does not match required RegEx pattern")
	}
}

func rulePos(rule *model.InputRule) errs.Position {
	return errs.At(rule.Pos.File, rule.Pos.Line, rule.Pos.Col)
}

func defaultPos(rule *model.InputRule) errs.Position {
	if rule.DefaultPos.IsZero() {
		return rulePos(rule)
	}

	return errs.At(rule.DefaultPos.File, rule.DefaultPos.Line, rule.DefaultPos.Col)
}
