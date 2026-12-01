package tree_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/tui/tree"
)

func TestRenderStagesWithHiddenDrawsThemAfterTheStages(t *testing.T) {
	t.Parallel()

	twoStages := events.PipelineResolved{
		Created: true,
		Stages:  []string{".pre", "build", "test", ".post"},
		Jobs: []events.ResolvedJob{
			{Name: "real", Stage: "build", When: "on_success", Included: true, Needs: []string{}},
			{Name: "unit", Stage: "test", When: "on_success", Included: true, Needs: []string{}},
		},
	}
	noJob := events.PipelineResolved{Created: true, Stages: []string{".pre", "build", ".post"}, Jobs: []events.ResolvedJob{}}
	hidden := []string{".a", ".a-much-longer-hidden-name"}

	tests := []struct {
		name    string
		r       events.PipelineResolved
		hidden  []string
		width   int
		letters bool
		want    string
		why     string
	}{
		{
			name: "glyphs: a band of their own, no arrow, the widest name sets every column", r: twoStages, hidden: hidden, width: 100,
			want: "" +
				"┌─ build ────────────────────┐   ┌─ test ─────────────────────┐\n" +
				"│ ○ real                     │──▶│ ○ unit                     │\n" +
				"└────────────────────────────┘   └────────────────────────────┘\n" +
				"\n" +
				"┌─ hidden ───────────────────┐\n" +
				"│ .a                         │\n" +
				"│ .a-much-longer-hidden-name │\n" +
				"└────────────────────────────┘\n",
			why: "SPEC §4.4: hidden jobs are the product of a template and belong to no stage",
		},
		{
			name: "letters: the same layout", r: twoStages, hidden: hidden, width: 100, letters: true,
			want: "" +
				"+- build --------------------+   +- test ---------------------+\n" +
				"| WAIT     real              |-->| WAIT     unit              |\n" +
				"+----------------------------+   +----------------------------+\n" +
				"\n" +
				"+- hidden -------------------+\n" +
				"| .a                         |\n" +
				"| .a-much-longer-hidden-name |\n" +
				"+----------------------------+\n",
			why: "NO_COLOR draws the same frames in letters (ADR-0221)",
		},
		{
			name: "a template of hidden jobs only", r: noJob, hidden: []string{".build"}, width: 100,
			want: "" +
				"┌─ hidden ─┐\n" +
				"│ .build   │\n" +
				"└──────────┘\n",
			why: "a template without a visible job still draws what it is made of",
		},
		{
			name: "no pipeline created draws nothing, hidden jobs included", r: events.PipelineResolved{}, hidden: []string{".build"}, width: 100,
			want: "",
			why:  "the tree belongs to a created pipeline",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tree.RenderStagesWithHidden(tc.r, tc.hidden, tc.width, tc.letters)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\nrender (-want +got):\n%s", tc.why, diff)
			}
			if again := tree.RenderStagesWithHidden(tc.r, tc.hidden, tc.width, tc.letters); again != got {
				t.Errorf("two renders of the same input differ:\n%s\n---\n%s", got, again)
			}
		})
	}
}

func TestRenderStagesIsRenderStagesWithNoHidden(t *testing.T) {
	t.Parallel()

	rows := loadStagesCases(t)
	for _, row := range rows {
		for _, form := range stagesForms() {
			for _, w := range stagesWidths {
				plain := tree.RenderStages(row.resolved(), w, form.letters)
				if got := tree.RenderStagesWithHidden(row.resolved(), nil, w, form.letters); got != plain {
					t.Errorf("%s/%s at %d: with nil hidden the render differs from RenderStages:\n%s\n---\n%s", row.Name, form.name, w, plain, got)
				}
				if got := tree.RenderStagesWithHidden(row.resolved(), []string{}, w, form.letters); got != plain {
					t.Errorf("%s/%s at %d: with no hidden job the render differs from RenderStages:\n%s\n---\n%s", row.Name, form.name, w, plain, got)
				}
			}
		}
	}
}
