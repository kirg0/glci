package tree_test

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

var (
	sgrPainted = regexp.MustCompile("\x1b\\[[0-9;]*m([^\x1b]*)\x1b\\[0m")
	sgrAny     = regexp.MustCompile("\x1b\\[[0-9;]*m")
)

func graphJob(name, stage, when string, included bool, needs ...string) events.ResolvedJob {
	return events.ResolvedJob{Name: name, Stage: stage, When: when, Included: included, Needs: needs}
}

func graphPipeline(stages []string, jobs ...events.ResolvedJob) events.PipelineResolved {
	return events.PipelineResolved{Created: true, Stages: stages, Jobs: jobs}
}

func graphExample() events.PipelineResolved {
	return graphPipeline([]string{"build", "test", "deploy"},
		graphJob("compile", "build", "on_success", true),
		graphJob("docs", "build", "on_success", true),
		graphJob("lint", "build", "on_success", true),
		graphJob("unit", "test", "on_success", true, "compile"),
		graphJob("e2e", "test", "on_success", true, "compile"),
		graphJob("prod", "deploy", "manual", true, "unit", "e2e"),
		graphJob("staging", "deploy", "on_success", false, "docs"),
	)
}

func graphCrossing() events.PipelineResolved {
	return graphPipeline([]string{"a", "b", "c"},
		graphJob("a1", "a", "on_success", true),
		graphJob("a2", "a", "on_success", true),
		graphJob("a3", "a", "on_success", true),
		graphJob("m", "b", "on_success", true, "a1", "a3"),
		graphJob("z", "c", "on_success", true, "a2"),
	)
}

func graphJunction() events.PipelineResolved {
	return graphPipeline([]string{"a", "b"},
		graphJob("u", "a", "on_success", true),
		graphJob("s", "a", "on_success", true),
		graphJob("w", "a", "on_success", true),
		graphJob("x", "a", "on_success", true),
		graphJob("t1", "b", "on_success", true, "u", "s", "w"),
		graphJob("t2", "b", "on_success", true, "s", "x"),
	)
}

func graphFixtures() map[string]events.PipelineResolved {
	return map[string]events.PipelineResolved{
		"example":  graphExample(),
		"crossing": graphCrossing(),
		"junction": graphJunction(),
	}
}

func TestRenderGraph(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		why     string
		r       events.PipelineResolved
		letters bool
		want    string
	}{
		{
			name: "example glyphs",
			why:  "SPEC 8.2: chain on the source row, joined fan-in, long edge under the middle column",
			r:    graphExample(),
			want: "" +
				"○ compile ─┬─▶ ○ unit ─┐\n" +
				"           │           ├─▶ ⏸ prod\n" +
				"           └─▶ ○ e2e ──┘\n" +
				"○ docs ──────────────────▶ ⊘ staging\n" +
				"○ lint\n",
		},
		{
			name:    "example letters",
			why:     "SPEC 8.5: same geometry with ASCII joints and marks",
			r:       graphExample(),
			letters: true,
			want: "" +
				"WAIT     compile -+-> WAIT     unit -+\n" +
				"                  |                  +-> MANUAL   prod\n" +
				"                  +-> WAIT     e2e --+\n" +
				"WAIT     docs -------------------------> EXCLUDED staging\n" +
				"WAIT     lint\n",
		},
		{
			name: "chain over an empty stage",
			why:  "stage b holds no job, so its column does not exist and a and c are neighbours",
			r: graphPipeline([]string{"a", "b", "c"},
				graphJob("x", "a", "on_success", true),
				graphJob("z", "c", "on_success", true, "x"),
				graphJob("y", "a", "on_success", true),
			),
			want: "" +
				"○ x ─▶ ○ z\n" +
				"○ y\n",
		},
		{
			name: "needs inside a stage shift the column",
			why:  "col(j) = max(stageCol, 1 + col(need)): r sits in stage b but q already holds column 1",
			r: graphPipeline([]string{"a", "b"},
				graphJob("p", "a", "on_success", true),
				graphJob("q", "a", "on_success", true, "p"),
				graphJob("r", "b", "on_success", true, "q"),
			),
			want: "○ p ─▶ ○ q ─▶ ○ r\n",
		},
		{
			name: "unknown, duplicate and self needs",
			why:  "only distinct needs naming another job of the pipeline are edges",
			r: graphPipeline([]string{"a", "b"},
				graphJob("p", "a", "on_success", true),
				graphJob("q", "b", "on_success", true, "p", "p", "q", "ghost"),
			),
			want: "○ p ─▶ ○ q\n",
		},
		{
			name: "needs naming only unknown jobs",
			why:  "an edge to nothing leaves the job a plain node",
			r: graphPipeline([]string{"a"},
				graphJob("p", "a", "on_success", true, "ghost"),
			),
			want: "○ p\n",
		},
		{
			name: "cycle",
			why:  "col(src) >= col(dst) is not drawn: q needs p is the only edge that points right",
			r: graphPipeline([]string{"a", "b"},
				graphJob("p", "a", "on_success", true, "q"),
				graphJob("q", "b", "on_success", true, "p"),
			),
			want: "○ p ─▶ ○ q\n",
		},
		{
			name: "foreign stage goes after the declared ones",
			why:  "a stage absent from r.Stages gets the next column",
			r: graphPipeline([]string{"a"},
				graphJob("p", "a", "on_success", true),
				graphJob("f", "foreign", "on_success", true, "p"),
			),
			want: "○ p ─▶ ○ f\n",
		},
		{
			name: "horizontal of a chain breaks at a foreign lane",
			why:  "a crossing is a vertical bar, never a junction",
			r:    graphCrossing(),
			want: "" +
				"○ a1 ─┐\n" +
				"      ├─▶ ○ m\n" +
				"○ a2 ─│────────▶ ○ z\n" +
				"○ a3 ─┘\n",
		},
		{
			name:    "crossing letters",
			why:     "ASCII crossing is a bar too",
			r:       graphCrossing(),
			letters: true,
			want: "" +
				"WAIT     a1 -+\n" +
				"             +-> WAIT     m\n" +
				"WAIT     a2 -|---------------> WAIT     z\n" +
				"WAIT     a3 -+\n",
		},
		{
			name: "cross junction",
			why:  "a lane through the source row that also meets it on both sides is a junction",
			r:    graphJunction(),
			want: "" +
				"○ u ─┐\n" +
				"     ├───▶ ○ t1\n" +
				"○ s ─┼─┐\n" +
				"     │ ├─▶ ○ t2\n" +
				"○ w ─┘ │\n" +
				"○ x ───┘\n",
		},
		{
			name:    "cross junction letters",
			why:     "every fork is a plus",
			r:       graphJunction(),
			letters: true,
			want: "" +
				"WAIT     u -+\n" +
				"            +---> WAIT     t1\n" +
				"WAIT     s -+-+\n" +
				"            | +-> WAIT     t2\n" +
				"WAIT     w -+ |\n" +
				"WAIT     x ---+\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tree.RenderGraph(tc.r, tc.letters)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("%s (-want +got):\n%s", tc.why, diff)
			}
			if again := tree.RenderGraph(tc.r, tc.letters); again != got {
				t.Errorf("two renders differ:\n%s\n%s", got, again)
			}
		})
	}
}

func TestRenderGraphEmpty(t *testing.T) {
	t.Parallel()

	job := graphJob("p", "a", "on_success", true)
	cases := []struct {
		name string
		r    events.PipelineResolved
	}{
		{"not created", events.PipelineResolved{Created: false, Stages: []string{"a"}, Jobs: []events.ResolvedJob{job}}},
		{"no jobs", events.PipelineResolved{Created: true, Stages: []string{"a"}}},
		{"zero value", events.PipelineResolved{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, letters := range []bool{false, true} {
				if got := tree.RenderGraph(tc.r, letters); got != "" {
					t.Errorf("letters %t: want an empty render, got %q", letters, got)
				}
				if got := tree.RenderGraphColored(tc.r, letters, report.TrueColor); got != "" {
					t.Errorf("letters %t: want an empty coloured render, got %q", letters, got)
				}
			}
		})
	}
}

func TestRenderGraphLettersAreASCII(t *testing.T) {
	t.Parallel()

	for name, r := range graphFixtures() {
		glyphs := tree.RenderGraph(r, false)
		if len(glyphs) == utf8.RuneCountInString(glyphs) {
			t.Fatalf("%s: the glyph render is pure ASCII, so the check below proves nothing:\n%s", name, glyphs)
		}
		for _, depth := range []report.ColorDepth{report.NoColor, report.TrueColor} {
			got := tree.RenderGraphColored(r, true, depth)
			for i := range len(got) {
				if got[i] >= 0x80 {
					t.Errorf("%s, depth %d: byte %#x at %d is outside ASCII:\n%s", name, depth, got[i], i, got)

					break
				}
			}
			if strings.Contains(got, "\x1b[") {
				t.Errorf("%s, depth %d: letters carry an escape (ADR-0221):\n%q", name, depth, got)
			}
		}
	}
}

func TestRenderGraphShape(t *testing.T) {
	t.Parallel()

	for name, r := range graphFixtures() {
		for _, letters := range []bool{false, true} {
			got := tree.RenderGraph(r, letters)
			if !strings.HasSuffix(got, "\n") {
				t.Errorf("%s, letters %t: no final newline: %q", name, letters, got)
			}
			for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
				if line == "" || line != strings.TrimRight(line, " ") {
					t.Errorf("%s, letters %t: blank line or trailing space: %q", name, letters, line)
				}
			}
			if strings.Count(got, "\n") > len(r.Jobs) {
				t.Errorf("%s, letters %t: more rows than nodes:\n%s", name, letters, got)
			}
		}
	}
}

func TestRenderGraphColored(t *testing.T) {
	t.Parallel()

	r := graphExample()
	r.Jobs = append(r.Jobs, graphJob("real ✓", "build", "delayed", true))

	for _, letters := range []bool{false, true} {
		plain := tree.RenderGraph(r, letters)
		if !letters && !strings.Contains(plain, "real ✓") {
			t.Fatalf("the glyph inside a job name is not in the render:\n%s", plain)
		}
		if got := tree.RenderGraphColored(r, letters, report.NoColor); got != plain {
			t.Errorf("letters %t: NoColor differs from the plain render (-plain +colored):\n%s", letters, cmp.Diff(plain, got))
		}
		for _, depth := range []report.ColorDepth{report.Color16, report.Color256, report.TrueColor} {
			got := tree.RenderGraphColored(r, letters, depth)
			if diff := cmp.Diff(plain, sgrAny.ReplaceAllString(got, "")); diff != "" {
				t.Errorf("letters %t, depth %d: without SGR the render differs, widths moved (-plain +colored):\n%s", letters, depth, diff)
			}
			if again := tree.RenderGraphColored(r, letters, depth); again != got {
				t.Errorf("letters %t, depth %d: two renders differ", letters, depth)
			}
			if letters {
				continue
			}
			var marks []string
			for _, m := range sgrPainted.FindAllStringSubmatch(got, -1) {
				marks = append(marks, m[1])
			}
			want := []string{"○", "○", "⏸", "○", "○", "⊘", "○", "⏱"}
			if diff := cmp.Diff(want, marks); diff != "" {
				t.Errorf("depth %d: SGR must wrap exactly the marks, one per node in reading order (-want +got):\n%s", depth, diff)
			}
			if rest := sgrPainted.ReplaceAllString(got, ""); strings.Contains(rest, "\x1b") {
				t.Errorf("depth %d: an escape sits outside a painted mark: %q", depth, got)
			}
		}
	}
}

func TestRenderGraphSurvivesCycles(t *testing.T) {
	t.Parallel()

	cases := map[string]events.PipelineResolved{
		"three-cycle": graphPipeline([]string{"a", "b", "c"},
			graphJob("p", "a", "on_success", true, "r"),
			graphJob("q", "b", "on_success", true, "p"),
			graphJob("r", "c", "on_success", true, "q"),
		),
		"two-cycle with a tail": graphPipeline([]string{"a", "b"},
			graphJob("p", "a", "on_success", true, "q"),
			graphJob("q", "a", "on_success", true, "p"),
			graphJob("t", "b", "on_success", true, "q"),
		),
		"self only": graphPipeline([]string{"a"},
			graphJob("p", "a", "on_success", true, "p"),
		),
	}

	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tree.RenderGraph(r, false)
			for _, j := range r.Jobs {
				if !strings.Contains(got, j.Name) {
					t.Errorf("job %q is lost from the render:\n%s", j.Name, got)
				}
			}
			if again := tree.RenderGraph(r, false); again != got {
				t.Errorf("two renders differ:\n%s\n%s", got, again)
			}
		})
	}
}
