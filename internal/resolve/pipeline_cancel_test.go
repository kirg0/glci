package resolve_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/resolve"
)

type cancelingPhase struct {
	*fakePhase

	cancel context.CancelFunc
}

func (p cancelingPhase) Run(ctx context.Context, st *resolve.State) errs.List {
	out := p.fakePhase.Run(ctx, st)
	p.cancel()

	return out
}

func TestPipelineStopsAfterThePhaseDuringWhichTheContextWasCancelled(t *testing.T) {
	t.Parallel()

	ids := threePhaseIDs()
	cases := []struct {
		name     string
		cancelAt int
		why      string
	}{
		{name: "no cancellation", cancelAt: -1, why: "control: the same phases and hooks run to the end"},
		{name: "the first phase", cancelAt: 0, why: "ADR-0377 D6"},
		{name: "the middle phase", cancelAt: 1, why: "ADR-0377 D6"},
		{name: "the last phase", cancelAt: 2, why: "ADR-0377 D6: nothing is left to skip"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			log := &runLog{}
			var phases []resolve.Phase
			var want []string
			for i, id := range ids {
				var phase resolve.Phase = &fakePhase{id: id, log: log}
				if i == tt.cancelAt {
					phase = cancelingPhase{fakePhase: &fakePhase{id: id, log: log}, cancel: cancel}
				}
				phases = append(phases, phase)
				if tt.cancelAt < 0 || i <= tt.cancelAt {
					want = append(want, ranPhase(id), ranHook("a", id), ranHook("b", id))
				}
			}

			st := &resolve.State{File: rootFile}
			mustPipeline(t, resolve.PipelineOptions{
				Phases: phases,
				Hooks:  []resolve.Hook{&fakeHook{name: "a", log: log}, &fakeHook{name: "b", log: log}},
			}).Run(ctx, st)

			if diff := cmp.Diff(want, log.calls); diff != "" {
				t.Errorf("why: %s\ncalls (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}
