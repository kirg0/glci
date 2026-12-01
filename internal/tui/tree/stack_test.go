package tree_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/tui/tree"
)

func stackPipeline() events.PipelineResolved {
	return events.PipelineResolved{
		Created: true,
		Stages:  []string{"build", "test", "deploy"},
		Jobs: []events.ResolvedJob{
			{Name: "compile", Stage: "build", When: "on_success", Included: true, Needs: []string{}},
			{Name: "unit", Stage: "test", When: "on_success", Included: true, Needs: []string{}},
			{Name: "ship", Stage: "deploy", When: "manual", Included: true, Needs: []string{}},
		},
	}
}

func bandsOf(out string) []string {
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n\n")
}

func TestRenderStagesStacksBelowOneHundredColumns(t *testing.T) {
	t.Parallel()

	r := stackPipeline()
	hidden := []string{".tpl", ".other"}

	tests := []struct {
		width     int
		wantBands int
		why       string
	}{
		{width: 1, wantBands: 4, why: "a degenerate width still stacks"},
		{width: 24, wantBands: 4, why: "narrow terminal"},
		{width: 80, wantBands: 4, why: "classic 80-column terminal"},
		{width: tree.NarrowWidth - 1, wantBands: 4, why: "one below the threshold: three stages and the hidden row, one column each"},
		{width: tree.NarrowWidth, wantBands: 2, why: "the threshold itself keeps columns: three stages in one band and the hidden row"},
		{width: 120, wantBands: 2, why: "the width of a stream that is no terminal"},
		{width: 200, wantBands: 2, why: "wide terminal"},
	}

	for _, letters := range []bool{false, true} {
		corner := "┌"
		if letters {
			corner = "+- "
		}
		for _, tc := range tests {
			bands := bandsOf(tree.RenderStagesWithHidden(r, hidden, tc.width, letters))
			if len(bands) != tc.wantBands {
				t.Errorf("letters=%t width %d: %d bands, want %d (%s)", letters, tc.width, len(bands), tc.wantBands, tc.why)

				continue
			}
			if tc.width >= tree.NarrowWidth {
				if got := strings.Count(strings.SplitN(bands[0], "\n", 2)[0], corner); got != 3 {
					t.Errorf("letters=%t width %d: first band holds %d columns, want 3", letters, tc.width, got)
				}

				continue
			}
			for i, band := range bands {
				if got := strings.Count(strings.SplitN(band, "\n", 2)[0], corner); got != 1 {
					t.Errorf("letters=%t width %d: band %d holds %d columns, want 1", letters, tc.width, i+1, got)
				}
				if strings.Contains(band, "▶") || strings.Contains(band, "-->") {
					t.Errorf("letters=%t width %d: band %d carries an arrow although it is a lone column:\n%s", letters, tc.width, i+1, band)
				}
			}
		}
	}
}

func TestRenderStagesStackKeepsOrderAndNames(t *testing.T) {
	t.Parallel()

	out := tree.RenderStagesWithHidden(stackPipeline(), []string{".tpl"}, 99, false)
	last := -1
	for _, name := range []string{"build", "compile", "test", "unit", "deploy", "ship", "hidden", ".tpl"} {
		at := strings.Index(out, name)
		if at <= last {
			t.Errorf("%q sits at %d, not after the previous name (%d); the stack keeps the stage order, the hidden row last:\n%s", name, at, last, out)
		}
		last = at
	}
}

func TestRenderStagesColoredStacksLikePlain(t *testing.T) {
	t.Parallel()

	r := stackPipeline()
	hidden := []string{".tpl"}
	for _, width := range []int{80, tree.NarrowWidth - 1} {
		plain := tree.RenderStagesWithHidden(r, hidden, width, false)
		wide := tree.RenderStagesWithHidden(r, hidden, tree.NarrowWidth, false)
		if plain == wide {
			t.Fatalf("width %d renders as width 100; the control shows no stacking", width)
		}
		got := tree.RenderStagesColored(r, hidden, width, false, report.Color16)
		if diff := cmp.Diff(plain, sgrSequence.ReplaceAllString(got, "")); diff != "" {
			t.Errorf("width %d: coloured stack differs from the plain one (-plain +colored):\n%s", width, diff)
		}
	}
}

func TestNarrowWidthIsOneHundred(t *testing.T) {
	t.Parallel()

	if tree.NarrowWidth != 100 {
		t.Errorf("NarrowWidth = %d, want 100 (SPEC §8.2)", tree.NarrowWidth)
	}
}

func TestRenderHiddenIsTheHiddenRowOfRenderStages(t *testing.T) {
	t.Parallel()

	r := stackPipeline()
	hidden := []string{".tpl", ".other-wider-than-every-job"}

	if got := tree.RenderHidden(nil, false, report.NoColor); got != "" {
		t.Errorf("RenderHidden(nil) = %q, want nothing", got)
	}
	if got := tree.RenderHidden([]string{}, true, report.NoColor); got != "" {
		t.Errorf("RenderHidden(empty) = %q, want nothing", got)
	}
	for _, letters := range []bool{false, true} {
		full := bandsOf(tree.RenderStagesWithHidden(r, hidden, tree.NarrowWidth-1, letters))
		want := full[len(full)-1] + "\n"
		if got := tree.RenderHidden(hidden, letters, report.NoColor); got != want {
			t.Errorf("letters=%t: RenderHidden = %q, want the last band of the stage render %q", letters, got, want)
		}
		if !strings.Contains(want, ".other-wider-than-every-job") {
			t.Errorf("letters=%t: the control band holds no hidden name: %q", letters, want)
		}
	}
	coloured := tree.RenderHidden(hidden, false, report.Color16)
	if plain := tree.RenderHidden(hidden, false, report.NoColor); sgrSequence.ReplaceAllString(coloured, "") != plain {
		t.Errorf("coloured hidden row differs from plain without SGR:\n%q\n%q", coloured, plain)
	}
}
