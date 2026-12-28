package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

type ShowResult struct {
	ListResult
	Shown []events.JobShown
}

func Show(ctx context.Context, opts LintOptions, name string, em *events.Emitter) (ShowResult, error) {
	snap := &resolvedSnapshot{}
	jobs := &instancesSnapshot{}
	lint, err := resolveRun(ctx, "show", opts, em, hookChain{snap, jobs}, "")
	res := ShowResult{ListResult: ListResult{LintResult: lint}}
	if err != nil || lint.Failed() {
		return res, err
	}
	if !snap.taken {
		return res, errors.New("show: phase 12 never ran, so there is no job to show")
	}

	res.Resolved = &snap.payload
	em.Emit(events.TypePipelineResolved, snap.payload)
	if !snap.payload.Created {
		return res, nil
	}

	found := instancesNamed(jobs.jobs, name)
	if len(found) == 0 {
		missing := fmt.Errorf("job %q is not in the pipeline", name)
		em.Emit(events.TypeError, events.Error{Message: missing.Error()})

		return res, missing
	}
	if err := narrowExplain(&res, found); err != nil {
		return res, err
	}
	for _, rj := range found {
		shown, err := jobShown(rj, showMask(lint, rj))
		if err != nil {
			return res, err
		}
		if lint.trace != nil {
			shown.Origins = shownOrigins(lint.trace.Group(rj.Job.Name), shown.Config)
		}
		res.Shown = append(res.Shown, shown)
		em.Emit(events.TypeJobShown, shown)
	}

	return res, nil
}

func showMask(lint LintResult, rj *model.ResolvedJob) func(string) string {
	if lint.variables == nil {
		return lint.mask
	}
	var extra []vars.Var
	if lint.Pipeline != nil {
		extra = globalVariables(lint.Pipeline.Variables, lint.variables.opts.File)
	}
	job := vars.NewStore()
	job.SetDeclared(vars.LevelJob, rj.Env, rj.Name)

	return lint.variables.maskWith(append(extra, job.Raw().Vars()...))
}

type instancesSnapshot struct {
	jobs []model.ResolvedJob
}

func (s *instancesSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id != resolve.PhaseGraph {
		return
	}
	s.jobs = slices.Clone(st.Jobs)
}

func instancesNamed(jobs []model.ResolvedJob, name string) []*model.ResolvedJob {
	var out []*model.ResolvedJob
	for _, i := range instanceIndexes(jobs, name) {
		out = append(out, &jobs[i])
	}

	return out
}

func instanceIndexes(jobs []model.ResolvedJob, name string) []int {
	for i := range jobs {
		if jobs[i].Job != nil && jobs[i].Name == name {
			return []int{i}
		}
	}

	var out []int
	for i := range jobs {
		if jobs[i].Job != nil && jobs[i].Job.Name == name {
			out = append(out, i)
		}
	}

	return out
}

func narrowExplain(res *ShowResult, found []*model.ResolvedJob) error {
	if res.trace == nil || res.Explain == nil {
		return nil
	}
	groups := make([]string, 0, len(found))
	for _, rj := range found {
		if !slices.Contains(groups, rj.Job.Name) {
			groups = append(groups, rj.Job.Name)
		}
	}
	trace, err := res.trace.ExplainGroups(groups)
	if err != nil {
		return err
	}
	res.Explain = trace

	return nil
}

func jobShown(rj *model.ResolvedJob, mask func(string) string) (events.JobShown, error) {
	config, err := report.TypedJob(rj.Job)
	if err != nil {
		return events.JobShown{}, err
	}
	summary := resolvedJob(rj)

	out := events.JobShown{
		Name:                  rj.Name,
		Job:                   rj.Job.Name,
		Instance:              rj.Instance,
		Total:                 rj.Total,
		Stage:                 summary.Stage,
		Included:              summary.Included,
		When:                  summary.When,
		AllowFailure:          summary.AllowFailure,
		AllowFailureExitCodes: summary.AllowFailureExitCodes,
		Needs:                 summary.Needs,
		Interruptible:         rj.EffectiveInterruptible,
		Config:                config,
		Origins:               []events.ShownOrigin{},
		RuleDecision: events.ShownDecision{
			Kind:    summary.RuleDecision.Kind,
			Matched: summary.RuleDecision.Matched,
			Index:   summary.RuleDecision.Index,
		},
	}
	if rj.EffectiveStartIn != 0 {
		out.StartIn = rj.EffectiveStartIn.String()
	}
	if rj.Err != nil {
		out.Error = rj.Err.Error()
		if mask != nil {
			out.Error = mask(out.Error)
		}
	}

	switch out.RuleDecision.Kind {
	case events.DecisionRules:
		out.RuleDecision.Rules = shownRules(rj, mask)
	case events.DecisionOnlyExcept:
		out.RuleDecision.Policy = shownPolicy(rj.Policy, mask)
	}

	return out, nil
}

func shownRules(rj *model.ResolvedJob, mask func(string) string) []events.ShownRule {
	out := make([]events.ShownRule, 0, len(rj.Rules))
	for i, rule := range rj.Rules {
		row := events.ShownRule{Index: i, Condition: rule.If}
		for _, ev := range rj.Decision.Evaluations {
			if ev.Index != i {
				continue
			}
			row.Evaluated = true
			row.Satisfied = ev.Satisfied
			row.Condition = ev.Condition
			row.Clauses = shownClauses(ev.Clauses)
			row.Variables = shownVariables(ev.Variables, mask)
		}
		out = append(out, row)
	}

	return out
}

func shownClauses(cs []model.ClauseVerdict) []events.ShownClause {
	out := make([]events.ShownClause, 0, len(cs))
	for _, c := range cs {
		out = append(out, events.ShownClause{
			Kind:      c.Kind.String(),
			Satisfied: c.Satisfied,
			Reason:    c.Reason,
			Pattern:   c.Pattern,
			Path:      c.Path,
		})
	}

	return out
}

func shownVariables(vs []model.ConditionVariable, mask func(string) string) []events.ShownVariable {
	out := make([]events.ShownVariable, 0, len(vs))
	for _, v := range vs {
		row := events.ShownVariable{Name: v.Name, Input: v.Input, Defined: v.Defined, Masked: v.Masked}
		if !v.Masked {
			row.Value = v.Value
			if mask != nil {
				row.Value = mask(row.Value)
			}
		}
		out = append(out, row)
	}

	return out
}

func shownPolicy(p *model.PolicyDecision, mask func(string) string) *events.ShownPolicy {
	out := &events.ShownPolicy{Only: []events.ShownVerdict{}, Except: []events.ShownVerdict{}}
	if p == nil {
		return out
	}
	out.Only = append(out.Only, shownVerdicts(p.Only, mask)...)
	out.Except = append(out.Except, shownVerdicts(p.Except, mask)...)

	return out
}

func shownVerdicts(vs []model.PolicyVerdict, mask func(string) string) []events.ShownVerdict {
	out := make([]events.ShownVerdict, 0, len(vs))
	for _, v := range vs {
		out = append(out, events.ShownVerdict{
			Kind:      v.Kind.String(),
			Satisfied: v.Satisfied,
			Match:     v.Match,
			Path:      v.Path,
			Reason:    v.Reason,
			Variables: shownVariables(v.Variables, mask),
		})
	}

	return out
}
