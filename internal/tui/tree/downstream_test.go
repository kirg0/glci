package tree_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

func downstreamJob(name string, d *events.Downstream) events.ResolvedJob {
	return events.ResolvedJob{Name: name, Stage: "test", When: "on_success", Included: true, Bridge: d != nil, Needs: []string{}, Downstream: d}
}

func TestRenderDownstream(t *testing.T) {
	t.Parallel()

	plain := events.PipelineResolved{Created: true, Stages: []string{"test"}, Jobs: []events.ResolvedJob{downstreamJob("a", nil)}}
	excluded := events.PipelineResolved{Created: true, Stages: []string{"test"}, Jobs: []events.ResolvedJob{
		{Name: "gone", Stage: "test", When: "never", Included: false, Bridge: true, Needs: []string{}},
	}}
	one := events.PipelineResolved{Created: true, Stages: []string{"test"}, Jobs: []events.ResolvedJob{
		downstreamJob("a", nil),
		downstreamJob("down", &events.Downstream{Summary: "child pipeline of local child.yml: 1 job in 1 stage, not run"}),
	}}
	grand := &events.Downstream{Summary: "child pipeline of local grand.yml: 1 job in 1 stage, not run"}
	nested := events.PipelineResolved{Created: true, Stages: []string{"test"}, Jobs: []events.ResolvedJob{
		downstreamJob("down", &events.Downstream{
			Summary: "child pipeline of local child.yml: 1 job in 1 stage, not run",
			Pipeline: &events.PipelineResolved{Created: true, Stages: []string{"one"}, Jobs: []events.ResolvedJob{
				downstreamJob("plain", nil),
				downstreamJob("nested", grand),
			}},
		}),
		downstreamJob("other", &events.Downstream{Summary: "multi-project pipeline of zzz-group/zzz-project: reference only, the configuration of that project is not fetched"}),
	}}
	deep := events.PipelineResolved{Created: true, Stages: []string{"test"}, Jobs: []events.ResolvedJob{
		downstreamJob("d1", &events.Downstream{
			Summary: "s1",
			Pipeline: &events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{
				downstreamJob("d2", &events.Downstream{
					Summary: "s2",
					Pipeline: &events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{
						downstreamJob("d3", &events.Downstream{Summary: "s3"}),
					}},
				}),
			}},
		}),
	}}

	tests := []struct {
		name    string
		r       events.PipelineResolved
		letters bool
		want    string
		why     string
	}{
		{name: "no bridge job: empty", r: plain, want: "", why: "SPEC §13.4 a pipeline without trigger children draws no block"},
		{name: "an excluded bridge job without downstream: empty", r: excluded, want: "", why: "rules excluded the bridge job, nothing was resolved"},
		{
			name: "one child", r: one,
			want: "child pipelines, not run:\n  ▸ down: child pipeline of local child.yml: 1 job in 1 stage, not run",
			why:  "SPEC §13.4 the child is a collapsed branch marked as not run; a job without downstream is not listed",
		},
		{
			name: "one child in letters", r: one, letters: true,
			want: "child pipelines, not run:\n  > down: child pipeline of local child.yml: 1 job in 1 stage, not run",
			why:  "SPEC §8.2 NO_COLOR and letters are ASCII",
		},
		{
			name: "a grandchild is indented by two spaces", r: nested,
			want: "child pipelines, not run:\n" +
				"  ▸ down: child pipeline of local child.yml: 1 job in 1 stage, not run\n" +
				"    ▸ nested: child pipeline of local grand.yml: 1 job in 1 stage, not run\n" +
				"  ▸ other: multi-project pipeline of zzz-group/zzz-project: reference only, the configuration of that project is not fetched",
			why: "the order is that of r.Jobs; a child job without downstream is skipped, a sibling returns to the first level",
		},
		{
			name: "a grandchild in letters", r: nested, letters: true,
			want: "child pipelines, not run:\n" +
				"  > down: child pipeline of local child.yml: 1 job in 1 stage, not run\n" +
				"    > nested: child pipeline of local grand.yml: 1 job in 1 stage, not run\n" +
				"  > other: multi-project pipeline of zzz-group/zzz-project: reference only, the configuration of that project is not fetched",
			why: "letters change the marker only",
		},
		{
			name: "three levels", r: deep,
			want: "child pipelines, not run:\n  ▸ d1: s1\n    ▸ d2: s2\n      ▸ d3: s3",
			why:  "two more spaces per level of nesting",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tree.RenderDownstream(tc.r, tc.letters, report.NoColor)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("RenderDownstream (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if again := tree.RenderDownstream(tc.r, tc.letters, report.NoColor); again != got {
				t.Errorf("two renders differ:\n%q\n%q", got, again)
			}
			if strings.HasSuffix(got, "\n") {
				t.Errorf("the block ends with a newline: %q", got)
			}
			if strings.Contains(got, "\x1b") {
				t.Errorf("NoColor carries an escape: %q", got)
			}
		})
	}
}

func TestRenderDownstreamColored(t *testing.T) {
	t.Parallel()

	r := events.PipelineResolved{Created: true, Stages: []string{"test"}, Jobs: []events.ResolvedJob{
		downstreamJob("down", &events.Downstream{Summary: "child pipeline of local child.yml: 1 job in 1 stage, not run"}),
	}}

	plain := tree.RenderDownstream(r, false, report.NoColor)
	if plain == "" {
		t.Fatal("the control render is empty: the fixture draws no block")
	}
	for _, depth := range []report.ColorDepth{report.Color16, report.Color256, report.TrueColor} {
		got := tree.RenderDownstream(r, false, depth)
		if !strings.Contains(got, "\x1b[") {
			t.Errorf("depth %d: no escape in the render:\n%q", depth, got)
		}
		if diff := cmp.Diff(plain, sgrSequence.ReplaceAllString(got, "")); diff != "" {
			t.Errorf("depth %d: without SGR the render differs from the plain one (-plain +colored):\n%s", depth, diff)
		}
		if !strings.HasPrefix(got, "\x1b[") {
			t.Errorf("depth %d: the header is not painted:\n%q", depth, got)
		}
	}

	want16 := "\x1b[33mchild pipelines, not run:\x1b[0m\n  \x1b[33m▸\x1b[0m down: child pipeline of local child.yml: 1 job in 1 stage, not run"
	if got := tree.RenderDownstream(r, false, report.Color16); got != want16 {
		t.Errorf("16 colours, marker and header are yellow, SGR 33 (-want +got):\n%s", cmp.Diff(want16, got))
	}

	letters := tree.RenderDownstream(r, true, report.TrueColor)
	if strings.Contains(letters, "\x1b") {
		t.Errorf("letters carry an escape (ADR-0221): %q", letters)
	}
}
