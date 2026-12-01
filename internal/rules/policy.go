package rules

import (
	"errors"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
)

const (
	refTags            = "tags"
	refBranches        = "branches"
	sourcePush         = "push"
	sourceMergeRequest = "merge_request_event"
)

func defaultOnlyRefs() []string {
	return []string{refBranches, refTags}
}

type PolicyContext struct {
	Ref              string
	Tag              bool
	Source           string
	ProjectPath      string
	Env              Env
	Target           gitlabver.Target
	Changes          *Changes
	KubernetesActive bool
	DefaultOnly      bool
	Masked           func(name string) bool
	MaskText         func(string) string
}

func (c PolicyContext) mask(s string) string {
	if c.MaskText == nil || s == "" {
		return s
	}
	return c.MaskText(s)
}

type PolicyError struct {
	Except bool
	Index  int
	Err    error
}

func (e *PolicyError) Error() string { return e.Err.Error() }

func (e *PolicyError) Unwrap() error { return e.Err }

func DecidePolicy(only, except *model.Filter, ctx PolicyContext) (model.PolicyDecision, error) {
	var d model.PolicyDecision
	if ctx.Env == nil {
		ctx.Env = MapEnv{}
	}
	if only == nil && ctx.DefaultOnly {
		only = &model.Filter{Refs: defaultOnlyRefs()}
		d.DefaultOnly = true
	}

	if only != nil {
		verdicts, held, err := policy(only, false, ctx)
		d.Only = verdicts
		if err != nil || !held {
			return d, err
		}
	}
	if except != nil {
		verdicts, held, err := policy(except, true, ctx)
		d.Except = verdicts
		if err != nil || held {
			return d, err
		}
	}
	d.Included = true
	return d, nil
}

func policy(f *model.Filter, except bool, ctx PolicyContext) ([]model.PolicyVerdict, bool, error) {
	var out []model.PolicyVerdict
	decides := func(v model.PolicyVerdict) bool {
		out = append(out, v)
		return v.Satisfied == except
	}

	if f.Refs != nil && decides(refsVerdict(f.Refs, ctx)) {
		return out, except, nil
	}
	if f.Variables != nil {
		v, err := variablesVerdict(f.Variables, except, ctx)
		if err != nil {
			out = append(out, v)
			return out, false, err
		}
		if decides(v) {
			return out, except, nil
		}
	}
	if f.Changes != nil {
		v, err := changesVerdict(f.Changes, ctx)
		if err != nil {
			return out, false, err
		}
		if decides(v) {
			return out, except, nil
		}
	}
	if f.Kubernetes != "" && decides(model.PolicyVerdict{Kind: model.PolicyKubernetes, Satisfied: ctx.KubernetesActive}) {
		return out, except, nil
	}
	return out, !except, nil
}

func refsVerdict(patterns []string, ctx PolicyContext) model.PolicyVerdict {
	v := model.PolicyVerdict{Kind: model.PolicyRefs}
	var passed []string
	for _, written := range patterns {
		pattern, path, scoped := strings.Cut(written, "@")
		if scoped && path != ctx.ProjectPath {
			passed = append(passed, strconv.Quote(written)+" names project "+strconv.Quote(path))
			continue
		}
		if matchesRef(pattern, ctx) {
			v.Satisfied, v.Match = true, written
			return v
		}
	}
	if len(passed) > 0 {
		v.Reason = "passed over: " + strings.Join(passed, "; ")
		if ctx.ProjectPath == "" {
			v.Reason += " (the project path is not known)"
		}
	}
	return v
}

func matchesRef(pattern string, ctx PolicyContext) bool {
	source := ctx.Source
	if source == "" {
		source = sourcePush
	}
	branch := !ctx.Tag && source != sourceMergeRequest

	switch {
	case ctx.Tag && pattern == refTags:
		return true
	case branch && pattern == refBranches:
		return true
	}
	name := strings.TrimSuffix(source, "_event")
	if name == pattern || pluralize(name) == pattern {
		return true
	}
	if !branch && !ctx.Tag {
		return false
	}
	if re, ok := fabricate(pattern); ok {
		return re.re.MatchString(ctx.Ref)
	}
	return pattern == ctx.Ref
}

func pluralize(s string) string {
	switch {
	case s == "":
		return s
	case strings.HasSuffix(s, "x"), strings.HasSuffix(s, "ch"),
		strings.HasSuffix(s, "ss"), strings.HasSuffix(s, "sh"):
		return s + "es"
	case strings.HasSuffix(s, "s"):
		return s
	case len(s) >= 2 && s[len(s)-1] == 'y' && !strings.ContainsRune("aeiouy", rune(s[len(s)-2])):
		return s[:len(s)-1] + "ies"
	default:
		return s + "s"
	}
}

func variablesVerdict(exprs []string, except bool, ctx PolicyContext) (model.PolicyVerdict, error) {
	v := model.PolicyVerdict{Kind: model.PolicyVariables}
	rc := Context{Env: variablesOnly{ctx.Env}, Target: ctx.Target, Masked: ctx.Masked}
	var reasons []string
	conds := NewConditions(ctx.Target)
	for i, expr := range exprs {
		cond := conds.of(expr)
		v.Variables = appendVariables(v.Variables, conditionVariables(cond, rc))
		cv, err := ifClause(i, cond, rc)
		if cv.Reason != "" {
			reasons = append(reasons, strconv.Quote(expr)+": "+cv.Reason)
		}
		if err != nil {
			v.Reason = strings.Join(reasons, "; ")
			return v, &PolicyError{Except: except, Index: i, Err: unwrapCondition(err)}
		}
		if cv.Satisfied {
			v.Satisfied, v.Match = true, expr
			v.Reason = strings.Join(reasons, "; ")
			return v, nil
		}
	}
	v.Reason = strings.Join(reasons, "; ")
	return v, nil
}

type variablesOnly struct{ Env }

func (variablesOnly) Input(string) any { return nil }

func unwrapCondition(err error) error {
	var ce *ConditionError
	if errors.As(err, &ce) {
		return ce.Err
	}
	return err
}

func appendVariables(seen, more []model.ConditionVariable) []model.ConditionVariable {
	for _, cv := range more {
		dup := false
		for _, s := range seen {
			if s.Name == cv.Name && s.Input == cv.Input {
				dup = true
				break
			}
		}
		if !dup {
			seen = append(seen, cv)
		}
	}
	return seen
}

func changesVerdict(globs []string, ctx PolicyContext) (model.PolicyVerdict, error) {
	if ctx.Changes == nil {
		return model.PolicyVerdict{}, errNoChanges
	}
	cd := ctx.Changes.EvalPolicy(globs)
	return model.PolicyVerdict{
		Kind:      model.PolicyChanges,
		Satisfied: cd.Satisfied,
		Match:     ctx.mask(cd.Pattern),
		Path:      ctx.mask(cd.Path),
		Reason:    ctx.mask(cd.Reason),
	}, nil
}

type policyError string

func (e policyError) Error() string { return string(e) }

const errNoChanges = policyError("rules: a policy has changes but the context has no Changes")

func ValidRefPattern(s string) bool {
	if !rubySyntaxPattern.MatchString(s) {
		return true
	}
	_, ok := fabricate(s)
	return ok
}

func ValidExpression(expr string, t gitlabver.Target) bool {
	_, err := ParseExpr(expr, t)
	return err == nil
}
