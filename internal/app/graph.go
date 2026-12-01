package app

import (
	"context"
	"errors"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/resolve"
)

type GraphResult struct {
	LintResult
	Graph *graph.Graph
}

func Graph(ctx context.Context, opts LintOptions, em *events.Emitter) (GraphResult, error) {
	snap := &graphSnapshot{}
	lint, err := resolveRun(ctx, "graph", opts, em, snap, "")
	res := GraphResult{LintResult: lint}
	if err != nil || lint.Failed() {
		return res, err
	}
	if !snap.taken {
		return res, errors.New("graph: phase 12 never ran, so there is no graph to print")
	}
	res.Graph = snap.graph

	return res, nil
}

type graphSnapshot struct {
	graph *graph.Graph
	taken bool
}

func (s *graphSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id != resolve.PhaseGraph {
		return
	}
	s.graph = st.Graph
	s.taken = true
}
