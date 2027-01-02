package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
)

func cellOf(t *testing.T, line, sub string) int {
	t.Helper()
	i := strings.Index(line, sub)
	if i < 0 {
		t.Fatalf("line %q lacks %q", line, sub)
	}

	return lipgloss.Width(line[:i])
}

func TestProfileTablesAlignDoubleCellRunes(t *testing.T) {
	t.Parallel()

	job := func(name, when string) events.ResolvedJob {
		return events.ResolvedJob{Name: name, Stage: "zzz", When: when, Included: when != "never", Needs: []string{}}
	}
	a := events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{job("构建-ok", "manual"), job("🚀-ship", "manual"), job("zzz-plain", "manual")}}
	b := events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{job("构建-ok", "delayed"), job("🚀-ship", "delayed"), job("zzz-plain", "delayed")}}

	sides := func(when string) events.ProfileSide {
		return events.ProfileSide{Present: true, Created: true, Included: true, When: when}
	}
	diff := events.ProfileDiff{A: "夜间", B: "zzz-b"}
	for _, j := range a.Jobs {
		diff.Rows = append(diff.Rows, events.ProfileDiffRow{Name: j.Name, A: sides("manual"), B: sides("delayed")})
	}

	tables := []struct {
		name string
		text func(letters bool) string
	}{
		{"matrix", func(letters bool) string {
			return RenderMatrix([]MatrixColumn{{Profile: "夜间", Resolved: &a}, {Profile: "zzz-b", Resolved: &b}}, letters)
		}},
		{"diff", func(letters bool) string { return RenderDiff(diff, &a, &b, letters) }},
	}
	for _, tt := range tables {
		for _, letters := range []bool{false, true} {
			lines := strings.Split(tt.text(letters), "\n")
			if len(lines) < 4 {
				t.Fatalf("%s, letters %t: %d lines, want the header and three rows:\n%s", tt.name, letters, len(lines), tt.text(letters))
			}
			first, second := cellOf(t, lines[0], "夜间"), cellOf(t, lines[0], "zzz-b")
			for _, line := range lines[1:4] {
				if got := cellOf(t, strings.ToLower(line), "manual"); letters && got != first || !letters && got != first+2 {
					t.Errorf("%s, letters %t: the first profile starts at cell %d, its mark in %q at %d", tt.name, letters, first, line, got)
				}
				if got := cellOf(t, strings.ToLower(line), "delayed"); letters && got != second || !letters && got != second+2 {
					t.Errorf("%s, letters %t: the second profile starts at cell %d, its mark in %q at %d", tt.name, letters, second, line, got)
				}
			}
		}
	}
}

func TestInputChoiceHintsAlignUnderDoubleCellLabels(t *testing.T) {
	t.Parallel()

	fix := choiceFixOf(choiceField, "zzz failure")
	fix.Choices = []events.FixChoice{
		{Value: "zz_cjk", Label: "构建 menu", Hint: "zzz-hint-one"},
		{Value: "zz_ascii", Label: "Zzz longer menu", Hint: "zzz-hint-two"},
	}
	var at []int
	for _, line := range strings.Split(choiceForm(t, false, choiceEvent("zzz.c1", fix)).View(100, 40), "\n") {
		if strings.Contains(line, "zzz-hint-") {
			at = append(at, cellOf(t, line, "zzz-hint-"))
		}
	}
	if len(at) != 2 || at[0] != at[1] {
		t.Errorf("hints start at cells %v, want two equal columns", at)
	}
}
