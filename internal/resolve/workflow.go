package resolve

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	originGlobalVariables   = "variables"
	originWorkflowVariables = "workflow:rules:variables"
)

const rubyWhitespace = "\x00\t\n\v\f\r "

type WorkflowOptions struct {
	Variables ConfigVariables
	Strict    bool
	// Nil fails the evaluation of a rule with changes:
	Changes *rules.Changes
	// Nil, or nil returned: every exists: clause is true, with the reason
	Exists func() *rules.Exists
}

type workflowPhase struct {
	opts WorkflowOptions
}

func NewWorkflowPhase(opts WorkflowOptions) Phase {
	return workflowPhase{opts: opts}
}

func (workflowPhase) ID() PhaseID { return PhaseWorkflow }

// Mutates State.Typed and is not idempotent: a per-profile run starts from a copy of phase 8's Typed
func (p workflowPhase) Run(_ context.Context, st *State) errs.List {
	st.Workflow = nil
	pipe := st.Typed
	if pipe == nil {
		return errs.List{}
	}

	res := &model.WorkflowResult{Created: true}
	st.Workflow = res
	wf := pipe.Workflow
	if wf == nil {
		return errs.List{}
	}

	env := &workflowEnv{collection: p.opts.Variables.once(), globals: pipe.Variables}
	var diags errs.List
	if wf.Rules != nil {
		res.Evaluated = true
		diags.Append(p.decide(res, wf.Rules, env, st))
	}
	if !res.Created {
		return diags
	}

	if res.Decision.Matched {
		res.Variables = wf.Rules[res.Decision.Index].Variables
		res.JobVariables = applyWorkflowVariables(pipe, st.Prov, res.Variables)
	}

	return p.name(res, wf, env)
}

func noCompareTo(d *model.RuleDecision, rule int, reason string) {
	for i := range d.Evaluations {
		ev := &d.Evaluations[i]
		if ev.Index != rule {
			continue
		}
		for j := range ev.Clauses {
			if ev.Clauses[j].Kind == model.ClauseChanges {
				ev.Clauses[j].Reason = reason
			}
		}
	}
}

func (p workflowPhase) decide(res *model.WorkflowResult, wfRules []model.WorkflowRule, env *workflowEnv, st *State) errs.List {
	raw, expanded := env.ifCollections()
	ctx := ruleContext(raw, func() vars.Collection { return expanded }, st.Target, p.opts.Changes, p.opts.Exists)

	list := decisionRules(wfRules)
	d, err := rules.Decide(list, ctx)
	st.Warnings.Append(ruleComparisons(raw, d, func(rule int) errs.Position { return writtenAt(list[rule].Pos) }, st.Target, st.noted()))
	re, isRule := errors.AsType[*rules.RuleError](err)
	if cte, ok := errors.AsType[*rules.CompareToError](err); ok && isRule && !cte.Null {
		err = nil
		noCompareTo(&d, re.Index, compareToNoCommit(raw.Mask(cte.Ref)))
	}
	res.Decision = d
	var diags errs.List
	switch {
	case err != nil:
		res.Err = err
		res.Created = false
		if diag, failed := pipeRulesError("", list, errs.Position{}, err, raw.Mask); failed {
			diags.Add(diag)
		}
	case !d.Matched:
		res.Created = false
	default:
		when := wfRules[d.Index].When
		if when == "" {
			when = model.WhenAlways
		}
		res.When = when
		res.Created = when != model.WhenNever
	}

	return diags
}

func writtenAt(p model.Position) errs.Position {
	return errs.At(p.File, p.Line, p.Col)
}

func ruleTarget(target gitlabver.Target) gitlabver.Target {
	if target.Version.IsZero() {
		target, _ = gitlabver.Resolve(gitlabver.Sources{})
	}

	return target
}

func ruleContext(raw vars.Collection, expanded func() vars.Collection, target gitlabver.Target, changes *rules.Changes, existsFn func() *rules.Exists) rules.Context {
	var exists *rules.Exists
	if existsFn != nil {
		exists = existsFn()
	}
	if exists == nil {
		exists = rules.NewExists(nil, "")
	}

	return rules.Context{
		Env:     collectionEnv{c: raw},
		Target:  ruleTarget(target),
		Changes: changes,
		Exists:  exists,
		Expand: func(s string) string {
			out, _, _ := expanded().Expand(s, vars.SidePattern, vars.Options{})

			return out
		},
		Masked:   maskedIn(raw),
		MaskText: raw.Mask,
	}
}

func maskedIn(raw vars.Collection) func(string) bool {
	return func(name string) bool {
		v, ok := raw.Lookup(name)

		return ok && v.Masked
	}
}

// Unmasked: it is CI_PIPELINE_NAME's value; masking is the display's job
func (p workflowPhase) name(res *model.WorkflowResult, wf *model.Workflow, env *workflowEnv) errs.List {
	raw := strings.Trim(wf.Name, rubyWhitespace)
	if raw == "" {
		return errs.List{}
	}

	expanded := raw
	var diags errs.List
	if len(vars.Refs(raw, vars.SideInclude)) > 0 {
		coll := env.nameCollection(res.Variables)
		at := errs.At(wf.NamePos.File, wf.NamePos.Line, wf.NamePos.Col)
		expanded, _, diags = coll.Expand(raw, vars.SideInclude, vars.Options{Strict: p.opts.Strict, Pos: at})
	}

	name := strings.Trim(expanded, rubyWhitespace)
	res.Name, res.HasName = name, name != ""

	return diags
}

type workflowEnv struct {
	collection ConfigVariables
	globals    model.Variables
}

func (e *workflowEnv) store() *vars.Store {
	s := vars.NewStore()
	s.SetCollection(e.collection.get())
	s.SetDeclared(vars.LevelGlobal, e.globals, originGlobalVariables)

	return s
}

func (e *workflowEnv) ifCollections() (raw, expanded vars.Collection) {
	return ifCollectionsOf(e.store())
}

func ifCollectionsOf(s *vars.Store) (raw, expanded vars.Collection) {
	expanded, _ = s.Expanded(vars.Options{})

	return s.Raw(), expanded
}

func (e *workflowEnv) nameCollection(ruleVariables model.Variables) vars.Collection {
	s := e.store()
	s.SetDeclared(vars.LevelGlobal, ruleVariables, originWorkflowVariables)
	expanded, _ := s.Expanded(vars.Options{})

	return expanded
}

type collectionEnv struct {
	c vars.Collection
}

func (e collectionEnv) Variable(name string) any {
	if v, ok := e.c.Value(name); ok {
		return v
	}

	return nil
}

func (collectionEnv) Input(string) any { return nil }

func decisionRules(wfRules []model.WorkflowRule) []model.Rule {
	out := make([]model.Rule, len(wfRules))
	for i, wr := range wfRules {
		out[i] = model.Rule{
			If:        wr.If,
			Changes:   wr.Changes,
			Exists:    wr.Exists,
			Clauses:   wr.Clauses,
			Variables: wr.Variables,
			IfPos:     wr.IfPos,
			Pos:       wr.Pos,
		}
		if wr.When != "" {
			when := wr.When
			out[i].When = &when
		}
	}

	return out
}

func applyWorkflowVariables(pipe *model.Pipeline, prov *provenance.Builder, wv model.Variables) map[string][]string {
	if len(wv.Order) == 0 {
		return nil
	}
	putVariables(&pipe.Variables, wv, wv.Order)
	pipe.Variables.Order = leading(pipe.Variables.Order, nil, wv.Order)

	taken := map[string][]string{}
	for _, name := range pipe.Order {
		job := pipe.Jobs[name]
		if job == nil || strings.HasPrefix(name, ".") {
			continue
		}

		var own, names []string
		for _, held := range job.Variables.Order {
			if wroteVariable(prov, job, held) {
				own = append(own, held)
			}
		}
		for _, w := range wv.Order {
			if inheritsVariable(job.Inherit, w) && !slices.Contains(own, w) {
				names = append(names, w)
			}
		}
		putVariables(&job.Variables, wv, names)
		job.Variables.Order = leading(job.Variables.Order, own, names)
		if len(names) > 0 {
			taken[name] = names
		}
	}

	return taken
}

// Variables::Helpers.merge_variables keeps the newer list in its order, then what is left of the older one
func leading(all, own, newer []string) []string {
	out := slices.Concat(own, newer)
	for _, name := range all {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}

	return out
}

func putVariables(dst *model.Variables, src model.Variables, names []string) {
	for _, name := range names {
		v, ok := src.Values[name]
		if !ok {
			continue
		}
		if dst.Values == nil {
			dst.Values = make(map[string]model.Variable, len(names))
		}
		if _, had := dst.Values[name]; !had {
			dst.Order = append(dst.Order, name)
		}
		dst.Values[name] = v
	}
}

func inheritsVariable(in *model.Inherit, name string) bool {
	switch {
	case in == nil:
		return true
	case in.VariableNames != nil:
		for _, listed := range in.VariableNames {
			if listed == name {
				return true
			}
		}

		return false
	case in.Variables != nil:
		return *in.Variables
	default:
		return true
	}
}

func wroteVariable(prov *provenance.Builder, job *model.Job, name string) bool {
	if _, held := job.Variables.Values[name]; !held {
		return false
	}
	if prov == nil {
		return true
	}

	path := yamlutil.Path{yamlutil.Key(job.Name), yamlutil.Key(variablesKey), yamlutil.Key(name)}
	for len(path) > 1 {
		if o, found := prov.Lookup(path.String()); found {
			return o.Kind != model.OriginGlobal
		}
		path = path[:len(path)-1]
	}

	return true
}
