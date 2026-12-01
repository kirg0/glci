package tui

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
)

var runGap = regexp.MustCompile(` {2,}`)

func runEvent(typ events.Type, data any) events.Event {
	return events.Event{Schema: events.Schema, Type: typ, TS: fixedTS, Data: data}
}

func startedEvent(name string) events.Event {
	return runEvent(events.TypeJobStarted, events.JobStarted{Name: name, Instance: 0, Image: "zzz-image"})
}

func endedEvent(name, status string, code int, ms int64) events.Event {
	return runEvent(events.TypeJobFinished, events.JobFinished{Name: name, Status: status, ExitCode: code, DurationMS: ms})
}

func checksDoneEvent() events.Event {
	return runEvent(events.TypeChecksFinished, events.ChecksFinished{})
}

func pipelineDoneEvent(status string, code int) events.Event {
	return runEvent(events.TypePipelineFinished, events.PipelineFinished{Status: status, ExitCode: code})
}

func runFed(t *testing.T, style report.Style, depth report.ColorDepth, body int, evs ...events.Event) screen {
	t.Helper()
	var s screen = newRunScreen(style, depth)
	s = sized(t, s, 100, body)
	s, _ = feed(t, s, evs...)

	return s
}

func runLines(s screen, width, height int) []string {
	return strings.Split(s.View(width, height), "\n")
}

func runCells(line string) []string {
	line = strings.TrimPrefix(strings.TrimPrefix(line, ">"), " ")

	return runGap.Split(strings.TrimSpace(line), -1)
}

func runTable(s screen) [][]string {
	var out [][]string
	for _, l := range runLines(s, 100, 20)[2:] {
		out = append(out, runCells(l))
	}

	return out
}

func TestRunScreenTitleAndWaiting(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Letters, report.NoColor, 10)
	if got := s.Title(); got != "Run" {
		t.Errorf("why: SPEC §8.1 names the sixth screen Run\nTitle = %q", got)
	}
	want := []string{"phase: checks", "waiting for the first job"}
	if diff := cmp.Diff(want, runLines(s, 100, 10)); diff != "" {
		t.Errorf("why: ADR-0324 D1 no rows come from pipeline_resolved, the screen waits for job_started\nView (-want +got):\n%s", diff)
	}
}

func TestRunScreenHeaderPhases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		evs  []events.Event
		want string
		why  string
	}{
		{"start", nil, "phase: checks", "checks are the first phase"},
		{"job before checks_finished", []events.Event{startedEvent("zzz-a")}, "phase: checks", "only checks_finished leaves the checks phase"},
		{"checks_finished", []events.Event{checksDoneEvent()}, "phase: running", "ADR-0324 D1: running from checks_finished"},
		{"checks_finished twice", []events.Event{checksDoneEvent(), checksDoneEvent()}, "phase: running", "a repeated event changes nothing"},
		{
			"pipeline_finished without jobs",
			[]events.Event{checksDoneEvent(), pipelineDoneEvent("success", 0)},
			"pipeline success, exit code 0 · no jobs ran", "no rows means no jobs ran",
		},
		{
			"pipeline_finished straight from checks",
			[]events.Event{pipelineDoneEvent("failed", 1)},
			"pipeline failed, exit code 1 · no jobs ran", "a failed check run ends the pipeline without jobs",
		},
		{
			"counts by status",
			[]events.Event{
				checksDoneEvent(),
				startedEvent("zzz-a"), startedEvent("zzz-b"), startedEvent("zzz-c"), startedEvent("zzz-d"),
				endedEvent("zzz-a", "success", 0, 10), endedEvent("zzz-b", "failed", 2, 10),
				endedEvent("zzz-c", "canceled", 130, 10), endedEvent("zzz-d", "success", 0, 10),
				pipelineDoneEvent("failed", 1),
			},
			"pipeline failed, exit code 1 · success 2, failed 1, canceled 1", "the count comes from the screen's own rows",
		},
		{
			"resolved_not_run has its own count",
			[]events.Event{
				checksDoneEvent(), startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 5),
				endedEvent("zzz-t", "resolved_not_run", 0, 0), endedEvent("zzz-u", "resolved_not_run", 0, 0), pipelineDoneEvent("success", 0),
			},
			"pipeline success, exit code 0 · success 1, resolved_not_run 2", "SPEC 13.4: a trigger job is neither success nor failure; it counts between canceled and running",
		},
		{
			"resolved_not_run stands between canceled and running",
			[]events.Event{
				checksDoneEvent(), startedEvent("zzz-a"), startedEvent("zzz-b"), endedEvent("zzz-t", "resolved_not_run", 0, 0),
				endedEvent("zzz-b", "canceled", 130, 5), pipelineDoneEvent("failed", 1),
			},
			"pipeline failed, exit code 1 · canceled 1, resolved_not_run 1, running 1", "the order of the header parts is fixed",
		},
		{
			"retry counts the job once",
			[]events.Event{
				checksDoneEvent(), startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 1, 5),
				startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 5), pipelineDoneEvent("success", 0),
			},
			"pipeline success, exit code 0 · success 1", "one row per job, the last attempt decides",
		},
		{
			"job still running at the verdict",
			[]events.Event{checksDoneEvent(), startedEvent("zzz-a"), pipelineDoneEvent("failed", 3)},
			"pipeline failed, exit code 3 · running 1", "the count holds a row that never finished",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := runFed(t, report.Letters, report.NoColor, 10, tt.evs...)
			if got := runLines(s, 100, 10)[0]; got != tt.want {
				t.Errorf("why: %s\nheader = %q, want %q", tt.why, got, tt.want)
			}
		})
	}
}

func TestRunScreenRows(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		evs  []events.Event
		want [][]string
		why  string
	}{
		{
			"order of arrival", []events.Event{startedEvent("zzz-b"), startedEvent("zzz-a"), startedEvent("zzz-c")},
			[][]string{{"zzz-b", "RUNNING", "1"}, {"zzz-a", "RUNNING", "1"}, {"zzz-c", "RUNNING", "1"}},
			"ADR-0324 D1: rows keep the order of the first job_started, not the alphabet",
		},
		{
			"success", []events.Event{startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 1500)},
			[][]string{{"zzz-a", "SUCCESS", "1", "1.5s"}},
			"success has a duration and no exit code",
		},
		{
			"failed", []events.Event{startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 7, 2000)},
			[][]string{{"zzz-a", "FAILED", "1", "2s", "7"}},
			"only a failed job shows its exit code",
		},
		{
			"failed with zero code", []events.Event{startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 0, 2000)},
			[][]string{{"zzz-a", "FAILED", "1", "2s", "0"}},
			"a failed job shows even the zero code",
		},
		{
			"canceled", []events.Event{startedEvent("zzz-a"), endedEvent("zzz-a", "canceled", 130, 300)},
			[][]string{{"zzz-a", "CANCELED", "1", "300ms"}},
			"canceled hides the code the event carries",
		},
		{
			"retry", []events.Event{startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 3, 900), startedEvent("zzz-a")},
			[][]string{{"zzz-a", "RUNNING", "2"}},
			"a repeated job_started raises the attempt and clears the previous result",
		},
		{
			"second retry", []events.Event{
				startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 3, 900), startedEvent("zzz-a"),
				endedEvent("zzz-a", "failed", 4, 800), startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 700),
			},
			[][]string{{"zzz-a", "SUCCESS", "3", "700ms"}},
			"attempts count every start",
		},
		{
			"finish of an unknown job", []events.Event{endedEvent("zzz-ghost", "failed", 1, 1), startedEvent("zzz-a")},
			[][]string{{"zzz-a", "RUNNING", "1"}},
			"job_finished makes no row of its own",
		},
		{
			"resolved_not_run without a start", []events.Event{startedEvent("zzz-a"), endedEvent("zzz-t", "resolved_not_run", 0, 0)},
			[][]string{{"zzz-a", "RUNNING", "1"}, {"zzz-t", "RESOLVED_NOT_RUN"}},
			"a trigger job has no job_started: its finish makes the row, with no attempt, duration or code",
		},
		{
			"resolved_not_run hides the numbers the event carries", []events.Event{endedEvent("zzz-t", "resolved_not_run", 5, 1500)},
			[][]string{{"zzz-t", "RESOLVED_NOT_RUN"}},
			"a nonzero code and a duration in the event stay out of the cells",
		},
		{
			"resolved_not_run after a start keeps the row", []events.Event{startedEvent("zzz-t"), endedEvent("zzz-t", "resolved_not_run", 0, 0)},
			[][]string{{"zzz-t", "RESOLVED_NOT_RUN"}},
			"an existing row takes the status and drops its attempt cell too",
		},
		{
			"finish of an unknown job with another status", []events.Event{endedEvent("zzz-ghost", "success", 0, 1), endedEvent("zzz-ghost2", "canceled", 130, 1)},
			nil,
			"only resolved_not_run makes a row without a start",
		},
		{
			"interleaved jobs", []events.Event{
				startedEvent("zzz-a"), startedEvent("zzz-b"), endedEvent("zzz-b", "failed", 9, 40),
				startedEvent("zzz-c"), endedEvent("zzz-a", "success", 0, 50), startedEvent("zzz-b"),
			},
			[][]string{{"zzz-a", "SUCCESS", "1", "50ms"}, {"zzz-b", "RUNNING", "2"}, {"zzz-c", "RUNNING", "1"}},
			"events of two jobs arrive mixed, every one lands on its own row",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := runFed(t, report.Letters, report.NoColor, 10, tt.evs...)
			if diff := cmp.Diff(tt.want, runTable(s)); diff != "" {
				t.Errorf("why: %s\nrows (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestRunScreenTableHead(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Letters, report.NoColor, 10, startedEvent("zzz-a"))
	want := []string{"JOB", "STATUS", "ATTEMPT", "DURATION", "EXIT CODE"}
	if diff := cmp.Diff(want, runCells(runLines(s, 100, 10)[1])); diff != "" {
		t.Errorf("why: ADR-0324 D1 the table columns\nhead (-want +got):\n%s", diff)
	}
}

func TestRunScreenDoesNotMutateEarlierValues(t *testing.T) {
	t.Parallel()
	before := runFed(t, report.Letters, report.NoColor, 10, startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 1, 5))
	snapshot := before.View(100, 10)
	after, _ := feed(t, before, startedEvent("zzz-a"), startedEvent("zzz-b"), endedEvent("zzz-a", "success", 0, 1))
	if got := before.View(100, 10); got != snapshot {
		t.Errorf("why: screens are values, an update must not write into the rows of the old one\nbefore (-want +got):\n%s", cmp.Diff(snapshot, got))
	}
	if after.View(100, 10) == snapshot {
		t.Error("the control update changed nothing: the test proves nothing")
	}
}

func TestRunScreenStyles(t *testing.T) {
	t.Parallel()
	evs := []events.Event{
		startedEvent("zzz-a"), startedEvent("zzz-b"), startedEvent("zzz-c"), startedEvent("zzz-d"),
		endedEvent("zzz-a", "success", 0, 1), endedEvent("zzz-b", "failed", 1, 1), endedEvent("zzz-c", "canceled", 1, 1),
		endedEvent("zzz-e", "resolved_not_run", 0, 0),
	}
	glyphs := []string{"✓", "✗", "⊘", "○"}
	t.Run("letters", func(t *testing.T) {
		t.Parallel()
		view := runFed(t, report.Letters, report.NoColor, 10, evs...).View(100, 10)
		for _, g := range glyphs {
			if strings.Contains(view, g) {
				t.Errorf("why: ADR-0324 D1 NO_COLOR gives the status word without signs\nView holds %q:\n%s", g, view)
			}
		}
		for _, d := range dotFrames {
			if strings.Contains(view, d) {
				t.Errorf("why: Letters has no spinner frame\nView holds %q:\n%s", d, view)
			}
		}
		for _, w := range []string{"SUCCESS", "FAILED", "CANCELED", "RUNNING", "RESOLVED_NOT_RUN"} {
			if !strings.Contains(view, w) {
				t.Errorf("why: Letters shows the status word\nView lacks %q:\n%s", w, view)
			}
		}
	})
	t.Run("symbols", func(t *testing.T) {
		t.Parallel()
		view := runFed(t, report.Symbols, report.NoColor, 10, evs...).View(100, 10)
		for _, g := range glyphs {
			if !strings.Contains(view, g) {
				t.Errorf("why: Symbols marks the status with a sign\nView lacks %q:\n%s", g, view)
			}
		}
		if colourSGR.MatchString(view) {
			t.Errorf("why: NoColor depth emits no colour\nView:\n%q", view)
		}
		running := ""
		for _, l := range strings.Split(view, "\n") {
			if strings.Contains(l, "zzz-d") {
				running = l
			}
		}
		if !strings.Contains(view, "○ resolved_not_run") {
			t.Errorf("why: Symbols marks a resolved trigger job with a circle\nView:\n%s", view)
		}
		if !strings.Contains(running, "running") || !slices.ContainsFunc(dotFrames, func(f string) bool { return strings.Contains(running, f+" running") }) {
			t.Errorf("why: a running row shows a spinner frame before the word\nrow = %q", running)
		}
	})
	t.Run("colour", func(t *testing.T) {
		t.Parallel()
		view := runFed(t, report.Symbols, report.TrueColor, 10, evs...).View(100, 10)
		if !colourSGR.MatchString(view) {
			t.Errorf("why: TrueColor paints the status signs\nView:\n%q", view)
		}
		var bridge string
		for _, l := range strings.Split(view, "\n") {
			if strings.Contains(l, "zzz-e") {
				bridge = l
			}
		}
		if !colourSGR.MatchString(bridge) || !strings.Contains(bridge, "○") {
			t.Errorf("why: the circle of a resolved trigger job is painted\nrow = %q", bridge)
		}
	})
}

func TestRunScreenSpinner(t *testing.T) {
	t.Parallel()
	var s screen = newRunScreen(report.Symbols, report.NoColor)
	s = sized(t, s, 100, 10)
	s, cmds := feed(t, s, startedEvent("zzz-a"))
	tick := tickOf(t, cmds[0])

	s, cmds = feed(t, s, startedEvent("zzz-b"))
	if cmds[0] != nil {
		t.Error("why: one tick loop at a time, a second running job must not start another\njob_started while ticking returned a command")
	}

	s, cmds = drive(t, s, tick)
	if cmds[0] == nil {
		t.Fatal("why: the spinner keeps turning while a job runs\ntick returned no next command")
	}
	next := tickOf(t, cmds[0])

	s, cmds = drive(t, s, spinner.TickMsg{ID: tick.ID + 1000, Time: tick.Time})
	if cmds[0] != nil {
		t.Error("why: a tick of another spinner is not ours\nforeign tick returned a command")
	}

	s, _ = feed(t, s, endedEvent("zzz-a", "success", 0, 1))
	s, cmds = drive(t, s, next)
	if cmds[0] == nil {
		t.Error("why: zzz-b still runs, so the spinner keeps turning\nno next command")
	}
	s, _ = feed(t, s, endedEvent("zzz-b", "success", 0, 1))
	s, cmds = drive(t, s, next)
	if cmds[0] != nil {
		t.Error("why: ADR-0324 D1 the spinner stops when no job runs\ntick after the last job_finished returned a command")
	}

	s, cmds = feed(t, s, startedEvent("zzz-a"))
	if cmds[0] == nil {
		t.Error("why: a retry after the stop starts the spinner again\njob_started returned no tick command")
	}
	_ = tickOf(t, cmds[0])

	s, _ = feed(t, s, pipelineDoneEvent("failed", 1))
	_, cmds = drive(t, s, next)
	if cmds[0] != nil {
		t.Error("why: ADR-0324 D1 pipeline_finished stops the spinner even with a row left running\ntick returned a command")
	}
}

func TestRunScreenNavigation(t *testing.T) {
	t.Parallel()
	names := []string{"zzz-a", "zzz-b", "zzz-c", "zzz-d", "zzz-e", "zzz-f", "zzz-g", "zzz-h"}
	var evs []events.Event
	for _, n := range names {
		evs = append(evs, startedEvent(n))
	}
	tests := []struct {
		name string
		keys []tea.Msg
		want string
		why  string
	}{
		{"start", nil, "zzz-a", "the first row is selected"},
		{"down", []tea.Msg{keyDown}, "zzz-b", "down selects the next row"},
		{"j", []tea.Msg{keyJ}, "zzz-b", "j is down"},
		{"up at the top", []tea.Msg{keyUp, keyK}, "zzz-a", "the selection stops at the first row"},
		{"down up", []tea.Msg{keyDown, keyDown, keyUp}, "zzz-b", "up goes back"},
		{"k", []tea.Msg{keyDown, keyDown, keyK}, "zzz-b", "k is up"},
		{"past the end", repeat(keyDown, 30), "zzz-h", "the selection stops at the last row"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := runFed(t, report.Letters, report.NoColor, 5, evs...)
			s, _ = drive(t, s, tt.keys...)
			var marked []string
			for _, l := range runLines(s, 100, 5) {
				if strings.HasPrefix(l, "> ") {
					marked = append(marked, runCells(l)[0])
				}
			}
			if diff := cmp.Diff([]string{tt.want}, marked); diff != "" {
				t.Errorf("why: ADR-0324 D2, SPEC §8.4: %s\nmarked row in the window (-want +got):\n%s", tt.why, diff)
			}
			_, cmds := drive(t, s, keyO)
			msgs := collect(cmds[0], time.Second)
			if len(msgs) != 1 || msgs[0] != (openLogMsg{name: tt.want}) {
				t.Errorf("why: o opens the log of the marked row\no produced %v, want openLogMsg{%s}", msgs, tt.want)
			}
		})
	}
}

func TestRunScreenScrollsToTheSelection(t *testing.T) {
	t.Parallel()
	var evs []events.Event
	for _, n := range []string{"zzz-a", "zzz-b", "zzz-c", "zzz-d", "zzz-e", "zzz-f"} {
		evs = append(evs, startedEvent(n))
	}
	s := runFed(t, report.Letters, report.NoColor, 5, evs...)
	if got := len(runLines(s, 100, 5)); got != 5 {
		t.Fatalf("View has %d lines, want the body height 5", got)
	}
	rowsOf := func(s screen) []string {
		var out []string
		for _, l := range runLines(s, 100, 5)[2:] {
			out = append(out, runCells(l)[0])
		}

		return out
	}
	if diff := cmp.Diff([]string{"zzz-a", "zzz-b", "zzz-c"}, rowsOf(s)); diff != "" {
		t.Errorf("why: a short body shows the first rows\nwindow (-want +got):\n%s", diff)
	}
	s, _ = drive(t, s, repeat(keyDown, 4)...)
	if diff := cmp.Diff([]string{"zzz-c", "zzz-d", "zzz-e"}, rowsOf(s)); diff != "" {
		t.Errorf("why: the window follows the selection down\nwindow (-want +got):\n%s", diff)
	}
	s, _ = drive(t, s, repeat(keyUp, 4)...)
	if diff := cmp.Diff([]string{"zzz-a", "zzz-b", "zzz-c"}, rowsOf(s)); diff != "" {
		t.Errorf("why: the window follows the selection back up\nwindow (-want +got):\n%s", diff)
	}
	s, _ = feed(t, s, startedEvent("zzz-g"))
	if diff := cmp.Diff([]string{"zzz-a", "zzz-b", "zzz-c"}, rowsOf(s)); diff != "" {
		t.Errorf("why: a new row does not move the window\nwindow (-want +got):\n%s", diff)
	}
}

func TestRunScreenKeepsTheSelectionOnARetry(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Letters, report.NoColor, 10, startedEvent("zzz-a"), startedEvent("zzz-b"))
	s, _ = drive(t, s, keyDown)
	s, _ = feed(t, s, endedEvent("zzz-b", "failed", 1, 1), startedEvent("zzz-b"), startedEvent("zzz-c"))
	_, cmds := drive(t, s, keyO)
	if got := collect(cmds[0], time.Second); !slices.Equal(got, []tea.Msg{openLogMsg{name: "zzz-b"}}) {
		t.Errorf("why: a retry and a new row do not move the selection\no produced %v, want openLogMsg{zzz-b}", got)
	}
}

func TestRunScreenOWithoutRows(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Letters, report.NoColor, 10, checksDoneEvent())
	s, cmds := drive(t, s, keyO, keyDown, keyUp)
	for i, c := range cmds {
		if c != nil {
			t.Errorf("why: ADR-0324 D2 with no rows o and the arrows do nothing\nkey %d produced a command", i)
		}
	}
	if got := runLines(s, 100, 10)[1]; got != "waiting for the first job" {
		t.Errorf("why: keys leave the empty screen alone\nbody = %q", got)
	}
}

func TestRunScreenKeys(t *testing.T) {
	t.Parallel()
	enabled := func(s screen) []string {
		var out []string
		for _, b := range s.Keys() {
			if b.Enabled() {
				out = append(out, b.Help().Key+" "+b.Help().Desc)
			}
		}

		return out
	}
	tests := []struct {
		name string
		evs  []events.Event
		want []string
		why  string
	}{
		{"no rows", nil, nil, "nothing to move over or open"},
		{"one row", []events.Event{startedEvent("zzz-a")}, []string{"o job log"}, "one row cannot be moved over, it can be opened"},
		{"two rows", []events.Event{startedEvent("zzz-a"), startedEvent("zzz-b")}, []string{"↑/k up", "↓/j down", "o job log"}, "ADR-0324 D2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := runFed(t, report.Letters, report.NoColor, 10, tt.evs...)
			if diff := cmp.Diff(tt.want, enabled(s)); diff != "" {
				t.Errorf("why: %s\nenabled keys (-want +got):\n%s", tt.why, diff)
			}
		})
	}

	s := runFed(t, report.Letters, report.NoColor, 10, startedEvent("zzz-a"), startedEvent("zzz-b"))
	if dup := duplicateKeys(nil, s.Keys()); len(dup) != 0 {
		t.Errorf("why: SPEC §8.4 gives no key two meanings\nkeys bound twice inside the screen: %v", dup)
	}
	if dup := duplicateKeys(newApp(Options{}).globalKeys(), s.Keys()); len(dup) != 0 {
		t.Errorf("why: SPEC §8.4 gives no key two meanings\nkeys bound twice against the global ones: %v", dup)
	}
	if _, ok := any(s).(capturer); ok {
		t.Error("why: Run has no text field, q and tab stay global (SPEC §8.4)\nthe screen implements capturer")
	}
}

func TestRunScreenFitsTheWidth(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Symbols, report.NoColor, 10,
		checksDoneEvent(), startedEvent("zzz-a-job-with-a-very-long-name-indeed"),
		endedEvent("zzz-a-job-with-a-very-long-name-indeed", "failed", 1, 123456), pipelineDoneEvent("failed", 1))
	for _, w := range []int{10, 30, 60} {
		wide := false
		for _, l := range runLines(s, w, 10) {
			if lipgloss.Width(l) > w {
				t.Errorf("why: the screen never draws past the terminal width\nwidth %d, line %q is %d wide", w, l, lipgloss.Width(l))
			}
			wide = wide || lipgloss.Width(l) >= w-1
		}
		if !wide {
			t.Errorf("no line came near width %d: the test proves nothing", w)
		}
	}
}

func TestRunScreenViewIsDeterministic(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Symbols, report.TrueColor, 10, startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 1, 5), startedEvent("zzz-b"))
	if first, again := s.View(100, 10), s.View(100, 10); first != again {
		t.Errorf("why: View is a pure function of the state\nfirst:\n%s\nsecond:\n%s", first, again)
	}
}

func TestRunScreenInsideTheApp(t *testing.T) {
	t.Parallel()
	a := newApp(Options{Start: ScreenRun, Style: report.Letters})
	a = sizedApp(t, a, 100, 24)
	for _, ev := range []events.Event{
		checksDoneEvent(), startedEvent("zzz-a"), startedEvent("zzz-b"),
		jobLogEvent("zzz-b", "hello\nworld"), endedEvent("zzz-a", "success", 0, 5),
	} {
		a, _ = send(t, a, eventMsg{ev})
	}
	if view := a.View().Content; !strings.Contains(view, "zzz-b") || !strings.Contains(view, "phase: running") {
		t.Errorf("why: ADR-0324 D5 the run opens on the Run screen and events reach it\nView:\n%s", view)
	}

	a, _ = send(t, a, keyDown)
	a, cmd := send(t, a, keyO)
	a, _ = send(t, a, drain(t, cmd))
	if a.active != ScreenJob {
		t.Fatalf("why: ADR-0324 D2 o on Run opens the Job screen\nactive = %d, want %d", a.active, ScreenJob)
	}
	text := strings.Join(bodyOf(a), "\n")
	for _, w := range []string{"zzz-b  status: running  instance 2/2", "hello", "world"} {
		if !strings.Contains(text, w) {
			t.Errorf("why: o opens the log of the selected job, filled while Job was not active\nbody lacks %q:\n%s", w, text)
		}
	}

	a, _ = send(t, a, keyUp)
	a, _ = send(t, a, keyTab)
	a, _ = send(t, a, keyTab)
	if a.active != ScreenRun {
		t.Fatalf("two tabs from Job reach Run, active = %d", a.active)
	}
	a, cmd = send(t, a, keyO)
	if got := drain(t, cmd); got != (openLogMsg{name: "zzz-b"}) {
		t.Errorf("why: ADR-0278 input goes to the active screen only, so up on Job did not move the selection of Run\no produced %v, want openLogMsg{zzz-b}", got)
	}
}

func drain(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	msgs := collect(cmd, time.Second)
	if len(msgs) != 1 {
		t.Fatalf("command produced %d messages, want 1", len(msgs))
	}

	return msgs[0]
}

func TestRunScreenFooterInsideTheApp(t *testing.T) {
	t.Parallel()
	const globals = "tab next screen · shift+tab previous screen · i input · ? help · q quit"
	a := sizedApp(t, newApp(Options{Start: ScreenRun}), 100, 24)
	if got := footerOf(a); got != globals {
		t.Errorf("why: ADR-0324 D2 with no rows the Run screen declares no key\nfooter = %q\nwant     %q", got, globals)
	}
	a, _ = send(t, a, eventMsg{startedEvent("zzz-a")})
	a, _ = send(t, a, eventMsg{startedEvent("zzz-b")})
	if got, want := footerOf(a), "↑/k up · ↓/j down · o job log · "+globals; got != want {
		t.Errorf("why: SPEC §8.4 the footer shows the keys of the active screen\nfooter = %q\nwant     %q", got, want)
	}
}

func TestPendingKeysStayPendingOnRun(t *testing.T) {
	t.Parallel()
	for _, k := range []tea.KeyPressMsg{letter('r'), letter('R'), letter('f'), letter('/')} {
		t.Run(k.String(), func(t *testing.T) {
			t.Parallel()
			a := sizedApp(t, newApp(Options{Start: ScreenRun}), 100, 24)
			a, _ = send(t, a, eventMsg{startedEvent("zzz-a")})
			a, _ = send(t, a, k)
			if want := `key "` + k.String() + `" is not implemented in this release`; a.notice != want {
				t.Errorf("why: ADR-0324 D2 r, R, f and / stay pending on Run\nnotice = %q, want %q", a.notice, want)
			}
		})
	}
	t.Run("enter", func(t *testing.T) {
		t.Parallel()
		a := sizedApp(t, newApp(Options{Start: ScreenRun}), 100, 24)
		a, _ = send(t, a, eventMsg{startedEvent("zzz-a")})
		before := a.View().Content
		a, cmd := send(t, a, keyEnter)
		if got := a.View().Content; got != before || a.active != ScreenRun || cmd != nil && len(collect(cmd, time.Second)) > 0 {
			t.Errorf("why: ADR-0324 D2 Enter is not declared on Run\nactive = %d, view changed = %v", a.active, got != before)
		}
	})
}
