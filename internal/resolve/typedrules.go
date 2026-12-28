package resolve

import (
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	workflowKey     = "workflow"
	nameKey         = "name"
	autoCancelKey   = "auto_cancel"
	ifKey           = "if"
	existsKey       = "exists"
	whenKey         = "when"
	pathsKey        = "paths"
	compareToKey    = "compare_to"
	projectKey      = "project"
	refKey          = "ref"
	onNewCommitKey  = "on_new_commit"
	onJobFailureKey = "on_job_failure"
	allowFailureKey = "allow_failure"
	needsKey        = "needs"
)

func (t *typer) workflow(entry yamlutil.Entry) *model.Workflow {
	wf := &model.Workflow{Pos: modelPos(entry.Pos)}
	fields, isMapping := t.files.Mapping(t.file, entry.Value)
	if !isMapping {
		return wf
	}

	for _, field := range fields {
		switch field.Key {
		case nameKey:
			wf.Name, _ = scalarText(field.Value)
			wf.NamePos = modelPos(field.Pos)
		case autoCancelKey:
			wf.AutoCancel = autoCancelOf(t.fileOf(field.Value), field.Value)
		case rulesKey:
			wf.Rules = t.workflowRules(field.Value)
			wf.HasRules = true
		}
	}

	return wf
}

func (t *typer) workflowRules(n yamlutil.Node) []model.WorkflowRule {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence || len(items) == 0 {
		return nil
	}

	out := make([]model.WorkflowRule, 0, len(items))
	for _, item := range items {
		r, fields, ok := t.rule(item)
		if !ok {
			continue
		}
		wr := model.WorkflowRule{
			If:        r.If,
			Changes:   r.Changes,
			Exists:    r.Exists,
			Clauses:   r.Clauses,
			Variables: r.Variables,
			IfPos:     r.IfPos,
			Pos:       r.Pos,
		}
		if r.When != nil {
			wr.When = *r.When
		}
		for _, field := range fields {
			switch field.Key {
			case autoCancelKey:
				wr.AutoCancel = autoCancelOf(t.fileOf(field.Value), field.Value)
			case startInKey:
				wr.StartIn = opaqueOf(field.Value)
			case allowFailureKey:
				wr.AllowFailure = opaqueOf(field.Value)
			case needsKey:
				wr.Needs = opaqueOf(field.Value)
			}
		}
		out = append(out, wr)
	}

	return out
}

func (t *typer) rule(item yamlutil.Node) (model.Rule, []yamlutil.Entry, bool) {
	fields, isMapping := t.files.Mapping(t.file, item)
	if !isMapping {
		return model.Rule{}, nil, false
	}

	r := ruleOf(fields, t.files.NodePos(t.file, item), t.fileOf)
	for _, field := range fields {
		if field.Key == variablesKey {
			r.Variables = t.variables(field.Value)
		}
	}

	return r, fields, true
}

func ruleOf(fields []yamlutil.Entry, at yamlutil.Pos, fileOf func(yamlutil.Node) string) model.Rule {
	r := model.Rule{Pos: modelPos(at)}
	if len(fields) > 0 {
		r.Pos = modelPos(fields[0].Pos)
	}
	for _, field := range fields {
		switch field.Key {
		case ifKey:
			r.IfPos = modelPos(field.Pos)
			if isNull(field.Value) {
				continue
			}
			if text, ok := scalarText(field.Value); ok {
				r.If = text
				r.Clauses = append(r.Clauses, model.ClauseIf)
			}
		case changesKey:
			if c := changesOf(fileOf(field.Value), field.Value); c != nil {
				r.Changes = c
				r.Clauses = append(r.Clauses, model.ClauseChanges)
			}
		case existsKey:
			if e := existsOf(fileOf(field.Value), field.Value); e != nil {
				r.Exists = e
				r.Clauses = append(r.Clauses, model.ClauseExists)
			}
		case whenKey:
			if text, ok := scalarText(field.Value); ok && text != "" {
				w := model.When(text)
				r.When = &w
			}
		}
	}

	return r
}

func changesOf(file string, n yamlutil.Node) *model.Changes {
	if _, isSequence := yamlutil.Sequence(n); isSequence {
		return &model.Changes{Paths: policyList(n)}
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	c := &model.Changes{}
	for _, field := range fields {
		switch field.Key {
		case pathsKey:
			c.Paths = policyList(field.Value)
		case compareToKey:
			if isNull(field.Value) {
				c.CompareToNull = true

				continue
			}
			if text, ok := scalarText(field.Value); ok {
				c.CompareTo = &text
			}
		}
	}

	return c
}

func existsOf(file string, n yamlutil.Node) *model.Exists {
	if v, _ := yamlutil.Value(n); v != nil {
		if path, isString := v.(string); isString {
			return &model.Exists{Paths: []string{path}}
		}
	}
	if _, isSequence := yamlutil.Sequence(n); isSequence {
		return &model.Exists{Paths: policyList(n)}
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	e := &model.Exists{}
	for _, field := range fields {
		switch field.Key {
		case pathsKey:
			e.Paths = policyList(field.Value)
		case projectKey:
			e.Project, _ = scalarText(field.Value)
		case refKey:
			e.Ref, _ = scalarText(field.Value)
		}
	}

	return e
}

func autoCancelOf(file string, n yamlutil.Node) *model.AutoCancel {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	ac := &model.AutoCancel{}
	for _, field := range fields {
		switch field.Key {
		case onNewCommitKey:
			ac.OnNewCommit, _ = scalarText(field.Value)
		case onJobFailureKey:
			ac.OnJobFailure, _ = scalarText(field.Value)
		}
	}

	return ac
}

func opaqueOf(n yamlutil.Node) model.Opaque {
	v, ok := yamlutil.Value(n)
	if !ok {
		return nil
	}

	return v
}

func inheritOf(file string, n yamlutil.Node) *model.Inherit {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	in := &model.Inherit{}
	for _, field := range fields {
		switch field.Key {
		case defaultKey:
			in.Default, in.DefaultKeys = inheritSwitch(field.Value)
		case variablesKey:
			in.Variables, in.VariableNames = inheritSwitch(field.Value)
		}
	}

	return in
}

func inheritSwitch(n yamlutil.Node) (*bool, []string) {
	if _, isSequence := yamlutil.Sequence(n); isSequence {
		return nil, policyList(n)
	}
	if b, ok := boolValue(n); ok {
		return &b, nil
	}

	return nil, nil
}
