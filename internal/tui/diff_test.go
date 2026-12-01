package tui_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/tui"
)

func diffTable(head [2]string, rows [][3]string) string {
	lines := [][3]string{{"JOB", head[0], head[1]}}
	lines = append(lines, rows...)
	var widths [3]int
	for _, l := range lines {
		for i, c := range l {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	var b strings.Builder
	for _, l := range lines {
		var line strings.Builder
		for i, c := range l {
			if i > 0 {
				line.WriteString("  ")
			}
			line.WriteString(c + strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c)))
		}
		b.WriteString(strings.TrimRight(line.String(), " ") + "\n")
	}

	return b.String()
}

func decision(kind string, matched bool, index int) *events.RuleDecision {
	return &events.RuleDecision{Kind: kind, Matched: matched, Index: index}
}

func TestRenderDiffNamesWhatDecided(t *testing.T) {
	t.Parallel()

	absent := events.ProfileSide{Created: true}
	created := &events.PipelineResolved{Created: true}
	notCreated := &events.PipelineResolved{Created: false}

	tests := []struct {
		name     string
		why      string
		side     events.ProfileSide
		pipeline *events.PipelineResolved
		glyph    string
		letter   string
		legend   string
	}{
		{
			name:     "the first rule matched",
			why:      "ADR-0254 D3: rules #N counts from 1, as glci show",
			side:     events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", RuleDecision: decision("rules", true, 0)},
			pipeline: created,
			glyph:    "✓ rules #1",
			letter:   "OK rules #1",
			legend:   "✓ created   · not in this profile",
		},
		{
			name:     "the third rule matched",
			why:      "ADR-0254 D3: index 2 is rules #3",
			side:     events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", RuleDecision: decision("rules", true, 2)},
			pipeline: created,
			glyph:    "✓ rules #3",
			letter:   "OK rules #3",
			legend:   "✓ created   · not in this profile",
		},
		{
			name:     "no rule matched",
			why:      "ADR-0254 D3: rules without a matching rule",
			side:     events.ProfileSide{Present: true, Created: true, Included: false, When: "never", RuleDecision: decision("rules", false, -1)},
			pipeline: created,
			glyph:    "⊘ no rule matched",
			letter:   "EXCLUDED no rule matched",
			legend:   "⊘ excluded   · not in this profile",
		},
		{
			name:     "only/except excluded the job",
			why:      "ADR-0254 D3: only/except",
			side:     events.ProfileSide{Present: true, Created: true, Included: false, When: "never", RuleDecision: decision("only_except", false, -1)},
			pipeline: created,
			glyph:    "⊘ only/except",
			letter:   "EXCLUDED only/except",
			legend:   "⊘ excluded   · not in this profile",
		},
		{
			name:     "only/except kept the job",
			why:      "ADR-0254 D3: only/except names the mechanism whichever way it decided",
			side:     events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", RuleDecision: decision("only_except", true, -1)},
			pipeline: created,
			glyph:    "✓ only/except",
			letter:   "OK only/except",
			legend:   "✓ created   · not in this profile",
		},
		{
			name:     "neither rules nor only/except",
			why:      "ADR-0254 D3: default",
			side:     events.ProfileSide{Present: true, Created: true, Included: true, When: "always", RuleDecision: decision("default", true, -1)},
			pipeline: created,
			glyph:    "✓ always default",
			letter:   "OK always default",
			legend:   "✓ created   · not in this profile",
		},
		{
			name:     "manual with allow_failure",
			why:      "ADR-0254 D2: no allow_failure suffix under manual",
			side:     events.ProfileSide{Present: true, Created: true, Included: true, When: "manual", AllowFailure: true, RuleDecision: decision("rules", true, 1)},
			pipeline: created,
			glyph:    "⏸ manual rules #2",
			letter:   "MANUAL rules #2",
			legend:   "⏸ manual   · not in this profile",
		},
		{
			name:     "delayed with allow_failure",
			why:      "ADR-0254 D2: the suffix stays on every when but manual",
			side:     events.ProfileSide{Present: true, Created: true, Included: true, When: "delayed", AllowFailure: true, RuleDecision: decision("rules", true, 0)},
			pipeline: created,
			glyph:    "⏱ delayed ⚠ rules #1",
			letter:   "DELAYED WARN rules #1",
			legend:   "⏱ delayed   ⚠ allow_failure   · not in this profile",
		},
		{
			name:     "on_success with allow_failure",
			why:      "ADR-0254 D2: the suffix follows the state, the rule follows the suffix",
			side:     events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", AllowFailure: true, RuleDecision: decision("default", true, -1)},
			pipeline: created,
			glyph:    "✓ ⚠ default",
			letter:   "OK WARN default",
			legend:   "✓ created   ⚠ allow_failure   · not in this profile",
		},
		{
			name:     "workflow created no pipeline, the instance is absent",
			why:      "ADR-0254 D3: no pipeline outranks absence; pipeline_resolved.created false names workflow",
			side:     events.ProfileSide{Present: false, Created: false},
			pipeline: notCreated,
			glyph:    "⊘ workflow",
			letter:   "EXCLUDED workflow",
			legend:   "⊘ excluded   · not in this profile",
		},
		{
			name:     "workflow created no pipeline, the instance is present",
			why:      "ADR-0254 D3: the state of the job does not matter without a pipeline",
			side:     events.ProfileSide{Present: true, Created: false, Included: true, When: "on_success", RuleDecision: decision("rules", true, 0)},
			pipeline: notCreated,
			glyph:    "⊘ workflow",
			letter:   "EXCLUDED workflow",
			legend:   "⊘ excluded   · not in this profile",
		},
		{
			name:     "a pipeline of .pre and .post alone, the instance is present",
			why:      "ADR-0254 D3: created by workflow, not created by pipe.empty",
			side:     events.ProfileSide{Present: true, Created: false, Included: true, When: "on_success", RuleDecision: decision("default", true, -1)},
			pipeline: created,
			glyph:    "⊘ pipe.empty",
			letter:   "EXCLUDED pipe.empty",
			legend:   "⊘ excluded   · not in this profile",
		},
		{
			name:     "a pipeline of .pre and .post alone, the instance is absent",
			why:      "ADR-0254 D3: no pipeline outranks absence under pipe.empty too",
			side:     events.ProfileSide{Present: false, Created: false},
			pipeline: created,
			glyph:    "⊘ pipe.empty",
			letter:   "EXCLUDED pipe.empty",
			legend:   "⊘ excluded   · not in this profile",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			t.Logf("expected from ADR-0254 D3, not from an oracle: GitLab has no such table")
			d := events.ProfileDiff{A: "first", B: "second", Rows: []events.ProfileDiffRow{{Name: "job", A: tc.side, B: absent}}}

			wantGlyphs := diffTable([2]string{"first", "second"}, [][3]string{{"job", tc.glyph, "·"}}) + "\n" + tc.legend + "\n"
			if diff := cmp.Diff(wantGlyphs, tui.RenderDiff(d, tc.pipeline, created, false)); diff != "" {
				t.Errorf("why: %s\nglyphs (-want +got):\n%s", tc.why, diff)
			}

			wantLetters := diffTable([2]string{"first", "second"}, [][3]string{{"job", tc.letter, "-"}})
			if diff := cmp.Diff(wantLetters, tui.RenderDiff(d, tc.pipeline, created, true)); diff != "" {
				t.Errorf("why: %s\nletters, no legend (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRenderDiffTellsTheSidesApart(t *testing.T) {
	t.Parallel()

	d := events.ProfileDiff{A: "push", B: "web", Rows: []events.ProfileDiffRow{{
		Name: "build",
		A:    events.ProfileSide{Present: false, Created: false},
		B:    events.ProfileSide{Present: true, Created: false, Included: true, When: "on_success", RuleDecision: decision("default", true, -1)},
	}}}
	got := tui.RenderDiff(d, &events.PipelineResolved{Created: false}, &events.PipelineResolved{Created: true}, true)
	want := diffTable([2]string{"push", "web"}, [][3]string{{"build", "EXCLUDED workflow", "EXCLUDED pipe.empty"}})
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("each side reads its own pipeline for workflow or pipe.empty (-want +got):\n%s", diff)
	}
}

func TestRenderDiffWithoutDifferences(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		rows []events.ProfileDiffRow
	}{
		{name: "rows empty", rows: []events.ProfileDiffRow{}},
		{name: "rows nil", rows: nil},
	} {
		for _, letters := range []bool{false, true} {
			d := events.ProfileDiff{A: "main", B: "mr", Rows: tc.rows}
			got := tui.RenderDiff(d, &events.PipelineResolved{Created: true}, &events.PipelineResolved{Created: false}, letters)
			if want := "no differences between profiles \"main\" and \"mr\"\n"; got != want {
				t.Errorf("%s, letters %t: RenderDiff = %q, want %q (ADR-0254 D3)", tc.name, letters, got, want)
			}
		}
	}
}

func TestRenderDiffAlignsByRunesWithoutTrailingSpaces(t *testing.T) {
	t.Parallel()

	present := func(when string, af bool, d *events.RuleDecision) events.ProfileSide {
		return events.ProfileSide{Present: true, Created: true, Included: when != "never", When: when, AllowFailure: af, RuleDecision: d}
	}
	absent := events.ProfileSide{Created: true}
	d := events.ProfileDiff{A: "zürich-nightly", B: "mr", Rows: []events.ProfileDiffRow{
		{Name: "déploiement", A: present("delayed", true, decision("rules", true, 0)), B: present("never", false, decision("rules", false, -1))},
		{Name: "lint", A: absent, B: present("on_success", true, decision("rules", true, 3))},
		{Name: "test: [linux, amd64]", A: present("manual", false, decision("rules", true, 1)), B: absent},
	}}
	created := &events.PipelineResolved{Created: true}

	for _, letters := range []bool{false, true} {
		got := tui.RenderDiff(d, created, created, letters)
		if again := tui.RenderDiff(d, created, created, letters); again != got {
			t.Errorf("letters %t: two renders of one diff differ:\n%s\n%s", letters, got, again)
		}
		lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
		if len(lines) < 4 {
			t.Fatalf("letters %t: %d lines, want the header and three rows:\n%s", letters, len(lines), got)
		}
		table := lines[:4]
		for i, l := range lines {
			if strings.HasSuffix(l, " ") {
				t.Errorf("letters %t: line %d ends with a space: %q", letters, i+1, l)
			}
		}
		for col, title := range []string{"zürich-nightly", "mr"} {
			at := runeIndex(table[0], title)
			if at < 0 {
				t.Fatalf("letters %t: the header %q does not name %s", letters, table[0], title)
			}
			for i, l := range table[1:] {
				r := []rune(l)
				if at > len(r) || (at > 0 && (r[at-1] != ' ' || r[at-2] != ' ')) {
					t.Errorf("letters %t: row %d does not start column %d at rune %d after two spaces: %q", letters, i+1, col+2, at, l)
				}
				if at < len(r) && r[at] == ' ' {
					t.Errorf("letters %t: row %d has a blank at rune %d, where column %d starts: %q", letters, i+1, at, col+2, l)
				}
			}
		}
	}
}

func runeIndex(s, sub string) int {
	i := strings.Index(s, sub)
	if i < 0 {
		return -1
	}

	return utf8.RuneCountInString(s[:i])
}
