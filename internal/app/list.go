package app

import (
	"context"
	"errors"
	"slices"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
)

type ListResult struct {
	LintResult
	Resolved *events.PipelineResolved
	Hidden   []HiddenJob
}

func List(ctx context.Context, opts LintOptions, em *events.Emitter) (ListResult, error) {
	snap := &resolvedSnapshot{}
	lint, err := resolveRun(ctx, "list", opts, em, snap, "")
	res := ListResult{LintResult: lint}
	if err != nil || lint.Failed() {
		return res, err
	}
	if !snap.taken {
		return res, errors.New("list: phase 12 never ran, so there is no composition to report")
	}

	res.Resolved = &snap.payload
	res.Hidden = announceHidden(opts, lint)
	em.Emit(events.TypePipelineResolved, snap.payload)
	emitHidden(em, res.Hidden)

	return res, nil
}

type resolvedSnapshot struct {
	payload    events.PipelineResolved
	taken      bool
	downstream *downstreamHook
}

func (s *resolvedSnapshot) readDownstream(h *downstreamHook) { s.downstream = h }

func (s *resolvedSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id != resolve.PhaseGraph {
		return
	}
	s.payload = resolvedPayload(st)
	s.downstream.attach(&s.payload)
	s.taken = true
}

func resolvedPayload(st *resolve.State) events.PipelineResolved {
	out := events.PipelineResolved{
		Created: true,
		Stages:  []string{},
		Jobs:    []events.ResolvedJob{},
	}
	if !pipelineCreated(st) {
		out.Created = false

		return out
	}
	if st.Graph != nil {
		out.Stages = append(out.Stages, st.Graph.Stages...)
	}

	for i := range st.Jobs {
		rj := &st.Jobs[i]
		if rj.Job == nil {
			continue
		}
		out.Jobs = append(out.Jobs, resolvedJob(rj))
	}

	return out
}

func pipelineCreated(st *resolve.State) bool {
	return st.Workflow == nil || st.Workflow.Created
}

func resolvedJob(rj *model.ResolvedJob) events.ResolvedJob {
	job := events.ResolvedJob{
		Name:         rj.Name,
		Stage:        rj.Stage,
		When:         string(rj.EffectiveWhen),
		Included:     rj.Included,
		Bridge:       rj.Bridge(),
		Needs:        needNames(rj.EffectiveNeeds),
		AllowFailure: rj.EffectiveAllowFailure.Allowed,
		RuleDecision: ruleDecision(rj),

		SchedulingType: schedulingType(rj),
	}
	if len(rj.EffectiveAllowFailure.ExitCodes) > 0 {
		job.AllowFailureExitCodes = append([]int(nil), rj.EffectiveAllowFailure.ExitCodes...)
	}

	return job
}

func schedulingType(rj *model.ResolvedJob) string {
	upstream := func(n model.Need) bool { return n.Pipeline != "" && n.Job == "" }
	if rj.EffectiveNeeds == nil || rj.Bridge() && slices.ContainsFunc(rj.EffectiveNeeds, upstream) {
		return events.SchedulingStage
	}

	return events.SchedulingDAG
}

func needNames(needs []model.Need) []string {
	out := make([]string, 0, len(needs))
	for _, n := range needs {
		if n.Project != "" || n.Pipeline != "" {
			continue
		}
		out = append(out, n.Job)
	}

	return out
}

func ruleDecision(rj *model.ResolvedJob) events.RuleDecision {
	switch {
	case rj.Rules != nil:
		d := events.RuleDecision{Kind: events.DecisionRules, Index: -1}
		if rj.Decision.Matched {
			d.Matched = true
			d.Index = rj.Decision.Index
		}

		return d
	case rj.Only != nil || rj.Except != nil:
		return events.RuleDecision{
			Kind:    events.DecisionOnlyExcept,
			Matched: rj.Policy != nil && rj.Policy.Included,
			Index:   -1,
		}
	default:
		return events.RuleDecision{
			Kind:    events.DecisionDefault,
			Matched: rj.Policy != nil && rj.Policy.Included,
			Index:   -1,
		}
	}
}
