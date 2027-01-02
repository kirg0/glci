package tree_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

var (
	cursorSGR   = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	selectedRun = regexp.MustCompile(`\x1b\[1;7m([^\x1b]*)\x1b\[m`)
)

func selectedStyle() lipgloss.Style { return lipgloss.NewStyle().Bold(true).Reverse(true) }

func draw(r events.PipelineResolved, hidden []string, graph bool, width int, depth report.ColorDepth, job string, left int) tree.Diagram {
	return tree.Draw(r, hidden, graph, width, false, depth, tree.Cursor{Job: job, Style: selectedStyle(), Left: left})
}

func selectedRuns(text string) []string {
	var out []string
	for _, m := range selectedRun.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}

	return out
}

func kindsPipeline() events.PipelineResolved {
	job := func(name, stage string) events.ResolvedJob {
		return events.ResolvedJob{Name: name, Stage: stage, When: "on_success", Included: true, Needs: []string{}}
	}
	excluded := job("zzz-out", "build")
	excluded.Included, excluded.When = false, "never"
	bridge := job("zzz-bridge", "test")
	bridge.Bridge, bridge.Downstream = true, &events.Downstream{Summary: "zzz child"}

	return events.PipelineResolved{
		Created: true,
		Stages:  []string{"build", "test", "deploy"},
		Jobs: []events.ResolvedJob{
			excluded, job("zzz-compile", "build"),
			bridge, job("zzz-m: [a]", "test"), job("zzz-m: [b]", "test"),
			job("zzz-ship", "deploy"),
		},
	}
}

func TestDrawSelectsAnyDrawnJob(t *testing.T) {
	t.Parallel()

	r := kindsPipeline()
	hidden := []string{".zzz-base"}
	tests := []struct{ job, shown, why string }{
		{"zzz-out", "⊘ zzz-out", "an excluded job answers why it is not there"},
		{"zzz-compile", "○ zzz-compile", "an ordinary job"},
		{"zzz-bridge", "○ zzz-bridge", "a bridge job"},
		{"zzz-m: [a]", "○ zzz-m: [a]", "the first matrix instance"},
		{"zzz-m: [b]", "○ zzz-m: [b]", "every matrix instance is a job of its own"},
		{"zzz-ship", "○ zzz-ship", "the last column"},
	}
	for _, graph := range []bool{false, true} {
		for _, depth := range []report.ColorDepth{report.NoColor, report.TrueColor} {
			static := tree.RenderWithHidden(r, hidden, graph, 200, false, depth)
			for _, tt := range tests {
				d := draw(r, hidden, graph, 200, depth, tt.job, 0)
				if diff := cmp.Diff([]string{tt.shown}, selectedRuns(d.Text)); diff != "" {
					t.Errorf("why: ADR-0472 D4: %s, mark and name bold and reverse, no colour inside\ngraph=%v depth=%d (-want +got):\n%s", tt.why, graph, depth, diff)

					continue
				}
				if d.At < 0 || d.At >= len(d.Jobs) || d.Jobs[d.At].Name != tt.job {
					t.Errorf("why: At points at the selected job\ngraph=%v %s: At = %d of %v", graph, tt.job, d.At, d.Jobs)
				}
				if depth == report.NoColor {
					if diff := cmp.Diff(static, selectedRun.ReplaceAllString(d.Text, "$1")); diff != "" {
						t.Errorf("why: ADR-0472 D4: the selection adds inversion and nothing else\ngraph=%v %s (-static +drawn):\n%s", graph, tt.job, diff)
					}
				}
			}
		}
	}
}

func TestDrawSelectsTheFirstJobForANameItHasNot(t *testing.T) {
	t.Parallel()

	r := kindsPipeline()
	for _, name := range []string{"", "zzz-ghost", ".zzz-base"} {
		d := draw(r, []string{".zzz-base"}, false, 200, report.NoColor, name, 0)
		if diff := cmp.Diff([]string{"⊘ zzz-out"}, selectedRuns(d.Text)); diff != "" || d.At != 0 {
			t.Errorf("why: ADR-0472 D4/D6: the hidden row is never selected, an unknown name means the first job\ncursor %q: At = %d (-want +got):\n%s", name, d.At, diff)
		}
	}
}

func TestDrawWithAnEmptyCursorIsTheStaticTree(t *testing.T) {
	t.Parallel()

	for _, graph := range []bool{false, true} {
		for _, width := range []int{80, 200} {
			got := tree.Draw(kindsPipeline(), []string{".zzz-base"}, graph, width, false, report.NoColor, tree.Cursor{}).Text
			want := tree.RenderWithHidden(kindsPipeline(), []string{".zzz-base"}, graph, width, false, report.NoColor)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("why: ADR-0472 D4: the static tree is byte for byte what it was\ngraph=%v width=%d (-static +drawn):\n%s", graph, width, diff)
			}
		}
	}
}

func TestDrawPlacesTheJobsByColumnThenLine(t *testing.T) {
	t.Parallel()

	jobs := func(at ...[2]int) []tree.Job {
		names := []string{"zzz-out", "zzz-compile", "zzz-bridge", "zzz-m: [a]", "zzz-m: [b]", "zzz-ship"}
		out := make([]tree.Job, len(at))
		for i, p := range at {
			out[i] = tree.Job{Name: names[i], Column: p[0], Line: p[1]}
		}

		return out
	}
	tests := []struct {
		name  string
		width int
		want  []tree.Job
	}{
		{"columns side by side", 200, jobs([2]int{0, 1}, [2]int{0, 2}, [2]int{1, 1}, [2]int{1, 2}, [2]int{1, 3}, [2]int{2, 1})},
		{"the stack", 80, jobs([2]int{0, 1}, [2]int{0, 2}, [2]int{1, 6}, [2]int{1, 7}, [2]int{1, 8}, [2]int{2, 12})},
	}
	for _, tt := range tests {
		d := draw(kindsPipeline(), nil, false, tt.width, report.NoColor, "", 0)
		if diff := cmp.Diff(tt.want, d.Jobs); diff != "" {
			t.Errorf("why: ADR-0472 D5: the column is the stage, also in the stack\n%s (-want +got):\n%s", tt.name, diff)
		}
		lines := strings.Split(d.Text, "\n")
		for _, j := range d.Jobs {
			if j.Line >= len(lines) || !strings.Contains(lines[j.Line], j.Name) {
				t.Errorf("why: Line counts the lines of the text\n%s: %s is not on line %d:\n%s", tt.name, j.Name, j.Line, d.Text)
			}
		}
	}
}

func TestDrawOfNoJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		r    events.PipelineResolved
	}{
		{"not created", events.PipelineResolved{}},
		{"created without jobs", events.PipelineResolved{Created: true, Stages: []string{"build"}}},
	}
	for _, tt := range tests {
		for _, graph := range []bool{false, true} {
			d := draw(tt.r, []string{".zzz-base"}, graph, 200, report.NoColor, "zzz", 5)
			if d.At != -1 || len(d.Jobs) != 0 || len(selectedRuns(d.Text)) != 0 {
				t.Errorf("why: ADR-0472 D5: nothing to select\n%s graph=%v: At = %d, Jobs = %v, selected %q", tt.name, graph, d.At, d.Jobs, selectedRuns(d.Text))
			}
		}
	}
}

// wideChain is a needs graph wider than any test window: a chain of five jobs and a free one under its head
func wideChain(prefix string) (events.PipelineResolved, []string) {
	r := events.PipelineResolved{Created: true}
	var names []string
	for i := range 5 {
		name := prefix + string(rune('a'+i))
		j := events.ResolvedJob{Name: name, Stage: "s" + name, When: "on_success", Included: true, Needs: []string{}}
		if i > 0 {
			j.Needs = []string{names[i-1]}
		}
		r.Stages, r.Jobs, names = append(r.Stages, j.Stage), append(r.Jobs, j), append(names, name)
	}
	free := "zzz-free-and-much-longer-than-its-column-mates-" + prefix
	r.Jobs = append(r.Jobs, events.ResolvedJob{Name: free, Stage: r.Stages[0], When: "on_success", Included: true, Needs: []string{}})

	return r, append(names, free)
}

type span struct{ line, from, to int }

func spanOf(t *testing.T, lines []string, name string) span {
	t.Helper()

	node := "○ " + name
	for i, l := range lines {
		if at := strings.Index(l, node); at >= 0 {
			from := lipgloss.Width(l[:at])

			return span{line: i, from: from, to: from + lipgloss.Width(node)}
		}
	}
	t.Fatalf("setup: %q is not drawn:\n%s", name, strings.Join(lines, "\n"))

	return span{}
}

// cutAt is the graph with left cells gone: a node the edge crosses leaves blanks, so the rest of its row stays in place
func cutAt(line string, left int, spans []span, n int) string {
	var cells []string
	for _, r := range line {
		cells = append(cells, string(r))
		for range lipgloss.Width(string(r)) - 1 {
			cells = append(cells, "")
		}
	}
	for _, s := range spans {
		if s.line == n && s.from < left && left < s.to {
			for x := s.from; x < s.to; x++ {
				cells[x] = " "
			}
		}
	}

	return strings.TrimRight(strings.Join(cells[min(left, len(cells)):], ""), " ")
}

func TestDrawShiftsAWideGraphToTheSelectedJob(t *testing.T) {
	t.Parallel()

	const width = 45
	for _, prefix := range []string{"zzz-chain-link-number-", "zzz-构建-构建-构建-"} {
		t.Run(prefix, func(t *testing.T) {
			t.Parallel()

			r, names := wideChain(prefix)
			static := strings.Split(tree.RenderGraph(r, false), "\n")
			graphWidth := 0
			for _, l := range static {
				graphWidth = max(graphWidth, lipgloss.Width(l))
			}
			spans := make([]span, len(names))
			for i, n := range names {
				spans[i] = spanOf(t, static, n)
			}
			if graphWidth < 3*width {
				t.Fatalf("setup: the graph is %d cells, the window %d", graphWidth, width)
			}
			blanked := false
			for i, name := range names[:5] {
				s := spans[i]
				for _, given := range []int{0, s.from, 10_000} {
					d := draw(r, nil, true, width, report.NoColor, name, given)
					want := min(s.from, max(min(given, graphWidth-width), s.to-width, 0))
					if d.Left != want {
						t.Errorf("why: ADR-0472 D5: the graph moves no further than it takes to show the selected job\n%s, Left %d given: Left = %d, want %d", name, given, d.Left, want)

						continue
					}
					got := strings.Split(d.Text, "\n")
					if diff := cmp.Diff([]string{"○ " + name}, selectedRuns(d.Text)); diff != "" {
						t.Errorf("why: the selected job is drawn whole\n%s, Left %d (-want +got):\n%s", name, d.Left, diff)
					}
					wantLines := make([]string, len(static))
					for n, l := range static {
						wantLines[n] = cutAt(l, d.Left, spans, n)
					}
					for n := range got {
						got[n] = cursorSGR.ReplaceAllString(got[n], "")
					}
					if diff := cmp.Diff(wantLines, got); diff != "" {
						t.Errorf("why: ADR-0472 D5: cut by cells, a node under the left edge becomes blanks and nothing else moves\n%s, Left %d (-want +got):\n%s", name, d.Left, diff)
					}
					blanked = blanked || slices.ContainsFunc(spans, func(x span) bool { return x.from < d.Left && d.Left < x.to })
				}
			}
			if !blanked {
				t.Fatal("setup: no shift of this test crosses a node")
			}
		})
	}
}
