package resolve

import (
	"context"
	"fmt"

	"github.com/kirg0/glci/internal/errs"
)

// ctx is unused today: phase 3 fetches through a port and will need cancellation
type Phase interface {
	ID() PhaseID
	Run(ctx context.Context, st *State) errs.List
}

type Hook interface {
	AfterPhase(id PhaseID, st *State)
}

type PipelineOptions struct {
	Phases    []Phase
	Hooks     []Hook
	StopAfter PhaseID
}

type Pipeline struct {
	phases    []Phase
	hooks     []Hook
	stopAfter PhaseID
}

func NewPipeline(opts PipelineOptions) (*Pipeline, error) {
	p := &Pipeline{
		phases:    append([]Phase(nil), opts.Phases...),
		hooks:     append([]Hook(nil), opts.Hooks...),
		stopAfter: opts.StopAfter,
	}

	if err := inRegistryOrder(p.phases); err != nil {
		return nil, err
	}

	if opts.StopAfter != "" && !p.runs(opts.StopAfter) {
		return nil, fmt.Errorf("cannot stop after phase %q: this pipeline does not run it", opts.StopAfter)
	}

	return p, nil
}

func inRegistryOrder(phases []Phase) error {
	registry := Phases()
	rank := make(map[PhaseID]int, len(registry))
	for i, id := range registry {
		rank[id] = i
	}

	seen := make(map[PhaseID]bool, len(phases))
	var prev PhaseID
	last := -1

	for _, ph := range phases {
		id := ph.ID()

		r, ok := rank[id]
		if !ok {
			return fmt.Errorf("cannot run phase %q: it is not a phase of the resolver", id)
		}
		if seen[id] {
			return fmt.Errorf("cannot run phase %q twice: a pipeline runs each phase once", id)
		}
		if r < last {
			return fmt.Errorf("cannot run phase %q after phase %q: the resolver runs it before", id, prev)
		}

		seen[id] = true
		prev, last = id, r
	}

	return nil
}

func (p *Pipeline) runs(id PhaseID) bool {
	for _, ph := range p.phases {
		if ph.ID() == id {
			return true
		}
	}

	return false
}

func (p *Pipeline) Run(ctx context.Context, st *State) {
	for _, ph := range p.phases {
		st.Diag.Append(ph.Run(ctx, st))

		for _, h := range p.hooks {
			h.AfterPhase(ph.ID(), st)
		}

		if st.Halted() || ph.ID() == p.stopAfter || ctx.Err() != nil {
			return
		}
	}
}
