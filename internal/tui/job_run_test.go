package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func jobCurrent(t *testing.T, s screen) (int, jobTab) {
	t.Helper()
	js, ok := s.(jobScreen)
	if !ok {
		t.Fatalf("screen is %T, want jobScreen", s)
	}

	return js.current, js.tab
}

func jobHeader(s screen) string {
	return strings.Split(s.View(100, 20), "\n")[0]
}

func TestJobScreenTakesTheJobFromJobStarted(t *testing.T) {
	t.Parallel()
	s := jobFed(t, report.NoColor, 100, 20, startedEvent("zzz-a"))
	if got, want := jobHeader(s), "zzz-a  status: running  instance 1/1"; got != want {
		t.Errorf("why: ADR-0324 D2 Job makes an entry on job_started\nheader = %q, want %q", got, want)
	}
	s, _ = feed(t, s, endedEvent("zzz-a", "failed", 3, 10))
	if got, want := jobHeader(s), "zzz-a  status: failed  instance 1/1"; got != want {
		t.Errorf("why: job_finished sets the status in the header\nheader = %q, want %q", got, want)
	}
	s, _ = feed(t, s, startedEvent("zzz-b"))
	if got, want := jobHeader(s), "zzz-a  status: failed  instance 1/1"; got != want {
		t.Errorf("why: ADR-0472 D9: another job is no instance of the shown one, which stays\nheader = %q, want %q", got, want)
	}
}

func TestJobScreenRunTabs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		keys []tea.Msg
		want []string
		why  string
	}{
		{"Config", nil, []string{`no details of "zzz-a" in this run: glci show "zzz-a" with the same flags has them`}, "ADR-0472 D10: a started job the run brought no details of"},
		{"Rules", []tea.Msg{keyRight}, []string{`no details of "zzz-a" in this run: glci show "zzz-a" with the same flags has them`}, "ADR-0472 D10: a started job the run brought no details of"},
		{"Log", []tea.Msg{keyO}, []string{"no output yet"}, "ADR-0324 D2: a started job without output"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := jobFed(t, report.NoColor, 120, 20, startedEvent("zzz-a"))
			s, _ = drive(t, s, tt.keys...)
			if diff := cmp.Diff(tt.want, jobBody(s, 120, 20)); diff != "" {
				t.Errorf("why: %s\nbody (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestJobScreenRunLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		evs  []events.Event
		want []string
		why  string
	}{
		{"silent run", []events.Event{startedEvent("zzz-a")}, []string{"no output yet"}, "a job that started and said nothing"},
		{
			"lines", []events.Event{startedEvent("zzz-a"), jobLogEvent("zzz-a", "one\ntwo\n")},
			[]string{"one", "two"}, "job_log fills the log of the started job",
		},
		{
			"another job's lines", []events.Event{startedEvent("zzz-a"), jobLogEvent("zzz-b", "alien")},
			[]string{"no output yet"}, "the log is kept by job name",
		},
		{
			"finished", []events.Event{startedEvent("zzz-a"), jobLogEvent("zzz-a", "one"), endedEvent("zzz-a", "failed", 3, 1)},
			[]string{"one", "finished: failed, exit code 3"}, "job_finished closes the log",
		},
		{
			"finished silent", []events.Event{startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 1)},
			[]string{"finished: success, exit code 0"}, "a finished job is not 'no output yet'",
		},
		{
			"retry keeps the old finish", []events.Event{
				startedEvent("zzz-a"), jobLogEvent("zzz-a", "first"), endedEvent("zzz-a", "failed", 3, 1), startedEvent("zzz-a"),
			},
			[]string{"first", "finished: failed, exit code 3", "--- attempt 2 ---"}, "ADR-0473 D1: the outcome of the past attempt stays, the retry is announced",
		},
		{
			"retry then finish", []events.Event{
				startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 3, 1), startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 1),
			},
			[]string{"finished: failed, exit code 3", "--- attempt 2 ---", "finished: success, exit code 0"}, "ADR-0473 D1: every attempt keeps its outcome",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := jobFed(t, report.NoColor, 100, 20, tt.evs...)
			s, _ = drive(t, s, keyO)
			if diff := cmp.Diff(tt.want, logRows(s, 100, 20)); diff != "" {
				t.Errorf("why: %s\nLog body (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestJobScreenRetryAddsNoEntry(t *testing.T) {
	t.Parallel()
	s := jobFed(t, report.NoColor, 100, 20, startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 1, 1), startedEvent("zzz-a"))
	if got, want := jobHeader(s), "zzz-a  status: running  instance 1/1"; got != want {
		t.Errorf("why: ADR-0324 D2 a retry does not duplicate the entry and the status is running again\nheader = %q, want %q", got, want)
	}
}

func TestJobScreenExplainIsOffForARun(t *testing.T) {
	t.Parallel()
	started := jobFed(t, report.NoColor, 100, 20, startedEvent("zzz-a"))
	before := started.View(100, 20)
	started, _ = drive(t, started, keyX)
	if got := started.View(100, 20); got != before {
		t.Errorf("why: ADR-0324 D2 x is off for a started job, there is no resolve trace\nView (-before +after):\n%s", cmp.Diff(before, got))
	}
	for _, b := range started.Keys() {
		if slices.Contains(b.Keys(), "x") {
			if b.Enabled() {
				t.Errorf("why: ADR-0324 D2 x is off for a started job\nthe x binding is enabled")
			}
		}
	}

	shown := jobFed(t, report.NoColor, 100, 20, jobShownEvent(jobFixture("build", 0)))
	control := shown.View(100, 20)
	shown, _ = drive(t, shown, keyX)
	if got := shown.View(100, 20); got == control {
		t.Error("why: control run of the same screen with a shown job\nx changed nothing, so the check above proves nothing")
	}
	enabled := false
	for _, b := range shown.Keys() {
		if slices.Contains(b.Keys(), "x") {
			enabled = b.Enabled()
		}
	}
	if !enabled {
		t.Error("why: control run, x works for a shown job\nthe x binding is disabled")
	}
}

func TestJobScreenOpensTheLogOnOpenLogMsg(t *testing.T) {
	t.Parallel()
	feedTwo := func(t *testing.T) screen {
		t.Helper()

		return jobFed(t, report.NoColor, 100, 20,
			startedEvent("zzz-a"), startedEvent("zzz-b"), jobLogEvent("zzz-a", "alpha"), jobLogEvent("zzz-b", "beta"))
	}
	t.Run("selected job and Log tab", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, feedTwo(t), openLogMsg{name: "zzz-b"})
		cur, tab := jobCurrent(t, s)
		if cur != 0 || tab != tabLog {
			t.Errorf("why: ADR-0324 D2 openLogMsg selects the job and the Log tab\ncurrent = %d, tab = %d, want 0, %d", cur, tab, tabLog)
		}
		if got, want := jobHeader(s), "zzz-b  status: running  instance 1/1"; got != want {
			t.Errorf("why: the named job is shown\nheader = %q, want %q", got, want)
		}
		if diff := cmp.Diff([]string{"beta"}, jobBody(s, 100, 20)); diff != "" {
			t.Errorf("why: the log of the named job is drawn\nbody (-want +got):\n%s", diff)
		}
	})
	t.Run("from another tab", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, feedTwo(t), keyRight, openLogMsg{name: "zzz-a"})
		if _, tab := jobCurrent(t, s); tab != tabLog {
			t.Errorf("why: openLogMsg opens Log from any tab\ntab = %d, want %d", tab, tabLog)
		}
	})
	t.Run("unknown name", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, feedTwo(t), openLogMsg{name: "zzz-ghost"})
		view := s.View(100, 20)
		if strings.Contains(view, "alpha") || strings.Contains(view, "beta") {
			t.Errorf("why: ADR-0472 D9: a job the screen never saw shows no other job's log\nView:\n%s", view)
		}
	})
	t.Run("no entries", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.NoColor, 100, 20)
		s, _ = drive(t, s, openLogMsg{name: "zzz-a"})
		if view := s.View(100, 20); !strings.Contains(view, "waiting for the job") {
			t.Errorf("why: nothing to open before the first entry\nView:\n%s", view)
		}
	})
}

func TestAppOpensTheLogOfTheMarkedRow(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenRun, Style: report.Letters}), 100, 24)
	for _, ev := range []events.Event{startedEvent("zzz-a"), startedEvent("zzz-b"), jobLogEvent("zzz-a", "alpha-line"), jobLogEvent("zzz-b", "beta-line")} {
		a, _ = send(t, a, eventMsg{ev})
	}
	a, _ = send(t, a, keyDown)
	a, cmd := send(t, a, keyO)
	if a.active != ScreenRun {
		t.Fatalf("why: the screen switches on openLogMsg, not on the key\nactive = %d, want %d", a.active, ScreenRun)
	}
	a, _ = send(t, a, drain(t, cmd))
	if a.active != ScreenJob {
		t.Fatalf("why: ADR-0324 D2 o on Run opens the Job screen\nactive = %d, want %d", a.active, ScreenJob)
	}
	text := strings.Join(bodyOf(a), "\n")
	if !strings.Contains(text, "beta-line") || strings.Contains(text, "alpha-line") {
		t.Errorf("why: ADR-0324 D2 the Log tab of the marked job is shown\nbody:\n%s", text)
	}
	if !strings.Contains(text, "zzz-b  status: running  instance 1/1") {
		t.Errorf("why: the header names the marked job\nbody:\n%s", text)
	}

	a, _ = send(t, a, keyDown)
	a, _ = send(t, a, keyTab)
	a, _ = send(t, a, keyTab)
	a, cmd = send(t, a, keyO)
	if got := drain(t, cmd); got != (openLogMsg{name: "zzz-b"}) {
		t.Errorf("why: ADR-0278 input goes to the active screen only, so down on Job left the Run selection alone\no produced %v, want openLogMsg{zzz-b}", got)
	}
}
