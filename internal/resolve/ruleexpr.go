package resolve

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const checkRules = "cfg.rules"

const textInvalidExpression = "invalid expression syntax"

func ruleParents() []string {
	return []string{
		schema.SectionJob + "." + rulesKey,
		schema.SectionTop + "." + workflowKey + "." + rulesKey,
		schema.SectionTop + ".include." + rulesKey,
		schema.SectionJob + ".trigger.include." + rulesKey,
	}
}

func ruleClause(k *schema.Key) bool {
	i := strings.LastIndexByte(k.Path, '.')
	if i < 0 {
		return false
	}

	return slices.Contains(ruleParents(), k.Path[:i])
}

func valuesCheck(k *schema.Key) string {
	if ruleClause(k) {
		return checkRules
	}

	return checkSchema
}

const textCannotEvaluate = "cannot be evaluated"

func expressionDefect(n yamlutil.Node, target gitlabver.Target) (string, exprVerdict) {
	v, ok := yamlutil.Value(n)
	if !ok || v == nil {
		return "", exprValid
	}

	expr, isString := v.(string)
	if !isString {
		return "rules:if takes a string and this value is " + kindOfValue(v) + "; quote it", exprInvalid
	}

	return statementDefect(expr, target)
}

func statementDefect(expr string, target gitlabver.Target) (string, exprVerdict) {
	if target.Version.IsZero() {
		target, _ = gitlabver.Resolve(gitlabver.Sources{})
	}
	tree, err := rules.ParseExpr(expr, target)
	if err == nil {
		_, err = rules.Eval(tree, rules.MapEnv{})
	}
	if err == nil {
		return "", exprValid
	}

	if rules.IsTooManyTokens(err) {
		return err.Error(), exprTooManyTokens
	}
	if evalErr, isEval := errors.AsType[*rules.EvalError](err); isEval {
		return evalFailureHint(evalErr), exprEvalFails
	}

	return err.Error(), exprInvalid
}

func evalFailureHint(err *rules.EvalError) string {
	return err.Error() + "; GitLab evaluates the expression with no variables set when it loads the configuration, " +
		`fails with an internal error ("Undefined error") and creates no pipeline`
}

type exprVerdict int

const (
	exprValid exprVerdict = iota
	exprInvalid
	exprTooManyTokens
	exprEvalFails
)

const textTooManyEntries = "has too many entries (maximum %d)"

func rulePaths(file string, value yamlutil.Node, limit int, simple bool) (string, yamlutil.Node, bool) {
	if items, isSequence := yamlutil.Sequence(value); isSequence {
		return "config", value, simple && len(items) > limit
	}

	fields, isMapping := yamlutil.Mapping(file, value)
	if !isMapping {
		return "", nil, false
	}
	for _, field := range fields {
		if field.Key != pathsKey {
			continue
		}
		items, isSequence := yamlutil.Sequence(field.Value)

		return pathsKey, field.Value, isSequence && len(items) > limit
	}

	return "", nil, false
}

func pathsDiag(loc, clause, attr string, at errs.Position, limit int) errs.Error {
	return errs.New(checkRules, at, entryText(locate(loc, clause), attr, fmt.Sprintf(textTooManyEntries, limit)))
}

func pathsClause(k *schema.Key) bool {
	if !ruleClause(k) {
		return false
	}
	name := leaf(k)

	return name == existsKey || name == changesKey
}

func includeRuleKind(k *schema.Key) bool {
	parent := k.Path[:strings.LastIndexByte(k.Path, '.')]

	return strings.HasSuffix(parent, ".include."+rulesKey)
}

func kindOfValue(v any) string {
	switch v.(type) {
	case bool:
		return "a boolean"
	case []any:
		return "a sequence"
	case map[string]any:
		return "a mapping"
	case int, int64, uint64, *big.Int, float64:
		return "a number"
	default:
		return "not a string"
	}
}

func expressionDiag(addr string, at errs.Position, verdict exprVerdict, hint string) errs.Error {
	text := textInvalidExpression
	if verdict == exprEvalFails {
		text = textCannotEvaluate
	}
	d := errs.New(checkRules, at, addr+" "+ifKey+" "+text)
	if hint != "" {
		d = d.WithHint(hint)
	}

	return d
}

const (
	includeRuleLoc  = "include:rule"
	includeRulesLoc = "include:rules"
)

const textArray = "config should be an array"

type includeRule struct {
	model.Rule
	fields []yamlutil.Entry
}

// Phase 3a, not 8: phase 3d merges every document without its include:
func (f *fetcher) includeRules(file string, entries []yamlutil.Entry) ([]includeRule, bool, *errs.Error) {
	e, written := writes(entries, rulesKey)
	if !written || isNull(e.Value) {
		return nil, false, nil
	}
	if f.dict == nil {
		f.dict = schema.New()
	}
	seqKey, known := f.dict.Lookup(schema.SectionTop + ".include." + rulesKey)
	if !known {
		return nil, false, nil
	}
	items, isSequence := yamlutil.Sequence(e.Value)
	switch {
	case !isSequence:
		return nil, true, ruleDefect(errs.New(checkRules, position(e.Pos), serverText(includeRulesLoc, textArray)))
	case len(items) == 0:
		return nil, true, ruleDefect(errs.New(checkRules, position(e.Pos), serverText(includeRulesLoc, textBlank)))
	}

	list := make([]includeRule, 0, len(items))
	fileOf := func(yamlutil.Node) string { return file }
	for _, item := range items {
		at := yamlutil.NodePos(file, item)
		fields, isMapping := yamlutil.Mapping(file, item)
		switch {
		case !isMapping:
			return nil, true, ruleDefect(errs.New(checkRules, position(at), serverText(includeRuleLoc, textHash)))
		case len(fields) == 0:
			return nil, true, ruleDefect(errs.New(checkRules, position(at), serverText(includeRuleLoc, textBlank)))
		}
		if d := f.includeRule(file, fields, seqKey); d != nil {
			return nil, true, d
		}
		list = append(list, includeRule{Rule: ruleOf(fields, at, fileOf), fields: fields})
	}

	return list, true, nil
}

func ruleDefect(d errs.Error) *errs.Error {
	return &d
}

// Rule#validations, v18.11.9-ee: unknown keys, if, when; the errors of exists: and changes: follow the rule's own
func (f *fetcher) includeRule(file string, fields []yamlutil.Entry, seqKey *schema.Key) *errs.Error {
	var unknown []string
	var unknownAt yamlutil.Pos
	for _, field := range fields {
		switch field.Key {
		case ifKey, existsKey, changesKey, whenKey:
			continue
		}
		if _, known := f.dict.Lookup(seqKey.Path + "." + field.Key); known && !strings.Contains(field.Key, ".") {
			continue
		}
		if unknown == nil {
			unknownAt = field.Pos
		}
		unknown = append(unknown, field.Key)
	}
	if unknown != nil {
		return ruleDefect(errs.New(checkRules, position(unknownAt), serverText(includeRuleLoc, textUnknownKeys+strings.Join(unknown, ", "))))
	}

	if field, written := writes(fields, ifKey); written {
		at := position(yamlutil.NodePos(file, field.Value))
		switch hint, verdict := expressionDefect(field.Value, f.target); verdict {
		case exprInvalid, exprEvalFails:
			return ruleDefect(expressionDiag(includeRuleLoc, at, verdict, hint))
		case exprTooManyTokens:
			return ruleDefect(expressionDiag(includeRuleLoc, at, exprInvalid, hint))
		case exprValid:
		}
	}
	if field, written := writes(fields, whenKey); written {
		when, _ := f.dict.Lookup(seqKey.Path + "." + whenKey)
		if d := includeWhen(field, when); d != nil {
			return d
		}
	}

	for _, key := range []string{changesKey, existsKey} {
		field, written := writes(fields, key)
		if !written {
			continue
		}
		check := f.includeChanges
		if key == existsKey {
			check = f.includeExists
		}
		if d := check(file, field, seqKey); d != nil {
			return d
		}
		// disable_simple_exists_paths_limit: an include: rule's exists: array has no limit
		simple := field.Key == changesKey
		limit := f.target.RulePathsLimit()
		if attr, list, over := rulePaths(file, field.Value, limit, simple); over {
			return ruleDefect(pathsDiag(includeRuleLoc, field.Key, attr, position(yamlutil.NodePos(file, list)), limit))
		}
	}

	return nil
}

func (f *fetcher) includeExists(file string, field yamlutil.Entry, seqKey *schema.Key) *errs.Error {
	loc := locate(includeRuleLoc, existsKey)
	v, _ := yamlutil.Value(field.Value)
	if defects := existsDefects(v); len(defects) > 0 {
		return ruleDefect(errs.New(checkRules, position(field.Pos), serverText(loc, defects[0])))
	}

	return f.includeClauseKeys(file, field, seqKey)
}

func (f *fetcher) includeChanges(file string, field yamlutil.Entry, seqKey *schema.Key) *errs.Error {
	loc := locate(includeRuleLoc, changesKey)
	v, _ := yamlutil.Value(field.Value)
	if d := f.includeClauseKeys(file, field, seqKey); d != nil {
		return d
	}
	if defects := changesDefects(v, f.target.RulePathsLimit()); len(defects) > 0 {
		return ruleDefect(errs.New(checkRules, position(field.Pos), serverText(loc, defects[0].text)))
	}
	children, _ := yamlutil.Mapping(file, field.Value)
	compareTo, written := writes(children, compareToKey)
	if !written || isNull(compareTo.Value) {
		return nil
	}
	if ref, _ := yamlutil.Value(compareTo.Value); !isText(ref) {
		return ruleDefect(errs.New(checkRules, position(compareTo.Pos), entryText(loc, "compare to", textString)))
	}

	return nil
}

func isText(v any) bool {
	_, isString := v.(string)

	return isString
}

func (f *fetcher) includeClauseKeys(file string, field yamlutil.Entry, seqKey *schema.Key) *errs.Error {
	loc := locate(includeRuleLoc, field.Key)
	children, isMapping := yamlutil.Mapping(file, field.Value)
	if !isMapping {
		return nil
	}
	var unknown []string
	var unknownAt yamlutil.Pos
	for _, child := range children {
		if _, known := f.dict.Lookup(seqKey.Path + "." + field.Key + "." + child.Key); known && !strings.Contains(child.Key, ".") {
			continue
		}
		if unknown == nil {
			unknownAt = child.Pos
		}
		unknown = append(unknown, child.Key)
	}
	if unknown != nil {
		return ruleDefect(errs.New(checkRules, position(unknownAt), serverText(loc, textUnknownKeys+strings.Join(unknown, ", "))))
	}

	return nil
}

func includeWhen(field yamlutil.Entry, when *schema.Key) *errs.Error {
	if when == nil || len(when.Values) == 0 {
		return nil
	}
	v, ok := yamlutil.Value(field.Value)
	if !ok || v == nil {
		return nil
	}
	text, isScalar := scalarText(field.Value)
	if !isScalar || when.AllowsValue(text) {
		return nil
	}

	return ruleDefect(errs.New(checkRules, position(field.Pos), entryText(includeRuleLoc, whenKey, textUnknownValue+text)))
}

func (f *fetcher) admitted(file string, entries []yamlutil.Entry, env ConfigVariables) bool {
	list, written, defect := f.includeRules(file, entries)
	if defect != nil && (!f.trigger || f.parent >= 0) {
		f.diags.Add(*defect)
	}
	if defect != nil {
		f.halted, f.refused = true, true

		return false
	}
	if !written {
		return true
	}

	decisive := make([]model.Rule, len(list))
	var exists *rules.Exists
	var changes *rules.Changes
	for i := range list {
		decisive[i] = list[i].Rule
		if decisive[i].Exists != nil && f.within == nil && exists == nil {
			exists = f.ruleExists()
		}
		if decisive[i].Changes != nil && changes == nil {
			changes = f.ruleChanges()
		}
	}
	c := env.get()
	expanded := ConfigVariables(func() vars.Collection {
		out, _ := c.ExpandAll(vars.Options{})

		return out
	}).once()

	d, err := rules.Decide(decisive, ruleContext(c, expanded, f.target, changes, func() *rules.Exists { return exists }))
	f.noteDecision(file, list, d, env)
	f.warns.Append(ruleComparisons(c, d, func(rule int) errs.Position {
		field, _ := writes(list[rule].fields, ifKey)

		return position(yamlutil.NodePos(file, field.Value))
	}, f.target, f.noted))
	if err != nil {
		at := list[d.Evaluations[len(d.Evaluations)-1].Index].fields[0].Pos
		f.diags.Add(errs.New(checkRules, position(at), c.Mask(includeRuleError(err))))

		return false
	}
	if !d.Matched {
		return false
	}

	return d.Rule.When == nil || *d.Rule.When != model.WhenNever
}

func includeRuleError(err error) string {
	if _, isCompareTo := errors.AsType[*rules.CompareToError](err); isCompareTo {
		return "include:" + err.Error()
	}

	return includeRuleLoc + " " + err.Error()
}

func (f *fetcher) noteDecision(file string, list []includeRule, d model.RuleDecision, env ConfigVariables) {
	for _, ev := range d.Evaluations {
		r := list[ev.Index]
		for _, c := range ev.Clauses {
			switch c.Kind {
			case model.ClauseIf:
				if env == nil {
					continue
				}
				for _, v := range ev.Variables {
					if !v.Input {
						f.note(v.Name)
					}
				}
			case model.ClauseChanges, model.ClauseExists:
				f.commit = true
				key := changesKey
				if c.Kind == model.ClauseExists {
					key = existsKey
				}
				clause, _ := writes(r.fields, key)
				if env != nil {
					f.noteRefs(file, clause.Value, vars.SidePattern)
				}
			}
		}
	}
}

func (t *typer) expression(entry yamlutil.Entry, loc string) {
	at := position(t.files.NodePos(t.file, entry.Value))
	addr := strings.ToLower(loc)
	switch hint, verdict := expressionDefect(entry.Value, t.target); verdict {
	case exprInvalid, exprEvalFails:
		t.diags.Add(expressionDiag(addr, at, verdict, hint))
	case exprTooManyTokens:
		t.diags.Add(expressionDiag(addr, at, exprInvalid, hint))
	case exprValid:
	}
}

func (t *typer) paths(entry yamlutil.Entry, k *schema.Key, loc string) {
	simple := leaf(k) == changesKey || !includeRuleKind(k)
	limit := t.target.RulePathsLimit()
	attr, list, over := rulePaths(t.fileOf(entry.Value), entry.Value, limit, simple)
	if !over {
		return
	}
	t.diags.Add(pathsDiag(loc, entry.Key, attr, position(t.files.NodePos(t.file, list)), limit))
}
