package app

import (
	"context"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/resolve"
)

func JobsInputFor(ctx context.Context, command string, opts LintOptions, em *events.Emitter) (*check.JobsInput, LintResult, error) {
	snap := &jobsSnapshot{}
	res, err := resolveRun(ctx, command, opts, em, snap, resolve.PhaseGraph)

	return snap.input, res, err
}

type jobsSnapshot struct {
	input      *check.JobsInput
	downstream *downstreamHook
}

func (s *jobsSnapshot) readDownstream(h *downstreamHook) { s.downstream = h }

func (s *jobsSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	switch {
	case id == resolve.PhaseJobrules && st.Jobs != nil:
		s.input = &check.JobsInput{Created: pipelineCreated(st), Jobs: st.Jobs}
	case id == resolve.PhaseGraph && s.input != nil:
		if s.downstream != nil {
			s.input.Downstream = s.downstream.out
		}
		for _, d := range st.Diag.Errs {
			switch d.Code {
			case check.JobNeedsExcluded.String():
				s.input.Needs = append(s.input.Needs, d)
			case check.VarExpand.String():
				s.input.Expand = append(s.input.Expand, d)
			case check.PipeRules.String():
				s.input.Rules = append(s.input.Rules, d)
			}
		}
	}
}
