package resolve

import (
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	onlyKey    = "only"
	exceptKey  = "except"
	rulesKey   = "rules"
	startInKey = "start_in"
	refsKey    = "refs"
	changesKey = "changes"
	kubeKey    = "kubernetes"
)

const (
	// Not passed through Validator#messages: not lowercased, the job keeps its case
	textPolicyForm     = "has to be either an array of conditions or a hash"
	textRefs           = "should be an array of strings or regular expressions using re2 syntax"
	textArrayOfStrings = "should be an array of strings"
	textExpression     = "Invalid expression syntax"
	textRulesMixed     = "config key may not be used with `rules`: "
)

func rulesExclusive() []string {
	return []string{onlyKey, exceptKey, startInKey}
}

func policyKey(k *schema.Key) bool {
	for _, top := range []string{onlyKey, exceptKey} {
		base := schema.SectionJob + "." + top
		switch k.Path {
		case base, base + "." + refsKey, base + "." + variablesKey, base + "." + changesKey:
			return true
		}
	}
	return false
}

func (t *typer) policy(entry yamlutil.Entry, k *schema.Key, loc, here string, accepted bool) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}

	switch leaf(k) {
	case refsKey:
		return t.policyStrings(entry, entryText(loc, refsKey, textRefs), rules.ValidRefPattern)
	case changesKey:
		return t.policyStrings(entry, entryText(loc, changesKey, textArrayOfStrings), nil)
	case variablesKey:
		return t.policyVariables(entry, loc)
	}

	if _, isSeq := yamlutil.Sequence(entry.Value); isSeq {
		return t.policyStrings(entry, serverText(here, "config "+textRefs), rules.ValidRefPattern)
	}
	fields, isMap := t.files.Mapping(t.file, entry.Value)
	if !isMap {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), here+" "+textPolicyForm))
		return false
	}
	if len(fields) == 0 {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(here, textBlank)))
		return false
	}
	t.below(entry.Value, k, here, accepted)

	return true
}

func (t *typer) policyStrings(entry yamlutil.Entry, text string, valid func(string) bool) bool {
	v, _ := yamlutil.Value(entry.Value)
	items, isArray := v.([]any)
	sound := isArray
	for _, item := range items {
		s, isString := item.(string)
		if !isString || (valid != nil && !valid(s)) {
			sound = false
		}
	}
	if !sound {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), text))
	}

	return sound
}

func (t *typer) policyVariables(entry yamlutil.Entry, loc string) bool {
	sound := t.policyStrings(entry, entryText(loc, variablesKey, textArrayOfStrings), nil)

	v, _ := yamlutil.Value(entry.Value)
	items, _ := v.([]any)
	for _, item := range items {
		expr, isString := item.(string)
		if !isString {
			continue
		}
		switch hint, verdict := statementDefect(expr, t.target); verdict {
		case exprValid:
			continue
		case exprEvalFails:
			t.diags.Add(errs.New(checkSchema, position(entry.Pos), entryText(loc, variablesKey, textCannotEvaluate)).WithHint(hint))
		case exprInvalid, exprTooManyTokens:
			t.diags.Add(errs.New(checkSchema, position(entry.Pos), entryText(loc, variablesKey, textExpression)))
		}
		sound = false
	}

	return sound
}

func (t *typer) legacyPolicy(fields []yamlutil.Entry, loc string) {
	written := func(key string) (yamlutil.Entry, bool) {
		for _, f := range fields {
			if f.Key == key {
				_, shaped := formOf(t.file, f.Value)
				return f, shaped
			}
		}
		return yamlutil.Entry{}, false
	}

	if _, hasRules := written(rulesKey); hasRules {
		var names []string
		var first yamlutil.Entry
		for _, f := range fields {
			if !slices.Contains(rulesExclusive(), f.Key) || slices.Contains(names, f.Key) {
				continue
			}
			if _, ok := written(f.Key); !ok {
				continue
			}
			if names == nil {
				first = f
			}
			names = append(names, f.Key)
		}
		if names != nil {
			defer t.labelled(ownRulesMixed)()
			t.diags.Add(errs.New(checkSchema, position(first.Pos),
				serverText(loc, textRulesMixed+strings.Join(names, ", "))))
		}

		return
	}

	for _, key := range []string{onlyKey, exceptKey} {
		if f, ok := written(key); ok {
			t.warns.Add(errs.Newf(checkDeprecated, position(f.Pos),
				"%s is legacy syntax, superseded by rules:", locate(loc, key)))
		}
	}
}

func filterOf(file string, n yamlutil.Node) *model.Filter {
	if _, isSeq := yamlutil.Sequence(n); isSeq {
		return &model.Filter{Refs: policyList(n)}
	}
	fields, isMap := yamlutil.Mapping(file, n)
	if !isMap {
		return nil
	}

	f := &model.Filter{}
	for _, field := range fields {
		switch field.Key {
		case refsKey:
			f.Refs = policyList(field.Value)
		case variablesKey:
			f.Variables = policyList(field.Value)
		case changesKey:
			f.Changes = policyList(field.Value)
		case kubeKey:
			f.Kubernetes, _ = scalarText(field.Value)
		}
	}

	return f
}

func policyList(n yamlutil.Node) []string {
	items, _ := yamlutil.Sequence(n)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := scalarText(item); ok {
			out = append(out, s)
		}
	}

	return out
}
