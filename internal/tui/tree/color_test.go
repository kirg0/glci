package tree_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

var sgrSequence = regexp.MustCompile("\x1b\\[[0-9;]*m")

func colorPipeline() events.PipelineResolved {
	return events.PipelineResolved{
		Created: true,
		Stages:  []string{".pre", "build", "test", ".post"},
		Jobs: []events.ResolvedJob{
			{Name: "real ✓", Stage: "build", When: "on_success", Included: true, Needs: []string{}},
			{Name: "gone", Stage: "build", When: "never", Included: false, Needs: []string{}},
			{Name: "unit", Stage: "test", When: "manual", Included: true, Needs: []string{}},
			{Name: "soon", Stage: "test", When: "delayed", Included: true, Needs: []string{}},
			{Name: "shaky", Stage: "test", When: "on_success", Included: true, AllowFailure: true, Needs: []string{}},
		},
	}
}

func TestRenderStagesColored(t *testing.T) {
	t.Parallel()

	r := colorPipeline()
	hidden := []string{".a", ".b"}

	for _, width := range []int{80, 24, 100, 120} {
		for _, letters := range []bool{false, true} {
			plain := tree.RenderStagesWithHidden(r, hidden, width, letters)
			if !strings.Contains(plain, "real ✓") && !letters {
				t.Fatalf("the glyph inside a job name is not in the render:\n%s", plain)
			}
			if got := tree.RenderStagesColored(r, hidden, width, letters, report.NoColor); got != plain {
				t.Errorf("width %d, letters %t: NoColor differs from the uncoloured render (-plain +colored):\n%s", width, letters, cmp.Diff(plain, got))
			}
			for _, depth := range []report.ColorDepth{report.Color16, report.Color256, report.TrueColor} {
				got := tree.RenderStagesColored(r, hidden, width, letters, depth)
				if diff := cmp.Diff(plain, sgrSequence.ReplaceAllString(got, "")); diff != "" {
					t.Errorf("width %d, letters %t, depth %d: without SGR the render differs, widths moved (-plain +colored):\n%s", width, letters, depth, diff)
				}
				if again := tree.RenderStagesColored(r, hidden, width, letters, depth); again != got {
					t.Errorf("width %d, letters %t, depth %d: two renders differ", width, letters, depth)
				}
				if letters {
					if strings.Contains(got, "\x1b[") {
						t.Errorf("width %d, depth %d: letters carry an escape (ADR-0221):\n%q", width, depth, got)
					}

					continue
				}
				if !strings.Contains(got, "\x1b[") {
					t.Errorf("width %d, depth %d: the glyph tree holds no SGR:\n%s", width, depth, got)
				}
				if strings.Contains(got, "real \x1b[") {
					t.Errorf("width %d, depth %d: the glyph inside a job name is painted: %q", width, depth, got)
				}
			}
		}
	}
}

func TestRenderStagesColoredPaintsTheMarkOnly(t *testing.T) {
	t.Parallel()

	r := events.PipelineResolved{Created: true, Stages: []string{"build"}, Jobs: []events.ResolvedJob{
		{Name: "compile", Stage: "build", When: "on_success", Included: true, Needs: []string{}},
	}}

	got := tree.RenderStagesColored(r, nil, 80, false, report.Color16)
	want := "" +
		"┌─ build ───┐\n" +
		"│ \x1b[90m○\x1b[0m compile │\n" +
		"└───────────┘\n"

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("a pending job is drawn as a grey ring, the frame and the name stay plain (-want +got):\n%s", diff)
	}
}
