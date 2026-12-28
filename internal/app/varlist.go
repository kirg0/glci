package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

type VariablesResult struct {
	LintResult
	Listed []events.VariableListed
}

func ListVariables(ctx context.Context, opts LintOptions, em *events.Emitter) (VariablesResult, error) {
	lint, err := resolveRun(ctx, "vars", opts, em, nil, resolve.PhaseWorkflow)
	res := VariablesResult{LintResult: lint}
	if err != nil || lint.Failed() {
		return res, err
	}
	if lint.Pipeline == nil || lint.variables == nil || lint.trace == nil {
		return res, errors.New("vars: phase 9 never ran, so there are no pipeline variables to list")
	}

	predef, guesses := vars.ConfigPredefined(lint.variables.facts())
	lint.variables.notes.Append(guesses)
	lint.variables.resolving()
	notes := lint.variables.takeNotes()
	res.Warnings.Append(notes)
	emitWarnings(em, notes)
	if note, ok := presenceNote(predef); ok {
		res.Warnings.Add(note)
		emitWarning(em, note)
	}
	if wf := lint.trace.Workflow; wf != nil && !wf.Created {
		note := errs.New("", errs.Position{},
			"workflow:rules created no pipeline for this profile, so the list has no workflow:rules:variables")
		res.Warnings.Add(note)
		emitWarning(em, note)
	}

	res.Listed = listedVariables(lint, predef)
	for _, row := range res.Listed {
		em.Emit(events.TypeVariableListed, row)
	}

	return res, nil
}

func presenceNote(predef vars.Result) (errs.Error, bool) {
	if predef.Measured {
		return errs.Error{}, false
	}
	source, _ := predef.Lookup("CI_PIPELINE_SOURCE")

	return errs.New("", errs.Position{}, fmt.Sprintf(
		"the presence of predefined variables is not measured for source %q: the %s column of SPEC §11.4 stands in, so which of them are defined is approximate",
		source.Value, predef.Column)), true
}

func listedVariables(lint LintResult, predef vars.Result) []events.VariableListed {
	r := lint.variables
	hides := r.protected.hiding(predef)
	store := vars.NewStore()
	predef.Put(store)
	if r.opts.HostEnv {
		for _, v := range vars.HostEnv(r.opts.Environ) {
			store.Set(v)
		}
	}
	for _, v := range globalVariables(lint.Pipeline.Variables, r.opts.File) {
		store.Set(v)
	}
	for _, v := range shown(lint.saved, hides) {
		store.Set(v)
	}
	secrets, _ := r.stored()
	for _, v := range shown(secrets, hides) {
		store.Set(v)
	}
	r.opts.setOn(store)
	for _, v := range r.files {
		store.Set(v)
	}
	for _, v := range shown(withoutFormSecrets(r.opts.Vars), hides) {
		store.Set(v)
	}

	hidden := map[string]vars.Var{}
	for _, v := range slices.Concat(lint.saved, secrets) {
		if hides(v) {
			hidden[v.Name] = v
		}
	}

	names := slices.AppendSeq(store.Names(), maps.Keys(hidden))
	for _, p := range predef.Vars {
		if !p.Defined {
			names = append(names, p.Name)
		}
	}
	for _, v := range r.opts.Unset {
		names = append(names, v.Name)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	mask := store.Raw().Mask

	out := make([]events.VariableListed, 0, len(names))
	for _, name := range names {
		if v, ok := store.Lookup(name); ok {
			row := definedRow(v, predef, mask)
			if v.Level == vars.LevelGlobal {
				row.Reason = workflowReason(lint.trace.Workflow, name)
			}
			out = append(out, row)

			continue
		}
		if level, origin, gone := store.Removed(name); gone {
			out = append(out, events.VariableListed{
				Name:   name,
				Level:  level.String(),
				Source: vars.SourceProfile.String(),
				Origin: origin,
			})

			continue
		}
		if v, ok := hidden[name]; ok {
			out = append(out, events.VariableListed{
				Name:   name,
				Level:  v.Level.String(),
				Source: v.Source.String(),
				Origin: v.Origin,
				Reason: "protected, and the ref of the profile is not",
			})

			continue
		}
		p, _ := predef.Lookup(name)
		out = append(out, events.VariableListed{
			Name:   name,
			Level:  vars.LevelPredefined.String(),
			Source: p.Source.String(),
			Origin: absentOrigin(p, r.opts.Profile),
			Reason: p.Reason,
		})
	}

	return out
}

func definedRow(v vars.Var, predef vars.Result, mask func(string) string) events.VariableListed {
	row := events.VariableListed{
		Name:    v.Name,
		Defined: true,
		Masked:  v.Masked,
		Level:   v.Level.String(),
		Source:  v.Source.String(),
		Origin:  v.Origin,
	}
	if !v.Masked {
		row.Value = mask(v.Value)
	}
	if v.Level == vars.LevelPredefined {
		if p, ok := predef.Lookup(v.Name); ok {
			row.Reason = mask(p.Reason)
		}
	}

	return row
}

func workflowReason(wf *model.WorkflowResult, name string) string {
	if wf == nil {
		return ""
	}
	if _, ok := wf.Variables.Values[name]; !ok {
		return ""
	}

	return fmt.Sprintf("set by rule %d of workflow:rules", wf.Decision.Index+1)
}

func absentOrigin(p vars.Predef, profile string) string {
	if p.Source == vars.SourceProfile && profile != "" {
		return "profile " + profile
	}

	return p.Source.String()
}

func globalVariables(block model.Variables, file string) []vars.Var {
	out := make([]vars.Var, 0, len(block.Order))
	for _, name := range block.Order {
		decl, ok := block.Values[name]
		if !ok {
			continue
		}
		origin := decl.Pos.File
		if origin == "" {
			origin = file
		}
		out = append(out, vars.Var{
			Name:   name,
			Value:  decl.Value,
			Raw:    decl.Expand != nil && !*decl.Expand,
			Level:  vars.LevelGlobal,
			Source: vars.SourceDeclared,
			Origin: origin,
			Pos:    errs.At(decl.Pos.File, decl.Pos.Line, decl.Pos.Col),
		})
	}

	return out
}
