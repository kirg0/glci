package tui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func TestTreeScreenDrawsTheChildPipelinesBelowThePipeline(t *testing.T) {
	t.Parallel()

	plain := treePipeline()
	r := treePipeline()
	r.Jobs = append(r.Jobs, events.ResolvedJob{
		Name: "zzz-down", Stage: "deploy", When: "on_success", Included: true, Bridge: true, Needs: []string{},
		Downstream: &events.Downstream{
			Summary: "child pipeline of local zzz.yml: 1 job in 1 stage, not run",
			Pipeline: &events.PipelineResolved{Created: true, Stages: []string{"one"}, Jobs: []events.ResolvedJob{
				{Name: "zzz-nested", Stage: "one", When: "on_success", Included: true, Bridge: true, Needs: []string{},
					Downstream: &events.Downstream{Summary: "multi-project pipeline of zzz-group/zzz-project: reference only, the configuration of that project is not fetched"}},
			}},
		},
	})
	blocks := map[report.Style][]string{
		report.Symbols: {
			"child pipelines, not run:",
			"  ▸ zzz-down: child pipeline of local zzz.yml: 1 job in 1 stage, not run",
			"    ▸ zzz-nested: multi-project pipeline of zzz-group/zzz-project: reference only, the configuration of that project is not fetched",
		},
		report.Letters: {
			"child pipelines, not run:",
			"  > zzz-down: child pipeline of local zzz.yml: 1 job in 1 stage, not run",
			"    > zzz-nested: multi-project pipeline of zzz-group/zzz-project: reference only, the configuration of that project is not fetched",
		},
	}

	for _, graph := range []bool{false, true} {
		for _, style := range []report.Style{report.Symbols, report.Letters} {
			t.Run(fmt.Sprintf("graph=%v/style=%v", graph, style), func(t *testing.T) {
				t.Parallel()

				var control screen = newTreeScreen(graph, style, report.NoColor)
				control, _ = feed(t, control, treeEvent(plain))
				for _, l := range linesOf(control.View(200, 100)) {
					if l == blocks[style][0] {
						t.Fatalf("the control pipeline without a bridge job draws the block:\n%s", control.View(200, 100))
					}
				}

				var s screen = newTreeScreen(graph, style, report.NoColor)
				s, _ = feed(t, s, treeEvent(r))
				head := treeRef(r, graph, 200, style, report.NoColor)
				want := append(slices.Clone(head), blocks[style]...)
				if diff := cmp.Diff(want, linesOf(s.View(200, 100))); diff != "" {
					t.Errorf("SPEC §13.4, §8.2: the block sits under the diagram (-want +got):\n%s", diff)
				}
			})
		}
	}
}
