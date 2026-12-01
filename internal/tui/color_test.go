package tui_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/tui"
)

var sgrSequence = regexp.MustCompile("\x1b\\[[0-9;]*m")

func withoutSGR(s string) string {
	return sgrSequence.ReplaceAllString(s, "")
}

func coloredDepths() []report.ColorDepth {
	return []report.ColorDepth{report.Color16, report.Color256, report.TrueColor}
}

func colorJobs() []events.ResolvedJob {
	return []events.ResolvedJob{
		{Name: "ship ✓", Stage: "build", When: "on_success", Included: true, Needs: []string{}, RuleDecision: events.RuleDecision{Kind: "default", Matched: true, Index: -1}},
		{Name: "hold", Stage: "build", When: "manual", Included: true, Needs: []string{}, RuleDecision: events.RuleDecision{Kind: "rules", Matched: true, Index: 0}},
		{Name: "later", Stage: "build", When: "delayed", Included: true, Needs: []string{}, RuleDecision: events.RuleDecision{Kind: "rules", Matched: true, Index: 1}},
		{Name: "shaky", Stage: "build", When: "on_success", Included: true, AllowFailure: true, Needs: []string{}, RuleDecision: events.RuleDecision{Kind: "default", Matched: true, Index: -1}},
		{Name: "gone", Stage: "build", When: "never", Included: false, Needs: []string{}, RuleDecision: events.RuleDecision{Kind: "rules", Matched: false, Index: -1}},
	}
}

func TestRenderMatrixColored(t *testing.T) {
	t.Parallel()

	cols := []tui.MatrixColumn{
		{Profile: "push", Resolved: &events.PipelineResolved{Created: true, Stages: []string{"build"}, Jobs: colorJobs()}},
		{Profile: "web", Resolved: &events.PipelineResolved{Created: true, Stages: []string{"build"}, Jobs: colorJobs()[:2]}},
	}

	for _, letters := range []bool{false, true} {
		plain := tui.RenderMatrix(cols, letters)
		if got := tui.RenderMatrixColored(cols, letters, report.NoColor); got != plain {
			t.Errorf("letters %t: NoColor differs from the uncoloured render (-plain +colored):\n%s", letters, cmp.Diff(plain, got))
		}
		if strings.Contains(plain, "\x1b[") {
			t.Errorf("letters %t: the uncoloured render holds an escape:\n%q", letters, plain)
		}
		if !strings.Contains(plain, "ship ✓") {
			t.Fatalf("letters %t: the glyph inside a job name is not in the render:\n%s", letters, plain)
		}
		for _, depth := range coloredDepths() {
			got := tui.RenderMatrixColored(cols, letters, depth)
			if diff := cmp.Diff(plain, withoutSGR(got)); diff != "" {
				t.Errorf("letters %t, depth %d: without SGR the table differs, widths moved (-plain +colored):\n%s", letters, depth, diff)
			}
			if again := tui.RenderMatrixColored(cols, letters, depth); again != got {
				t.Errorf("letters %t, depth %d: two renders differ", letters, depth)
			}
			if letters {
				continue
			}
			if !strings.Contains(got, "\x1b[") {
				t.Errorf("depth %d: glyph table holds no SGR:\n%s", depth, got)
			}
			if strings.Contains(got, "ship \x1b[") {
				t.Errorf("depth %d: the glyph inside a job name is painted: %q", depth, got)
			}
		}
	}
}

func TestRenderMatrixColoredPaintsTheGlyphsInPlace(t *testing.T) {
	t.Parallel()

	cols := []tui.MatrixColumn{{Profile: "push", Resolved: &events.PipelineResolved{Created: true, Jobs: colorJobs()[:1]}}}

	got := tui.RenderMatrixColored(cols, false, report.Color16)

	if !strings.Contains(got, "\x1b[32m✓\x1b[0m") {
		t.Errorf("a created job is not drawn as a green check mark:\n%q", got)
	}
}

func TestRenderMatrixColoredLetters(t *testing.T) {
	t.Parallel()

	cols := []tui.MatrixColumn{{Profile: "push", Resolved: &events.PipelineResolved{Created: true, Jobs: colorJobs()}}}

	for _, depth := range coloredDepths() {
		if got := tui.RenderMatrixColored(cols, true, depth); strings.Contains(got, "\x1b[") {
			t.Errorf("depth %d: letters carry an escape (ADR-0221):\n%q", depth, got)
		}
	}
}

func TestRenderDiffColored(t *testing.T) {
	t.Parallel()

	side := func(when string, included bool) events.ProfileSide {
		return events.ProfileSide{Present: true, Created: true, Included: included, When: when, RuleDecision: &events.RuleDecision{Kind: "rules", Matched: included, Index: 0}}
	}
	d := events.ProfileDiff{A: "push", B: "web", Rows: []events.ProfileDiffRow{
		{Name: "ship ✓", A: side("on_success", true), B: side("never", false)},
		{Name: "hold", A: side("manual", true), B: events.ProfileSide{Created: true}},
		{Name: "later", A: events.ProfileSide{Created: true}, B: side("delayed", true)},
	}}
	created := &events.PipelineResolved{Created: true}

	for _, letters := range []bool{false, true} {
		plain := tui.RenderDiff(d, created, created, letters)
		if got := tui.RenderDiffColored(d, created, created, letters, report.NoColor); got != plain {
			t.Errorf("letters %t: NoColor differs from the uncoloured render (-plain +colored):\n%s", letters, cmp.Diff(plain, got))
		}
		if !strings.Contains(plain, "ship ✓") {
			t.Fatalf("letters %t: the glyph inside a job name is not in the render:\n%s", letters, plain)
		}
		for _, depth := range coloredDepths() {
			got := tui.RenderDiffColored(d, created, created, letters, depth)
			if diff := cmp.Diff(plain, withoutSGR(got)); diff != "" {
				t.Errorf("letters %t, depth %d: without SGR the table differs, widths moved (-plain +colored):\n%s", letters, depth, diff)
			}
			if letters {
				if strings.Contains(got, "\x1b[") {
					t.Errorf("depth %d: letters carry an escape (ADR-0221):\n%q", depth, got)
				}

				continue
			}
			if !strings.Contains(got, "\x1b[") {
				t.Errorf("depth %d: glyph table holds no SGR:\n%s", depth, got)
			}
			if strings.Contains(got, "ship \x1b[") {
				t.Errorf("depth %d: the glyph inside a job name is painted: %q", depth, got)
			}
		}
	}
}

func TestRenderDiffColoredWithoutDifferences(t *testing.T) {
	t.Parallel()

	d := events.ProfileDiff{A: "main", B: "mr", Rows: []events.ProfileDiffRow{}}
	created := &events.PipelineResolved{Created: true}
	want := tui.RenderDiff(d, created, created, false)

	for _, depth := range []report.ColorDepth{report.NoColor, report.Color16, report.TrueColor} {
		if got := tui.RenderDiffColored(d, created, created, false, depth); got != want {
			t.Errorf("depth %d: RenderDiffColored = %q, want %q", depth, got, want)
		}
	}
}
