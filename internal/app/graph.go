package app

import (
	"context"
	"errors"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/resolve"
)

type GraphResult struct {
	ListResult
	Graph *graph.Graph
}

func Graph(ctx context.Context, opts LintOptions, em *events.Emitter) (GraphResult, error) {
	snap := &resolvedSnapshot{}
	drawn := &graphSnapshot{}
	lint, err := resolveRun(ctx, "graph", opts, em, hookChain{snap, drawn}, "")
	res := GraphResult{ListResult: ListResult{LintResult: lint}}
	if err != nil || lint.Failed() {
		return res, err
	}
	if !snap.taken {
		return res, errors.New("graph: phase 12 never ran, so there is no graph to print")
	}
	res.Resolved = &snap.payload
	res.Graph = drawn.graph
	em.Emit(events.TypePipelineResolved, snap.payload)

	return res, nil
}

type graphSnapshot struct {
	graph *graph.Graph
}

func (s *graphSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id != resolve.PhaseGraph {
		return
	}
	s.graph = st.Graph
}
