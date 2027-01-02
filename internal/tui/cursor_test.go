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
)

var selectedRow = regexp.MustCompile(`\x1b\[1;7m[^ \x1b]+ +([^\x1b]*)\x1b\[m`)

// selectedName is the one job the view draws in reverse; "" when none and a list when several
func selectedName(s screen, width, height int) string {
	var out []string
	for _, m := range selectedRow.FindAllStringSubmatch(s.View(width, height), -1) {
		out = append(out, m[1])
	}

	return strings.Join(out, ",")
}

func cursorJob(name, stage string, needs ...string) events.ResolvedJob {
	return events.ResolvedJob{Name: name, Stage: stage, When: "on_success", Included: true, Needs: append([]string{}, needs...)}
}

func cursorPipeline() events.PipelineResolved {
	return events.PipelineResolved{
		Created: true,
		Stages:  []string{"build", "test", "deploy"},
		Jobs: []events.ResolvedJob{
			cursorJob("zzz-b1", "build"), cursorJob("zzz-b2", "build"),
			cursorJob("zzz-t1", "test", "zzz-b1"), cursorJob("zzz-t2", "test", "zzz-b2"), cursorJob("zzz-t3", "test"), cursorJob("zzz-t4", "test"),
			cursorJob("zzz-d1", "deploy", "zzz-t2"),
		},
	}
}

func cursorScreen(t *testing.T, graph bool, width, body int, evs ...events.Event) screen {
	t.Helper()
	var s screen = newTreeScreen(graph, report.Symbols, report.NoColor)
	s = sized(t, s, width, body)
	s, _ = feed(t, s, evs...)

	return s
}

func TestTreeScreenMovesTheSelection(t *testing.T) {
	t.Parallel()

	type step struct {
		key  tea.Msg
		want string
	}
	walk := func(keys tea.Msg, names ...string) []step {
		var out []step
		for _, n := range names {
			out = append(out, step{keys, "zzz-" + n})
		}

		return out
	}
	tests := []struct {
		name  string
		why   string
		graph bool
		width int
		steps []step
	}{
		{
			name: "down walks every column and stops at the last", width: 120, why: "from the edge of a column into the next",
			steps: walk(keyDown, "b2", "t1", "t2", "t3", "t4", "d1", "d1"),
		},
		{
			name: "up walks back and stops at the first", width: 120, why: "the reverse of down",
			steps: append(walk(keyDown, "b2", "t1", "t2", "t3", "t4", "d1"), walk(keyUp, "t4", "t3", "t2", "t1", "b2", "b1", "b1")...),
		},
		{
			name: "right and left go to the neighbouring column", width: 120, why: "the job nearest in height; no column past the edges",
			steps: slices.Concat(walk(keyLeft, "b1"), walk(keyRight, "t1", "d1", "d1"), walk(keyLeft, "t1", "b1")),
		},
		{
			name: "from the middle of a column", width: 120, why: "the nearest line of the neighbour",
			steps: slices.Concat(walk(keyDown, "b2", "t1", "t2", "t3"), walk(keyLeft, "b2"), walk(keyRight, "t2"), walk(keyDown, "t3", "t4"), walk(keyRight, "d1")),
		},
		{
			name: "h and l", width: 120, why: "SPEC §8.4",
			steps: slices.Concat(walk(keyL, "t1"), walk(keyH, "b1")),
		},
		{
			name: "the stack", width: 80, why: "the column is the stage though the bands stand one under another",
			steps: slices.Concat(walk(keyRight, "t1", "d1", "d1"), walk(keyLeft, "t4", "b2", "b2"), walk(keyDown, "t1")),
		},
		{
			name: "the graph", graph: true, width: 120, why: "the column is the column of the needs graph",
			steps: slices.Concat(walk(keyDown, "b2", "t1", "t2", "t3", "t4", "d1", "d1"), walk(keyLeft, "t2", "b2"), walk(keyRight, "t2", "d1"), walk(keyUp, "t4")),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := cursorScreen(t, tt.graph, tt.width, 100, treeEvent(cursorPipeline()))
			if got := selectedName(s, tt.width, 100); got != "zzz-b1" {
				t.Fatalf("why: ADR-0472 D6: the first job is selected\nselected %q", got)
			}
			for i, st := range tt.steps {
				s, _ = drive(t, s, st.key)
				if got := selectedName(s, tt.width, 100); got != st.want {
					t.Fatalf("why: ADR-0472 D5: %s\nstep %d: selected %q, want %q\n%s", tt.why, i+1, got, st.want, s.View(tt.width, 100))
				}
			}
		})
	}
}

func TestTreeScreenScrollsToTheBlocksBelowTheLastJob(t *testing.T) {
	t.Parallel()

	const body = 4
	s := cursorScreen(t, false, 120, body, errorEvent("inc.skipped", "zzz-skipped-note"), treeEvent(treeTall(10)))
	s, _ = drive(t, s, repeat(keyDown, 9)...)
	if got := s.View(120, body); strings.Contains(got, "zzz-skipped-note") {
		t.Fatalf("control: the note is on the screen before scrolling past the last job:\n%s", got)
	}
	s, _ = drive(t, s, repeat(keyDown, 10)...)
	lines := linesOf(s.View(120, body))
	if got := lines[len(lines)-1]; got != "  zzz-skipped-note" {
		t.Errorf("why: ADR-0472 D5: down on the last job scrolls to the end of the blocks under the tree\nlast line = %q", got)
	}
	s, _ = drive(t, s, keyUp)
	if got := selectedName(s, 120, body); got != "zzz-job-08" {
		t.Errorf("why: ADR-0472 D5: up selects again and the window follows\nselected and visible %q, want zzz-job-08", got)
	}
}

func TestTreeScreenWithoutJobsScrollsAndOpensNothing(t *testing.T) {
	t.Parallel()

	empty := events.PipelineResolved{Created: true, Stages: []string{"build"}}
	evs := []events.Event{treeEvent(empty)}
	for _, name := range []string{".zzz-0", ".zzz-1", ".zzz-2", ".zzz-3"} {
		evs = append(evs, reHidden(name))
	}
	s := cursorScreen(t, false, 120, 3, evs...)
	top := func() string { return linesOf(s.View(120, 3))[0] }
	first := top()
	s, _ = drive(t, s, keyDown)
	if top() == first {
		t.Errorf("why: ADR-0472 D5: without jobs down scrolls\nthe window did not move:\n%s", s.View(120, 3))
	}
	s, _ = drive(t, s, keyUp, keyUp)
	if top() != first {
		t.Errorf("why: ADR-0472 D5: without jobs up scrolls back and stops\nfirst line = %q, want %q", top(), first)
	}
	if got := selectedName(s, 120, 100); got != "" {
		t.Errorf("why: ADR-0472 D4: a hidden job is never selected\nselected %q", got)
	}
}

func TestTreeScreenJobKeysNeedJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		evs  []events.Event
		on   bool
	}{
		{"before the pipeline", "ADR-0472 D8", nil, false},
		{"not created", "ADR-0472 D8: no tree", []events.Event{treeEvent(events.PipelineResolved{})}, false},
		{"no jobs", "ADR-0472 D8", []events.Event{treeEvent(events.PipelineResolved{Created: true})}, false},
		{"jobs", "control", []events.Event{treeEvent(cursorPipeline())}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := cursorScreen(t, false, 120, 20, tt.evs...)
			enabled := map[string]bool{}
			for _, b := range s.Keys() {
				enabled[b.Keys()[0]] = b.Enabled()
			}
			want := map[string]bool{"up": true, "down": true, "left": tt.on, "right": tt.on, "enter": tt.on, "v": true}
			if diff := cmp.Diff(want, enabled); diff != "" {
				t.Errorf("why: %s\nenabled keys (-want +got):\n%s", tt.why, diff)
			}
			_, cmds := drive(t, s, keyEnter)
			if opened := cmds[0] != nil; opened != tt.on {
				t.Errorf("why: %s: a disabled enter is silent\nenter gave a command = %v, want %v", tt.why, opened, tt.on)
			}
		})
	}
}

func TestTreeScreenEnterOpensTheJobScreenOnConfig(t *testing.T) {
	t.Parallel()

	a := newApp(Options{Start: ScreenTree, Style: report.Symbols})
	a = psDeliver(t, a, tea.WindowSizeMsg{Width: 120, Height: 40})
	for _, ev := range []events.Event{reRun("check"), treeEvent(cursorPipeline())} {
		a = psDeliver(t, a, eventMsg{ev})
	}
	a = psDeliver(t, a, eventMsg{jdEvent(func(name string) []events.JobShown { return []events.JobShown{jdShown(name)} })})
	a = psDeliver(t, a, keyDown)
	a = psDeliver(t, a, tea.KeyPressMsg{Code: tea.KeyTab})
	a = psDeliver(t, a, keyRight)
	a = psDeliver(t, a, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	a, cmd := send(t, a, keyEnter)
	a, _ = send(t, a, drain(t, cmd))

	if a.active != ScreenJob {
		t.Fatalf("why: ADR-0472 D8: enter on Tree opens the Job screen\nactive = %d", a.active)
	}
	job := a.screens[ScreenJob]
	if got := jobTabOf(t, job); got != tabConfig {
		t.Errorf("why: ADR-0472 D8: on Config, whatever tab was open\ntab = %d", got)
	}
	if got, want := jobHeader(job), "zzz-b2  stage: zzz-stage  status: created  instance 1/1"; got != want {
		t.Errorf("why: the selected job is opened\nheader = %q, want %q", got, want)
	}
}

func TestTreeScreenKeepsTheSelectionByName(t *testing.T) {
	t.Parallel()

	without := cursorPipeline()
	without.Jobs = without.Jobs[:3]
	other := cursorPipeline()
	other.Profile = "zzz-b"
	short := without
	short.Profile = "zzz-c"
	first := cursorPipeline()
	first.Profile = "zzz-a"

	s := cursorScreen(t, false, 120, 40, treeEvent(other), treeEvent(short), treeEvent(first))
	s, _ = drive(t, s, repeat(keyDown, 4)...)
	check := func(why, want string, width int) {
		t.Helper()
		if got := selectedName(s, width, 40); got != want {
			t.Errorf("why: ADR-0472 D6: %s\nselected %q, want %q", why, got, want)
		}
	}
	check("setup", "zzz-t3", 120)
	s, _ = drive(t, s, keyV)
	check("v keeps the job", "zzz-t3", 120)
	s = sized(t, s, 80, 40)
	check("a resize keeps the job", "zzz-t3", 80)
	s = sized(t, s, 120, 40)
	s, _ = drive(t, s, profileSelectedMsg{name: "zzz-b"})
	check("another profile that has the job keeps it", "zzz-t3", 120)
	s, _ = drive(t, s, profileSelectedMsg{name: "zzz-c"})
	check("a profile without the job selects the first", "zzz-b1", 120)
}

func TestTreeScreenRerunDropsThePipelineAndKeepsTheName(t *testing.T) {
	t.Parallel()

	s := cursorScreen(t, false, 120, 40, treeEvent(cursorPipeline()), reHidden(".zzz-base"))
	s, _ = drive(t, s, repeat(keyDown, 4)...)
	s, _ = drive(t, s, rerunMsg{})
	if diff := cmp.Diff([]string{"waiting for the pipeline"}, linesOf(s.View(120, 40))); diff != "" {
		t.Errorf("why: ADR-0472 D7: the old pipeline is gone\n(-want +got):\n%s", diff)
	}
	s, _ = feed(t, s, cpEvent(events.TypePipelineFinished, events.PipelineFinished{Status: "failed"}))
	if diff := cmp.Diff([]string{reNothing}, linesOf(s.View(120, 40))); diff != "" {
		t.Errorf("why: ADR-0472 D7: a rerun that resolves nothing does not draw the pipeline before\n(-want +got):\n%s", diff)
	}
	s, _ = drive(t, s, rerunMsg{})
	s, _ = feed(t, s, treeEvent(cursorPipeline()))
	if got := selectedName(s, 120, 40); got != "zzz-t3" {
		t.Errorf("why: ADR-0472 D7: the choice stays across a rerun\nselected %q, want zzz-t3", got)
	}
	if got := s.View(120, 40); strings.Contains(got, ".zzz-base") {
		t.Errorf("why: ADR-0472 D7: the hidden jobs of the run before are gone\n%s", got)
	}
}

func TestTreeScreenFollowsTheSelectionSidewaysInAWideGraph(t *testing.T) {
	t.Parallel()

	const width, body = 100, 40
	for _, prefix := range []string{"zzz-chain-link-number-", "zzz-构建-构建-构建-构建-"} {
		t.Run(prefix, func(t *testing.T) {
			t.Parallel()

			r := events.PipelineResolved{Created: true}
			var names []string
			for i := range 8 {
				name := fmt.Sprintf("%s%d", prefix, i)
				var needs []string
				if i > 0 {
					needs = []string{names[i-1]}
				}
				r.Stages = append(r.Stages, "s"+name)
				r.Jobs, names = append(r.Jobs, cursorJob(name, "s"+name, needs...)), append(names, name)
			}
			s := cursorScreen(t, true, width, body, treeEvent(r))
			walk := slices.Clone(names)
			for i := len(names) - 2; i >= 0; i-- {
				walk = append(walk, names[i])
			}
			for i, want := range walk {
				if i > 0 {
					key := keyRight
					if i >= len(names) {
						key = keyLeft
					}
					s, _ = drive(t, s, key)
				}
				if got := selectedName(s, width, body); got != want {
					t.Fatalf("why: ADR-0472 D5: the screen moves sideways to the selected job\nstep %d: selected and whole %q, want %q\n%s", i, got, want, s.View(width, body))
				}
				for _, l := range linesOf(s.View(width, body)) {
					if got := lipgloss.Width(l); got > width {
						t.Errorf("why: SPEC §8.2: no row is wider than the screen\nstep %d: %d cells: %q", i, got, l)
					}
				}
			}
		})
	}
}
