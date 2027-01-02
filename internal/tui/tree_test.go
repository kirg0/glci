package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

var keyV = tea.KeyPressMsg{Code: 'v', Text: "v"}

func treeEvent(r events.PipelineResolved) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypePipelineResolved, TS: fixedTS, Data: r}
}

func treePipeline() events.PipelineResolved {
	return events.PipelineResolved{
		Created: true,
		Stages:  []string{"build", "test", "deploy"},
		Jobs: []events.ResolvedJob{
			{Name: "zzz-compile", Stage: "build", When: "on_success", Included: true, Needs: []string{}},
			{Name: "zzz-unit", Stage: "test", When: "on_success", Included: true, Needs: []string{"zzz-compile"}},
			{Name: "zzz-lint", Stage: "test", When: "on_success", Included: true, Needs: []string{}},
			{Name: "zzz-ship", Stage: "deploy", When: "manual", Included: true, Needs: []string{"zzz-unit"}},
		},
	}
}

func treeOther() events.PipelineResolved {
	return events.PipelineResolved{
		Created: true,
		Stages:  []string{"only"},
		Jobs:    []events.ResolvedJob{{Name: "zzz-solo", Stage: "only", When: "on_success", Included: true, Needs: []string{}}},
	}
}

func treeTall(n int) events.PipelineResolved {
	r := events.PipelineResolved{Created: true, Stages: []string{"build"}}
	for i := range n {
		r.Jobs = append(r.Jobs, events.ResolvedJob{Name: fmt.Sprintf("zzz-job-%02d", i), Stage: "build", When: "on_success", Included: true, Needs: []string{}})
	}

	return r
}

func treeRef(r events.PipelineResolved, graph bool, width int, style report.Style, depth report.ColorDepth) []string {
	letters := style == report.Letters
	var out string
	if graph {
		out = tree.RenderGraphColored(r, letters, depth)
	} else {
		out = tree.RenderStagesColored(r, nil, width, letters, depth)
	}

	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(r.Jobs) == 0 {
		return lines
	}

	return treeSelected(lines, r.Jobs[0].Name, depth)
}

// treeSelected turns the static drawing into the screen's: the mark and the name of one job bold and reverse, no colour of the mark
func treeSelected(lines []string, name string, depth report.ColorDepth) []string {
	job := regexp.MustCompile(`(?:\x1b\[[0-9;]*m)*([^ |│\x1b]+)(?:\x1b\[[0-9;]*m)* +` + regexp.QuoteMeta(name) + `( |\||│|─|$)`)
	out := slices.Clone(lines)
	for i, l := range out {
		m := job.FindStringSubmatchIndex(l)
		if m == nil {
			continue
		}
		mark := l[m[2]:m[3]]
		from := m[2]
		if depth != report.NoColor {
			from = strings.Index(l, report.Paint(mark, depth)+" "+name)
		}
		// The letter marks are padded to one width, the padding is part of the row
		shown := sgrSequence.ReplaceAllString(l[from:m[4]], "")
		out[i] = l[:from] + lipgloss.NewStyle().Bold(true).Reverse(true).Render(shown) + l[m[4]:]

		break
	}

	return out
}

func treeWidest(lines []string) int {
	widest := 0
	for _, l := range lines {
		widest = max(widest, lipgloss.Width(l))
	}

	return widest
}

func treeFed(t *testing.T, graph bool, style report.Style, depth report.ColorDepth, r events.PipelineResolved) screen {
	t.Helper()
	var s screen = newTreeScreen(graph, style, depth)
	s, _ = feed(t, s, treeEvent(r))

	return s
}

func TestTreeScreenStartingView(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	for _, graph := range []bool{false, true} {
		t.Run(fmt.Sprintf("graph=%v", graph), func(t *testing.T) {
			t.Parallel()
			s := treeFed(t, graph, report.Symbols, report.NoColor, r)

			want := treeRef(r, graph, 200, report.Symbols, report.NoColor)
			other := treeRef(r, !graph, 200, report.Symbols, report.NoColor)
			if slices.Equal(want, other) {
				t.Fatal("setup: both views draw the same text, the test cannot tell them apart")
			}
			if diff := cmp.Diff(want, linesOf(s.View(200, 100))); diff != "" {
				t.Errorf("why: ADR-0281, SPEC §8.2: the start view comes from the constructor flag\nlines (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTreeScreenToggleKey(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	stages := treeRef(r, false, 200, report.Symbols, report.NoColor)
	graph := treeRef(r, true, 200, report.Symbols, report.NoColor)
	if slices.Equal(stages, graph) {
		t.Fatal("setup: both views draw the same text")
	}
	for _, start := range []bool{false, true} {
		t.Run(fmt.Sprintf("start graph=%v", start), func(t *testing.T) {
			t.Parallel()
			s := treeFed(t, start, report.Symbols, report.NoColor, r)

			first, second := graph, stages
			if !start {
				first, second = stages, graph
			}
			steps := []struct {
				name string
				want []string
			}{
				{"before", first},
				{"after v", second},
				{"after v v", first},
			}
			for i, st := range steps {
				if i > 0 {
					s, _ = drive(t, s, keyV)
				}
				if diff := cmp.Diff(st.want, linesOf(s.View(200, 100))); diff != "" {
					t.Errorf("why: SPEC §8.4: v switches the view and back\n%s (-want +got):\n%s", st.name, diff)
				}
			}
		})
	}
}

func TestTreeScreenStagesStackBelowOneHundredColumns(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	s := treeFed(t, false, report.Symbols, report.NoColor, r)

	narrow := treeRef(r, false, 80, report.Symbols, report.NoColor)
	wide := treeRef(r, false, 120, report.Symbols, report.NoColor)
	if slices.Equal(narrow, wide) {
		t.Fatal("setup: 80 and 120 columns draw the same stages")
	}
	if got := treeWidest(narrow); got > 80 {
		t.Fatalf("setup: the 80-column drawing is %d cells wide, the cut would mask the layout", got)
	}
	if got := treeWidest(wide); got > 120 {
		t.Fatalf("setup: the 120-column drawing is %d cells wide, the cut would mask the layout", got)
	}
	for _, c := range []struct {
		width int
		want  []string
	}{{80, narrow}, {120, wide}} {
		if diff := cmp.Diff(c.want, linesOf(s.View(c.width, 100))); diff != "" {
			t.Errorf("why: ADR-0281: stages stack below 100 columns\nwidth %d (-want +got):\n%s", c.width, diff)
		}
	}
}

func TestTreeScreenGraphStacksBelowOneHundredColumns(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	s := treeFed(t, true, report.Symbols, report.NoColor, r)

	graph := treeRef(r, true, tree.NarrowWidth, report.Symbols, report.NoColor)
	if got := treeWidest(graph); got > tree.NarrowWidth {
		t.Fatalf("setup: the graph is %d cells wide, the cut would mask the layout", got)
	}
	for _, c := range []struct {
		width int
		want  []string
	}{
		{80, treeRef(r, false, 80, report.Symbols, report.NoColor)},
		{tree.NarrowWidth - 1, treeRef(r, false, tree.NarrowWidth-1, report.Symbols, report.NoColor)},
		{tree.NarrowWidth, graph},
		{200, graph},
	} {
		if c.width < tree.NarrowWidth && slices.Equal(c.want, graph) {
			t.Fatalf("setup: the stack at %d columns draws the same text as the graph", c.width)
		}
		if diff := cmp.Diff(c.want, linesOf(s.View(c.width, 100))); diff != "" {
			t.Errorf("why: SPEC §8.2: below 100 columns the view is the stack even in graph mode\nwidth %d (-want +got):\n%s", c.width, diff)
		}
	}
}

func TestTreeScreenResizeRelaysTheView(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	graph := treeRef(r, true, 120, report.Symbols, report.NoColor)
	stack := treeRef(r, false, 80, report.Symbols, report.NoColor)
	s := treeFed(t, true, report.Symbols, report.NoColor, r)

	for _, width := range []int{120, 80, 120, 80} {
		s = sized(t, s, width, 100)
		want := graph
		if width < tree.NarrowWidth {
			want = stack
		}
		if diff := cmp.Diff(want, linesOf(s.View(width, 100))); diff != "" {
			t.Errorf("why: SPEC §8.2: the view follows the window across 100 columns both ways\nwidth %d (-want +got):\n%s", width, diff)
		}
	}
}

func TestTreeScreenResizeScroll(t *testing.T) {
	t.Parallel()
	const body, down, up = 4, 6, 2
	r := treeTall(20)
	graph := treeSelected(treeRef(r, true, 120, report.Symbols, report.NoColor), "zzz-job-04", report.NoColor)
	stack := treeSelected(treeRef(treeTall(20), false, 80, report.Symbols, report.NoColor), "zzz-job-04", report.NoColor)
	graph[0], stack[1] = strings.NewReplacer("\x1b[1;7m", "", "\x1b[m", "").Replace(graph[0]), strings.NewReplacer("\x1b[1;7m", "", "\x1b[m", "").Replace(stack[1])
	for _, c := range []struct {
		name     string
		from, to int
		want     []string
	}{
		{"graph to stack scrolls to the selected job", 120, 80, stack[2 : 2+body]},
		{"within the graph keeps the place", 120, 110, graph[3 : 3+body]},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var s screen = newTreeScreen(true, report.Symbols, report.NoColor)
			s = sized(t, s, c.from, body)
			s, _ = feed(t, s, treeEvent(r))
			s, _ = drive(t, s, repeat(keyDown, down)...)
			s, _ = drive(t, s, repeat(keyUp, up)...)
			s = sized(t, s, c.to, body)
			if diff := cmp.Diff(c.want, linesOf(s.View(c.to, body))); diff != "" {
				t.Errorf("why: ADR-0472 D5/D6: a resize that swaps the view follows the selected job, one that keeps it keeps the place\n(-want +got):\n%s", diff)
			}
		})
	}
}

func TestTreeScreenToggleBelowOneHundredColumns(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	stack := treeRef(r, false, 80, report.Symbols, report.NoColor)
	stages := treeRef(r, false, 120, report.Symbols, report.NoColor)
	graph := treeRef(r, true, 120, report.Symbols, report.NoColor)
	s := treeFed(t, false, report.Symbols, report.NoColor, r)

	steps := []struct {
		name  string
		v     bool
		width int
		want  []string
	}{
		{"v at 80", true, 80, stack},
		{"widen to 120", false, 120, graph},
		{"narrow to 80", false, 80, stack},
		{"v at 80 again", true, 80, stack},
		{"widen to 120 again", false, 120, stages},
	}
	for _, st := range steps {
		s = sized(t, s, st.width, 100)
		if st.v {
			s, _ = drive(t, s, keyV)
		}
		if diff := cmp.Diff(st.want, linesOf(s.View(st.width, 100))); diff != "" {
			t.Errorf("why: v below 100 columns flips the choice shown once the window is wide again\n%s (-want +got):\n%s", st.name, diff)
		}
	}
}

func TestTreeScreenLastPipelineWins(t *testing.T) {
	t.Parallel()
	first, second := treeTall(30), treeOther()

	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s = sized(t, s, 120, 5)
	s, _ = feed(t, s, treeEvent(first))
	s, _ = drive(t, s, repeat(keyDown, 7)...)
	if s.View(120, 5) == strings.Join(treeRef(first, false, 120, report.Symbols, report.NoColor)[:5], "\n") {
		t.Fatal("control: the first pipeline did not scroll")
	}
	s, _ = feed(t, s, treeEvent(second))

	want := treeRef(second, false, 120, report.Symbols, report.NoColor)
	if diff := cmp.Diff(want, linesOf(s.View(120, 5))); diff != "" {
		t.Errorf("why: the screen draws the newest PipelineResolved and starts at its top (ADR-0281)\nlines (-want +got):\n%s", diff)
	}
}

func TestTreeScreenMessages(t *testing.T) {
	t.Parallel()
	pipeline := treePipeline()
	for _, graph := range []bool{false, true} {
		t.Run(fmt.Sprintf("graph=%v", graph), func(t *testing.T) {
			t.Parallel()
			waiting := newTreeScreen(graph, report.Symbols, report.NoColor)
			if got := waiting.View(80, 20); !strings.Contains(got, "waiting for the pipeline") {
				t.Errorf("why: ADR-0281: before the event the screen says it waits\nView = %q", got)
			}

			var s screen = waiting
			s, _ = feed(t, s, treeEvent(events.PipelineResolved{Created: false}))
			got := s.View(80, 20)
			if !strings.Contains(got, "the pipeline was not created") {
				t.Errorf("why: ADR-0281: created=false is stated, not drawn\nView = %q", got)
			}
			if strings.Contains(got, "waiting for the pipeline") {
				t.Errorf("a pipeline that was not created is not a wait\nView = %q", got)
			}

			s, _ = feed(t, s, treeEvent(pipeline))
			if got := s.View(80, 20); strings.Contains(got, "was not created") || strings.Contains(got, "waiting for") {
				t.Errorf("control: a created pipeline replaces the message\nView = %q", got)
			}
		})
	}
}

func TestTreeScreenIgnoresOtherEvents(t *testing.T) {
	t.Parallel()
	evs := scenario()
	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s, _ = feed(t, s, evs...)
	if got := s.View(80, 20); !strings.Contains(got, "waiting for the pipeline") {
		t.Errorf("why: only PipelineResolved feeds the tree\nView = %q", got)
	}
}

func TestTreeScreenScrollKeys(t *testing.T) {
	t.Parallel()
	const body = 5
	r := treeTall(20)
	plain := strings.Split(strings.TrimSuffix(tree.RenderStagesColored(r, nil, 120, false, report.NoColor), "\n"), "\n")
	if len(plain) != 22 {
		t.Fatalf("setup: %d lines, want the title, 20 jobs and the bottom edge", len(plain))
	}
	steps := []struct {
		name     string
		msgs     []tea.Msg
		job, top int
		why      string
	}{
		{"start", nil, 0, 0, "the first job is selected"},
		{"up on the first", []tea.Msg{keyUp}, 0, 0, "nothing above the first line"},
		{"down", []tea.Msg{keyDown}, 1, 0, "the next job is on screen already"},
		{"j", []tea.Msg{keyJ}, 2, 0, "j is down"},
		{"k", []tea.Msg{keyK}, 1, 0, "k is up"},
		{"follow down", repeat(keyDown, 4), 5, 2, "the window follows the selected job"},
		{"to the last", repeat(keyDown, 14), 19, 16, "the selected job sits on the last row"},
		{"past the last", []tea.Msg{keyJ}, 19, 17, "past the last job the key scrolls by a line"},
		{"at the end", repeat(keyDown, 5), 19, 17, "the scroll is clamped at lines minus height"},
		{"up from the end", []tea.Msg{keyUp}, 18, 17, "the selected job is on screen, the window stays"},
		{"to the first", repeat(keyUp, 18), 0, 1, "the window follows the selected job up"},
		{"past the first", []tea.Msg{keyK}, 0, 0, "past the first job the key scrolls to the start"},
	}
	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s = sized(t, s, 120, body)
	s, _ = feed(t, s, treeEvent(r))
	for _, st := range steps {
		s, _ = drive(t, s, st.msgs...)
		want := treeSelected(plain, fmt.Sprintf("zzz-job-%02d", st.job), report.NoColor)[st.top : st.top+body]
		if diff := cmp.Diff(want, linesOf(s.View(120, body))); diff != "" {
			t.Errorf("why: ADR-0472 D5: %s\n%s: view (-want +got):\n%s", st.why, st.name, diff)
		}
	}
}

func TestTreeScreenToggleScrollsToTheSelectedJob(t *testing.T) {
	t.Parallel()
	const body = 4
	r := treeTall(20)
	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s = sized(t, s, 120, body)
	s, _ = feed(t, s, treeEvent(r))
	s, _ = drive(t, s, repeat(keyDown, 6)...)
	s, _ = drive(t, s, keyV)

	plain := strings.Split(strings.TrimSuffix(tree.RenderGraphColored(r, false, report.NoColor), "\n"), "\n")
	want := treeSelected(plain, "zzz-job-06", report.NoColor)[3 : 3+body]
	if diff := cmp.Diff(want, linesOf(s.View(120, body))); diff != "" {
		t.Errorf("why: ADR-0472 D6: v keeps the selected job and scrolls to it\nview (-want +got):\n%s", diff)
	}
}

func TestTreeScreenHeightFromWindowSize(t *testing.T) {
	t.Parallel()
	r := treeTall(20)
	all := treeRef(r, false, 120, report.Symbols, report.NoColor)
	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s, _ = feed(t, s, treeEvent(r))

	for _, body := range []int{3, 7} {
		s = sized(t, s, 120, body)
		got := linesOf(s.View(120, body))
		if diff := cmp.Diff(all[:body], got); diff != "" {
			t.Errorf("why: the view is never taller than the window\nbody %d (-want +got):\n%s", body, diff)
		}
	}
}

var sgrSequence = regexp.MustCompile(`\x1b\[[0-9;:]*[A-Za-z]`)

func TestTreeScreenLinesFitTheWidth(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	for _, l := range looks {
		for _, graph := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s graph=%v", l.name, graph), func(t *testing.T) {
				t.Parallel()
				s := treeFed(t, graph, l.style, l.depth, r)

				wide := linesOf(s.View(200, 100))
				widest := treeWidest(wide)
				if widest <= 8 {
					t.Fatalf("setup: the widest line is %d cells, the cut at 8 proves nothing", widest)
				}
				if l.depth != report.NoColor && !slices.ContainsFunc(wide, func(x string) bool { return strings.Contains(x, "\x1b[") }) {
					t.Fatalf("control: depth %d must paint the tree: %q", l.depth, wide)
				}
				for _, width := range []int{1, 2, 3, 5, 8, 12, 20, 30, widest - 1, widest} {
					for i, line := range linesOf(s.View(width, 100)) {
						if got := lipgloss.Width(line); got > width {
							t.Errorf("why: SPEC §8.2: no row is wider than the screen\nwidth %d: line %d is %d cells: %q", width, i, got, line)
						}
						if got, whole := strings.Count(line, "\x1b["), len(sgrSequence.FindAllString(line, -1)); got != whole {
							t.Errorf("why: a cut must not tear an SGR sequence\nwidth %d: line %d has %d escapes, %d complete: %q", width, i, got, whole, line)
						}
					}
				}
			})
		}
	}
}

func TestTreeScreenLookPassesToTheRenderer(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	for _, l := range looks {
		for _, graph := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s graph=%v", l.name, graph), func(t *testing.T) {
				t.Parallel()
				s := treeFed(t, graph, l.style, l.depth, r)
				want := treeRef(r, graph, 200, l.style, l.depth)
				if diff := cmp.Diff(want, linesOf(s.View(200, 100))); diff != "" {
					t.Errorf("why: ADR-0282 D6: Tree is coloured as --output pretty is\nlines (-want +got):\n%s", diff)
				}
			})
		}
	}
	symbols := treeRef(r, false, 200, report.Symbols, report.NoColor)
	letters := treeRef(r, false, 200, report.Letters, report.NoColor)
	if slices.Equal(symbols, letters) {
		t.Error("control: Letters and Symbols draw the same text, the table above proves nothing")
	}
}

func TestTreeScreenKeys(t *testing.T) {
	t.Parallel()
	s := newTreeScreen(false, report.Symbols, report.NoColor)
	if got := s.Title(); got != "Tree" {
		t.Errorf("Title = %q, want %q", got, "Tree")
	}
	var got []string
	for _, b := range s.Keys() {
		got = append(got, b.Keys()...)
	}
	slices.Sort(got)
	if diff := cmp.Diff([]string{"down", "enter", "h", "j", "k", "l", "left", "right", "up", "v"}, got); diff != "" {
		t.Errorf("why: SPEC §8.4: arrows and hjkl move between jobs, enter opens one, v toggles the view\nkeys (-want +got):\n%s", diff)
	}
	if _, ok := any(s).(capturer); ok {
		t.Error("why: Tree has no text field, so q and tab stay global (SPEC §8.4)\nthe screen implements capturer")
	}
	a := newApp(Options{})
	if dup := duplicateKeys(a.globalKeys(), s.Keys()); len(dup) != 0 {
		t.Errorf("why: SPEC §8.4 gives no key two meanings\nkeys bound twice: %v", dup)
	}
}

func TestTreeScreenInsideTheApp(t *testing.T) {
	t.Parallel()
	r := treePipeline()
	stages := treeRef(r, false, 120, report.Symbols, report.NoColor)
	graph := treeRef(r, true, 120, report.Symbols, report.NoColor)
	if slices.Equal(stages, graph) {
		t.Fatal("setup: both views draw the same text")
	}
	for _, start := range []bool{true, false} {
		t.Run(fmt.Sprintf("start graph=%v", start), func(t *testing.T) {
			t.Parallel()
			a := newApp(Options{TreeGraph: start})
			a, _ = send(t, a, tea.WindowSizeMsg{Width: 120, Height: 40})
			a, _ = send(t, a, eventMsg{treeEvent(r)})

			a, _ = send(t, a, keyV)
			a, _ = send(t, a, tea.KeyPressMsg{Code: tea.KeyTab})
			a, _ = send(t, a, tea.KeyPressMsg{Code: tea.KeyTab})
			if a.active != ScreenTree {
				t.Fatalf("setup: two tabs from Checks reach screen %d, want Tree (%d)", a.active, ScreenTree)
			}
			if got := a.screens[ScreenTree].Title(); got != "Tree" {
				t.Fatalf("setup: screen %d is %q, want Tree", ScreenTree, got)
			}

			first, second := graph, stages
			if !start {
				first, second = stages, graph
			}
			view := func() []string { return linesOf(a.screens[ScreenTree].View(120, 38)) }
			if diff := cmp.Diff(first, view()); diff != "" {
				t.Errorf("why: v is not forwarded to an inactive screen, so Options.TreeGraph still decides\nview (-want +got):\n%s", diff)
			}
			a, _ = send(t, a, keyV)
			if diff := cmp.Diff(second, view()); diff != "" {
				t.Errorf("why: SPEC §8.4: v reaches the Tree screen through the app\nview (-want +got):\n%s", diff)
			}
		})
	}
}
