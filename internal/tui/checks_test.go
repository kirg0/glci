package tui

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

var (
	keyUp   = tea.KeyPressMsg{Code: tea.KeyUp}
	keyDown = tea.KeyPressMsg{Code: tea.KeyDown}
	keyK    = tea.KeyPressMsg{Code: 'k', Text: "k"}
	keyJ    = tea.KeyPressMsg{Code: 'j', Text: "j"}
)

var dotFrames = []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"}

var fixedTS = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func planned() events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeChecksPlanned, TS: fixedTS, Data: events.ChecksPlanned{}}
}

func finished() events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeChecksFinished, TS: fixedTS, Data: events.ChecksFinished{}}
}

func resolved() events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypePipelineResolved, TS: fixedTS, Data: events.PipelineResolved{
		Created: true,
		Jobs:    []events.ResolvedJob{{Name: "zzz-job", Stage: "zzz-stage", When: "on_success", Included: true}},
	}}
}

func result(group, id, status, severity string) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeCheckResult, TS: fixedTS, Data: events.CheckResult{
		ID: id, Group: group, Severity: severity, Status: status, Detail: "zzz detail of " + id,
	}}
}

func scenario() []events.Event {
	return []events.Event{
		planned(),
		result("A", "zzz.a1", "pass", "block"),
		result("A", "zzz.a2", "fail", "block"),
		result("B", "zzz.b1", "fail", "warn"),
		result("C", "zzz.c1", "skip", "block"),
		result("D", "zzz.d1", "needs_input", "block"),
		result("E", "zzz.e1", "pass", "block"),
		finished(),
	}
}

func numbered(n int) []events.Event {
	out := []events.Event{planned()}
	for i := range n {
		out = append(out, result("A", fmt.Sprintf("zzz.n%02d", i), "pass", "block"))
	}

	return out
}

func refLines(style report.Style, depth report.ColorDepth, evs ...events.Event) []string {
	var buf bytes.Buffer
	p := report.NewPretty(&buf, &buf, style, depth)
	for _, ev := range evs {
		if _, hidden := ev.Data.(events.PipelineResolved); hidden {
			continue
		}
		p.Emit(ev)
	}
	text := strings.TrimSuffix(buf.String(), "\n")
	if text == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

func drive(t *testing.T, s screen, msgs ...tea.Msg) (screen, []tea.Cmd) {
	t.Helper()
	var cmds []tea.Cmd
	for _, m := range msgs {
		var cmd tea.Cmd
		s, cmd = s.Update(m)
		cmds = append(cmds, cmd)
	}

	return s, cmds
}

func feed(t *testing.T, s screen, evs ...events.Event) (screen, []tea.Cmd) {
	t.Helper()
	msgs := make([]tea.Msg, len(evs))
	for i, ev := range evs {
		msgs[i] = eventMsg{ev}
	}

	return drive(t, s, msgs...)
}

func sized(t *testing.T, s screen, width, body int) screen {
	t.Helper()
	s, _ = drive(t, s, tea.WindowSizeMsg{Width: width, Height: body + 2})

	return s
}

func tickOf(t *testing.T, cmd tea.Cmd) spinner.TickMsg {
	t.Helper()
	for _, m := range collect(cmd, 2*time.Second) {
		if tick, ok := m.(spinner.TickMsg); ok {
			return tick
		}
	}
	t.Fatal("the command produced no spinner tick")

	return spinner.TickMsg{}
}

func frameOf(line string) string {
	for _, f := range dotFrames {
		if strings.HasPrefix(line, f) {
			return f
		}
	}

	return ""
}

func cursorOn(lines []string, at int) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		mark := "  "
		if i == at {
			mark = "> "
		}
		out[i] = mark + l
	}

	return out
}

func atEnd(lines []string) []string { return cursorOn(lines, len(lines)-1) }

func linesOf(view string) []string {
	if view == "" {
		return nil
	}

	return strings.Split(view, "\n")
}

type look struct {
	name  string
	style report.Style
	depth report.ColorDepth
}

var looks = []look{
	{"symbols", report.Symbols, report.NoColor},
	{"symbols 256 colours", report.Symbols, report.Color256},
	{"symbols true colour", report.Symbols, report.TrueColor},
	{"letters", report.Letters, report.NoColor},
}

func TestChecksScreenLinesAreTheReportLines(t *testing.T) {
	t.Parallel()
	for _, l := range looks {
		t.Run(l.name, func(t *testing.T) {
			t.Parallel()
			evs := append([]events.Event{resolved()}, scenario()...)
			var s screen = newChecksScreen(l.style, l.depth, false)
			s = sized(t, s, 200, 100)
			s, _ = feed(t, s, evs...)

			want := refLines(l.style, l.depth, evs...)
			if len(want) == 0 {
				t.Fatal("why: the reference run printed nothing, so equal lines prove nothing")
			}
			if diff := cmp.Diff(atEnd(want), linesOf(s.View(200, 100))); diff != "" {
				t.Errorf("why: ADR-0282 D6: the screen shows the lines report prints on the same events\nlines (-report +screen):\n%s", diff)
			}
		})
	}
}

func TestChecksScreenGroupsInArrivalOrder(t *testing.T) {
	t.Parallel()
	table := []struct {
		name   string
		groups []string
		titles []string
	}{
		{"ascending", []string{"A", "B", "C"}, []string{"Environment", "Configuration", "Connections"}},
		{"as they came", []string{"C", "A", "D"}, []string{"Connections", "Environment", "Data"}},
		{"runnable first", []string{"E", "B"}, []string{"Runnable", "Configuration"}},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			evs := []events.Event{planned()}
			for i, g := range c.groups {
				evs = append(evs, result(g, fmt.Sprintf("zzz.g%d", i), "pass", "block"))
			}
			evs = append(evs, finished())
			var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
			s = sized(t, s, 120, 50)
			s, _ = feed(t, s, evs...)
			view := s.View(120, 50)

			pos := make([]int, len(c.titles))
			for i, title := range c.titles {
				pos[i] = strings.Index(view, title)
				if pos[i] < 0 {
					t.Fatalf("why: SPEC §5.2 names the group %s %q\nview lacks the heading: %q", c.groups[i], title, view)
				}
			}
			if !slices.IsSorted(pos) {
				t.Errorf("why: ADR-0282 D4: groups stay in the order they arrive\nheading offsets of %v = %v, want ascending", c.titles, pos)
			}
		})
	}
}

func TestChecksScreenHidesPipelineResolved(t *testing.T) {
	t.Parallel()
	var with screen = newChecksScreen(report.Symbols, report.NoColor, false)
	var without screen = newChecksScreen(report.Symbols, report.NoColor, false)
	with, _ = feed(t, with, append([]events.Event{resolved()}, scenario()...)...)
	without, _ = feed(t, without, scenario()...)

	got := with.View(200, 100)
	for _, marker := range []string{"zzz-job", "zzz-stage", "on_success"} {
		if strings.Contains(got, marker) {
			t.Errorf("why: ADR-0282 D6: pipeline_resolved is not given to the screen\nview shows %q: %q", marker, got)
		}
	}
	if diff := cmp.Diff(without.View(200, 100), got); diff != "" {
		t.Errorf("why: a hidden event leaves no trace\nview (-without +with):\n%s", diff)
	}

	var buf bytes.Buffer
	report.NewPretty(&buf, &buf, report.Symbols, report.NoColor).Emit(resolved())
	if !strings.Contains(buf.String(), "zzz-job") {
		t.Errorf("why: control, the marker is real: report lists the job for pipeline_resolved\noutput = %q", buf.String())
	}
}

func checkStarted(group, id string) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeCheckStarted, TS: fixedTS, Data: events.CheckStarted{ID: id, Group: group}}
}

func TestChecksScreenSpinnerLifecycle(t *testing.T) {
	t.Parallel()
	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 100, 20)

	steps := []struct {
		name      string
		ev        events.Event
		spinning  bool
		titleHas  string
		titleLack []string
		tick      bool
		why       string
	}{
		{name: "nothing yet", ev: resolved(), spinning: false, why: "ADR-0282 D4: no spinner before checks_planned"},
		{name: "checks_planned", ev: planned(), spinning: true, titleLack: []string{"Environment", "Configuration"}, tick: true, why: "ADR-0282 D4: the spinner starts on checks_planned, with no check named yet"},
		{name: "started A", ev: checkStarted("A", "zzz.a1"), spinning: true, titleHas: "Environment: zzz.a1", why: "the spinner names the check the run waits for"},
		{name: "result A", ev: result("A", "zzz.a1", "pass", "block"), spinning: true, titleLack: []string{"Environment", "zzz"}, why: "between checks the finished one is not named"},
		{name: "started B", ev: checkStarted("B", "zzz.b1"), spinning: true, titleHas: "Configuration: zzz.b1", why: "the name follows check_started"},
		{name: "started C", ev: checkStarted("C", "zzz.c1"), spinning: true, titleHas: "Connections: zzz.c1", why: "a later check_started replaces the name"},
		{name: "result C", ev: result("C", "zzz.c1", "skip", "block"), spinning: true, titleLack: []string{"Connections", "zzz"}, why: "a skipped check ends the wait as well"},
		{name: "checks_finished", ev: finished(), spinning: false, why: "ADR-0282 D4: the spinner goes out on checks_finished"},
	}
	for _, st := range steps {
		var cmds []tea.Cmd
		s, cmds = feed(t, s, st.ev)
		view := s.View(100, 20)
		lines := linesOf(view)
		last := ""
		if len(lines) > 0 {
			last = lines[len(lines)-1]
		}
		if got := frameOf(last) != ""; got != st.spinning {
			t.Errorf("why: %s\nstep %q: spinner on the last line = %v, want %v; last line %q", st.why, st.name, got, st.spinning, last)
		}
		if st.titleHas != "" && !strings.HasSuffix(last, st.titleHas) {
			t.Errorf("why: %s\nstep %q: last line = %q, want it to end with %q", st.why, st.name, last, st.titleHas)
		}
		for _, lack := range st.titleLack {
			if strings.Contains(last, lack) {
				t.Errorf("why: %s\nstep %q: last line = %q, want no %q", st.why, st.name, last, lack)
			}
		}
		if st.tick {
			if len(collect(cmds[0], 2*time.Second)) == 0 {
				t.Errorf("why: %s\nstep %q: the event armed no tick", st.why, st.name)
			}
		} else if cmds[0] != nil {
			t.Errorf("why: only checks_planned arms the tick chain\nstep %q returned a command", st.name)
		}
	}
}

func TestChecksScreenTickChain(t *testing.T) {
	t.Parallel()
	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 100, 20)
	s, cmds := feed(t, s, planned())
	first := tickOf(t, cmds[0])
	before := frameOf(linesOf(s.View(100, 20))[0])
	if before == "" {
		t.Fatalf("no spinner frame after checks_planned: %q", s.View(100, 20))
	}

	s, next := drive(t, s, first)
	if next[0] == nil {
		t.Fatal("why: ADR-0278 D3: a tick re-arms the chain while the run goes\nthe tick returned no command")
	}
	after := frameOf(linesOf(s.View(100, 20))[0])
	if after == "" || after == before {
		t.Errorf("why: a tick moves the frame\nframe before %q, after %q", before, after)
	}

	second := tickOf(t, next[0])
	s, armed := drive(t, s, second)
	if armed[0] == nil {
		t.Fatal("why: the chain goes on while the run goes\nthe second tick returned no command")
	}
	moved := frameOf(linesOf(s.View(100, 20))[0])

	s, stale := drive(t, s, second)
	if stale[0] != nil {
		t.Error("why: a stale tick must not start a second chain\nthe repeated tick returned a command")
	}
	if got := frameOf(linesOf(s.View(100, 20))[0]); got != moved {
		t.Errorf("why: a stale tick leaves the frame alone\nframe = %q, want %q", got, moved)
	}

	live := tickOf(t, armed[0])
	s, _ = feed(t, s, finished())
	_, ended := drive(t, s, live)
	if ended[0] != nil {
		t.Error("why: ADR-0282 D4: after checks_finished a tick is not re-armed\nthe tick returned a command")
	}
}

func TestChecksScreenSpinnerRestartsOnNextRun(t *testing.T) {
	t.Parallel()
	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 100, 20)
	s, _ = feed(t, s, planned(), finished())
	s, cmds := feed(t, s, planned())

	if cmds[0] == nil {
		t.Fatal("why: a second checks_planned (fixtures run one after another) starts the spinner again\nno command returned")
	}
	lines := linesOf(s.View(100, 20))
	if frameOf(lines[len(lines)-1]) == "" {
		t.Errorf("why: the spinner is back with the second run\nview = %q", s.View(100, 20))
	}
}

func TestChecksTickReachesInactiveScreen(t *testing.T) {
	t.Parallel()
	a := newApp(Options{Start: ScreenTree, Style: report.Symbols})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 100, Height: 22})

	a, cmd := send(t, a, eventMsg{planned()})
	tick := tickOf(t, cmd)
	a, _ = send(t, a, eventMsg{result("A", "zzz.a1", "pass", "block")})

	a, next := send(t, a, tick)
	if next == nil {
		t.Fatal("why: ADR-0278 D3: the tick chain of an inactive Checks must not break\nthe app returned no command for the tick")
	}
	if len(collect(next, 2*time.Second)) == 0 {
		t.Error("why: the re-armed command must produce the next tick\nit produced nothing")
	}

	a, _ = send(t, a, keyShiftTab)
	a, _ = send(t, a, keyShiftTab)
	if a.active != ScreenChecks {
		t.Fatalf("setup: active = %d, want Checks", a.active)
	}
	got := a.View().Content
	if !strings.Contains(got, "⣽") || strings.Contains(got, "⣾") {
		t.Errorf("why: the frame advanced while Checks was in the background\nview = %q, want the second frame and not the first", got)
	}
}

func TestChecksScrollKeys(t *testing.T) {
	t.Parallel()
	const body = 5
	const room = body - 1

	type step struct {
		name    string
		msgs    []tea.Msg
		more    int
		at, top int
		why     string
	}
	const results = 10
	steps := []step{
		{name: "sticks to the bottom", at: results, top: results + 1 - room, why: "ADR-0282: a running list follows its end"},
		{name: "k", msgs: []tea.Msg{keyK}, at: results - 1, top: results + 1 - room, why: "the window stays while the cursor is in it"},
		{name: "up to the first row of the window", msgs: []tea.Msg{keyUp, keyK}, at: results - 3, top: results + 1 - room, why: "ADR-0471 D4: the cursor walks the window"},
		{name: "one above the window", msgs: []tea.Msg{keyUp}, at: results - 4, top: results - room, why: "the window follows the cursor"},
		{name: "down to the end", msgs: repeat(keyJ, 4), at: results, top: results + 1 - room, why: "the end restores the following"},
		{name: "follows again", more: 1, at: results + 1, top: results + 2 - room, why: "a new result keeps the cursor at the end"},
		{name: "step away", msgs: []tea.Msg{keyK}, at: results, top: results + 2 - room, why: "ADR-0471 D4: follow only on the last row"},
		{name: "stays put", more: 2, at: results, top: results + 2 - room, why: "a released list does not move on new results"},
		{name: "to the top", msgs: repeat(keyK, 30), at: 0, top: 0, why: "the top clamps at 0"},
		{name: "past the top", msgs: []tea.Msg{keyUp, keyK}, at: 0, top: 0, why: "nothing above the first row"},
		{name: "to the bottom", msgs: repeat(keyJ, 40), at: results + 3, top: results + 4 - room, why: "the bottom clamps at the last row"},
		{name: "past the bottom", msgs: []tea.Msg{keyDown, keyJ}, at: results + 3, top: results + 4 - room, why: "nothing under the last row"},
	}

	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 100, body)
	total := 0
	var evs []events.Event
	for _, st := range steps {
		if st.name == "sticks to the bottom" {
			evs = numbered(results)
			total = results
			s, _ = feed(t, s, evs...)
		}
		for range st.more {
			evs = append(evs, result("A", fmt.Sprintf("zzz.n%02d", total), "pass", "block"))
			s, _ = feed(t, s, evs[len(evs)-1])
			total++
		}
		s, _ = drive(t, s, st.msgs...)

		ref := cursorOn(refLines(report.Symbols, report.NoColor, evs...), st.at)
		lines := linesOf(s.View(100, body))
		if len(lines) != body {
			t.Fatalf("why: %s\nstep %q: %d lines drawn, want %d (window and spinner)", st.why, st.name, len(lines), body)
		}
		if diff := cmp.Diff(ref[st.top:st.top+room], lines[:room]); diff != "" {
			t.Errorf("why: %s\nstep %q: the window should start at line %d (-want +got):\n%s", st.why, st.name, st.top, diff)
		}
		if frameOf(lines[room]) == "" {
			t.Errorf("why: the spinner keeps the last row while the run goes\nstep %q: last row %q", st.name, lines[room])
		}
	}
}

func TestChecksScrollWhenFinished(t *testing.T) {
	t.Parallel()
	const body = 6
	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 100, body)
	evs := append(numbered(10), finished())
	s, _ = feed(t, s, evs...)
	ref := refLines(report.Symbols, report.NoColor, evs...)

	if diff := cmp.Diff(atEnd(ref)[len(ref)-body:], linesOf(s.View(100, body))); diff != "" {
		t.Errorf("why: ADR-0282 D5: a finished screen sits at the end of the checklist, with the summary visible and no spinner row\nlines (-want +got):\n%s", diff)
	}
	s, _ = drive(t, s, repeat(keyK, 50)...)
	if diff := cmp.Diff(cursorOn(ref, 0)[:body], linesOf(s.View(100, body))); diff != "" {
		t.Errorf("why: ADR-0282 D5: the screen stays open and scrolls to the top after the run\nlines (-want +got):\n%s", diff)
	}
}

func repeat(m tea.Msg, n int) []tea.Msg {
	out := make([]tea.Msg, n)
	for i := range out {
		out[i] = m
	}

	return out
}

func TestChecksKeysFollowTheRows(t *testing.T) {
	t.Parallel()
	move := []string{"up", "k", "down", "j"}
	table := []struct {
		name string
		evs  []events.Event
		msgs []tea.Msg
		want []string
		why  string
	}{
		{name: "empty list", want: []string{"f"}, why: "no row to move over or to unfold"},
		{name: "the heading alone", evs: []events.Event{cpStarted("zzz-a", events.ResolveRun)}, want: []string{"f"}, why: "one row, no check"},
		{name: "a check under the cursor", evs: numbered(3), want: append(slices.Clone(move), "enter", "f"), why: "the cursor follows onto the last check"},
		{name: "a heading under the cursor", evs: numbered(3), msgs: repeat(keyK, 10), want: append(slices.Clone(move), "f"), why: "D5: Enter is off away from a check"},
		{name: "the summary under the cursor", evs: append(numbered(2), finished()), want: append(slices.Clone(move), "f"), why: "D5: the summary is no check"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
			s = sized(t, s, 100, 40)
			s, _ = feed(t, s, c.evs...)
			s, _ = drive(t, s, c.msgs...)

			if diff := cmp.Diff(c.want, enabledKeys(s)); diff != "" {
				t.Errorf("why: ADR-0471 D4, D5: %s\nenabled keys (-want +got):\n%s", c.why, diff)
			}
		})
	}
}

func enabledKeys(s screen) []string {
	var out []string
	for _, b := range s.Keys() {
		if b.Enabled() {
			out = append(out, b.Keys()...)
		}
	}

	return out
}

func TestChecksLinesFitTheWidth(t *testing.T) {
	t.Parallel()
	statuses := []struct{ status, severity, mark string }{
		{"pass", "block", "✓"},
		{"fail", "block", "✗"},
		{"fail", "warn", "⚠"},
		{"skip", "block", "○"},
		{"needs_input", "block", "?"},
	}
	for _, l := range looks[:3] {
		for _, running := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s running=%v", l.name, running), func(t *testing.T) {
				t.Parallel()
				evs := []events.Event{planned()}
				for i, st := range statuses {
					evs = append(evs, result("A", fmt.Sprintf("zzz.w%d", i), st.status, st.severity))
				}
				if !running {
					evs = append(evs, finished())
				}
				var s screen = newChecksScreen(l.style, l.depth, false)
				s = sized(t, s, 80, 40)
				s, _ = feed(t, s, evs...)

				wide := s.View(200, 40)
				for _, st := range statuses {
					if !strings.Contains(wide, st.mark) {
						t.Fatalf("setup: the unrestricted view lacks the mark %q: %q", st.mark, wide)
					}
				}
				widest := 0
				for _, line := range linesOf(wide) {
					widest = max(widest, lipgloss.Width(line))
				}
				for _, width := range []int{1, 2, 3, 5, 8, 12, 20, 30, widest - 1, widest} {
					lines := linesOf(s.View(width, 40))
					if len(lines) != len(linesOf(wide)) {
						t.Errorf("why: truncation cuts cells, not rows\nwidth %d: %d lines, want %d", width, len(lines), len(linesOf(wide)))
					}
					for i, line := range lines {
						if got := lipgloss.Width(line); got > width {
							t.Errorf("why: ADR-0282 D6: the width is counted in cells\nwidth %d: line %d is %d cells: %q", width, i, got, line)
						}
					}
				}
				if widest <= 8 {
					t.Fatalf("setup: the widest line is %d cells, so the cut at 8 proves nothing", widest)
				}
			})
		}
	}
}

func TestChecksLettersPaintNothing(t *testing.T) {
	t.Parallel()
	for _, running := range []bool{false, true} {
		evs := scenario()
		if running {
			evs = evs[:len(evs)-1]
		}
		const esc = "\x1b["

		var painted screen = newChecksScreen(report.Symbols, report.Color256, false)
		painted, _ = feed(t, painted, evs...)
		control := linesOf(painted.View(200, 100))
		if !slices.ContainsFunc(control, func(l string) bool { return strings.Contains(l, esc) }) {
			t.Fatalf("control: Symbols at 256 colours must paint the checklist, view = %q", painted.View(200, 100))
		}

		var s screen = newChecksScreen(report.Letters, report.NoColor, false)
		s, _ = feed(t, s, evs...)
		lines := linesOf(s.View(200, 100))
		if running {
			lines = lines[:len(lines)-1]
		}
		for i, line := range lines {
			if strings.Contains(line, esc) {
				t.Errorf("why: ADR-0282 D6: NO_COLOR means no SGR in the checklist\nrunning=%v line %d = %q", running, i, line)
			}
		}
	}
}
