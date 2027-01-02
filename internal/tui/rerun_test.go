package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func selectedEvent(jobs ...events.SelectedJob) events.Event {
	return runEvent(events.TypeJobsSelected, events.JobsSelected{Jobs: jobs})
}

func picked(names ...string) events.Event {
	jobs := make([]events.SelectedJob, len(names))
	for i, n := range names {
		jobs[i] = events.SelectedJob{Name: n, Stage: "zzz-stage"}
	}

	return selectedEvent(jobs...)
}

func runView(s screen) []string { return runLines(s, 120, 30) }

func runRows(s screen) [][]string {
	var out [][]string
	lines := runView(s)
	if len(lines) < 2 {
		return nil
	}
	for _, l := range lines[2:] {
		out = append(out, runCells(l))
	}

	return out
}

func TestRunScreenDrawsEverySelectedJobAtOnce(t *testing.T) {
	t.Parallel()
	selected := selectedEvent(
		events.SelectedJob{Name: "zzz-b", Stage: "build"},
		events.SelectedJob{Name: "zzz-a", Stage: "test"},
		events.SelectedJob{Name: "zzz-m", Stage: "deploy", AwaitsManual: true},
	)
	tests := []struct {
		name string
		evs  []events.Event
		head string
		want [][]string
		why  string
	}{
		{
			"nothing started", nil, "phase: checks",
			[][]string{{"zzz-b", "WAITING", "build"}, {"zzz-a", "WAITING", "test"}, {"zzz-m", "MANUAL", "deploy"}},
			"every selected job has a row in the order of the event, attempt, duration and exit code empty",
		},
		{
			"a start keeps the place", []events.Event{checksDoneEvent(), startedEvent("zzz-a")}, "phase: running · running 1, waiting 1, manual 1",
			[][]string{{"zzz-b", "WAITING", "build"}, {"zzz-a", "RUNNING", "1", "test"}, {"zzz-m", "MANUAL", "deploy"}},
			"job_started does not move the row",
		},
		{
			"names outside the selection", []events.Event{checksDoneEvent(), startedEvent("zzz-new"), endedEvent("zzz-t", "resolved_not_run", 0, 0)},
			"phase: running · resolved_not_run 1, running 1, waiting 2, manual 1",
			[][]string{{"zzz-b", "WAITING", "build"}, {"zzz-a", "WAITING", "test"}, {"zzz-m", "MANUAL", "deploy"}, {"zzz-new", "RUNNING", "1"}, {"zzz-t", "RESOLVED_NOT_RUN"}},
			"an unknown name goes to the end",
		},
		{
			"success leaves what never started as not run", []events.Event{checksDoneEvent(), startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 5), pipelineDoneEvent("success", 0)},
			"pipeline success, exit code 0 · success 1, manual 1, not run 1",
			[][]string{{"zzz-b", "NOT RUN", "build"}, {"zzz-a", "SUCCESS", "1", "5ms", "test"}, {"zzz-m", "MANUAL", "deploy"}},
			"waiting ends with the pipeline, manual stays",
		},
		{
			"cancel leaves what never started as not run", []events.Event{checksDoneEvent(), startedEvent("zzz-a"), endedEvent("zzz-a", "canceled", 130, 5), pipelineDoneEvent("canceled", 3)},
			"pipeline canceled, exit code 3 · canceled 1, manual 1, not run 1",
			[][]string{{"zzz-b", "NOT RUN", "build"}, {"zzz-a", "CANCELED", "1", "5ms", "test"}, {"zzz-m", "MANUAL", "deploy"}},
			"the same after a cancel",
		},
		{
			"all statuses in the header order", []events.Event{
				checksDoneEvent(), picked("zzz-s", "zzz-f", "zzz-c", "zzz-r"),
				startedEvent("zzz-s"), endedEvent("zzz-s", "success", 0, 1), startedEvent("zzz-f"), endedEvent("zzz-f", "failed", 2, 1),
				startedEvent("zzz-c"), endedEvent("zzz-c", "canceled", 130, 1), endedEvent("zzz-t", "resolved_not_run", 0, 0), startedEvent("zzz-r"),
			},
			"phase: running · success 1, failed 1, canceled 1, resolved_not_run 1, running 1, waiting 2, manual 1", nil,
			"the order of the header parts is fixed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := runFed(t, report.Letters, report.NoColor, 30, append([]events.Event{selected}, tt.evs...)...)
			if got := runView(s)[0]; got != tt.head {
				t.Errorf("why: %s\nheader = %q, want %q", tt.why, got, tt.head)
			}
			if tt.want == nil {
				return
			}
			if diff := cmp.Diff(tt.want, runRows(s)); diff != "" {
				t.Errorf("why: %s\nrows (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestRunScreenSymbolsOfUnstartedRows(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Symbols, report.NoColor, 30,
		selectedEvent(events.SelectedJob{Name: "zzz-w"}, events.SelectedJob{Name: "zzz-m", AwaitsManual: true}))
	want := [][]string{{"zzz-w", "○ waiting"}, {"zzz-m", "⏸ manual"}}
	if diff := cmp.Diff(want, runRows(s)); diff != "" {
		t.Errorf("why: SPEC §8.2 signs\nrows (-want +got):\n%s", diff)
	}
	s, _ = feed(t, s, pipelineDoneEvent("success", 0))
	want[0][1] = "○ not run"
	if diff := cmp.Diff(want, runRows(s)); diff != "" {
		t.Errorf("why: not run keeps the circle\nrows (-want +got):\n%s", diff)
	}
}

func TestRunScreenStageIsCutFirst(t *testing.T) {
	t.Parallel()
	s := runFed(t, report.Letters, report.NoColor, 10,
		selectedEvent(events.SelectedJob{Name: "zzz-a", Stage: "zzz-very-long-stage"}),
		startedEvent("zzz-a"), endedEvent("zzz-a", "failed", 77, 2000))
	full := runLines(s, 200, 10)[2]
	cut := runLines(s, len([]rune(full))-len("zzz-very-long-stage"), 10)[2]
	if !strings.Contains(full, "zzz-very-long-stage") || strings.Contains(cut, "zzz-very") || !strings.Contains(cut, "77") {
		t.Errorf("why: STAGE is the last column, a narrow window cuts it before the exit code\nfull = %q\ncut  = %q", full, cut)
	}
}

func TestRunScreenOOnAnUnstartedJob(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenRun, Style: report.Letters}), 120, 24)
	a = feedApp(t, a, append(knownJobs("zzz-a", "zzz-b"), picked("zzz-a", "zzz-b"))...)
	a, _ = send(t, a, keyDown)
	a, cmd := send(t, a, keyO)
	a, _ = send(t, a, drain(t, cmd))
	if a.active != ScreenJob {
		t.Fatalf("why: o opens Job from an unstarted row\nactive = %d", a.active)
	}
	if text := strings.Join(bodyOf(a), "\n"); !strings.Contains(text, "job has not run") {
		t.Errorf("why: the Log of an unstarted job says so\nbody:\n%s", text)
	}
}

func TestRunScreenWithoutRows(t *testing.T) {
	t.Parallel()
	const diagnostics = "pipeline failed, exit code 1 · no jobs ran, the diagnostics are on the Checks screen"
	tests := []struct {
		name string
		msgs []tea.Msg
		want []string
		why  string
	}{
		{"before the end", []tea.Msg{eventMsg{runStartedEvent()}}, []string{"phase: checks", "waiting for the first job"}, "the run is not over yet"},
		{"failed", []tea.Msg{eventMsg{runStartedEvent()}, eventMsg{pipelineDoneEvent("failed", 1)}}, []string{diagnostics}, "nothing will come, there is no body"},
		{"succeeded", []tea.Msg{eventMsg{runStartedEvent()}, eventMsg{pipelineDoneEvent("success", 0)}}, []string{"pipeline success, exit code 0 · no jobs ran"}, "no diagnostics to point to"},
		{"never started", []tea.Msg{streamDoneMsg{}}, []string{"the run did not start: the error is printed on exit"}, "the stream closed without a run"},
		{"broke off", []tea.Msg{eventMsg{runStartedEvent()}, streamDoneMsg{}}, []string{"the run broke off: the error is printed on exit"}, "a panic mid-run sends no pipeline_finished"},
		{"finished then closed", []tea.Msg{eventMsg{runStartedEvent()}, eventMsg{pipelineDoneEvent("success", 0)}, streamDoneMsg{}}, []string{"pipeline success, exit code 0 · no jobs ran"}, "the closed stream of a finished run changes nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := drive(t, runFed(t, report.Letters, report.NoColor, 10), tt.msgs...)
			if diff := cmp.Diff(tt.want, runLines(s, 120, 10)); diff != "" {
				t.Errorf("why: %s\nView (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestRunScreenBrokenRunLeavesNothingWaiting(t *testing.T) {
	t.Parallel()
	s, _ := drive(t, runFed(t, report.Letters, report.NoColor, 10, runStartedEvent(), picked("zzz-a")), streamDoneMsg{})
	want := []string{"zzz-a", "NOT RUN", "zzz-stage"}
	if diff := cmp.Diff([][]string{want}, runRows(s)); diff != "" {
		t.Errorf("why: nothing starts after the stream closed\nrows (-want +got):\n%s", diff)
	}
}

type rerunProbe struct {
	jobs  []string
	queue []chan events.Event
}

func newRerunProbe() *rerunProbe {
	p := &rerunProbe{}
	for range 3 {
		p.queue = append(p.queue, make(chan events.Event, 16))
	}

	return p
}

func (p *rerunProbe) rerun(job string) <-chan events.Event {
	p.jobs = append(p.jobs, job)

	return p.queue[len(p.jobs)-1]
}

func knownJobs(names ...string) []events.Event {
	resolved := events.PipelineResolved{Created: true, Stages: []string{"zzz-stage"}}
	for _, n := range names {
		resolved.Jobs = append(resolved.Jobs, events.ResolvedJob{Name: n, Stage: "zzz-stage", When: "on_success", Included: true, Needs: []string{}})
	}

	return []events.Event{treeEvent(resolved), jdEvent(func(name string) []events.JobShown {
		j := jobFixture(name, 0)
		j.Job, j.Total = name, 1

		return []events.JobShown{j}
	})}
}

func feedApp(t *testing.T, a app, evs ...events.Event) app {
	t.Helper()
	for _, ev := range evs {
		a, _ = send(t, a, eventMsg{ev})
	}

	return a
}

func finishedRun(t *testing.T, p *rerunProbe) app {
	t.Helper()
	a := sizedApp(t, newApp(Options{Start: ScreenRun, Style: report.Letters, Rerun: p.rerun}), 200, 30)

	return feedApp(t, a,
		runStartedEvent(), checksDoneEvent(), picked("zzz-a", "zzz-b"),
		startedEvent("zzz-a"), jobLogEvent("zzz-a", "a-old"), endedEvent("zzz-a", "failed", 1, 5),
		startedEvent("zzz-b"), jobLogEvent("zzz-b", "b-old"), endedEvent("zzz-b", "failed", 2, 5),
		pipelineDoneEvent("failed", 1))
}

func pressRepeat(t *testing.T, a app, k tea.KeyPressMsg) app {
	t.Helper()
	a, cmd := send(t, a, k)
	a, _ = send(t, a, drain(t, cmd))

	return a
}

func runBodyRows(a app) [][]string {
	var out [][]string
	lines := bodyOf(a)
	for _, l := range lines[min(2, len(lines)):] {
		if strings.TrimSpace(l) != "" {
			out = append(out, runCells(l))
		}
	}

	return out
}

func marked(a app) string {
	for _, l := range bodyOf(a) {
		if strings.HasPrefix(l, "> ") {
			return runCells(l)[0]
		}
	}

	return ""
}

func TestRerunKeysAreDeclaredByTheRunScreenAlone(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	for i, title := range wantTitles {
		a := newApp(Options{Start: ScreenID(i), Rerun: p.rerun})
		var got []string
		for _, b := range a.screens[i].Keys() {
			for _, k := range b.Keys() {
				if k == "r" || k == "R" {
					got = append(got, k)
				}
			}
		}
		want := []string(nil)
		if ScreenID(i) == ScreenRun {
			want = []string{"r", "R"}
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("why: only Run declares r and R, a stray key while reading a log starts nothing\n%s (-want +got):\n%s", title, diff)
		}
	}
	without := newApp(Options{Start: ScreenRun})
	for _, b := range without.screens[ScreenRun].Keys() {
		if slices.Contains(b.Keys(), "r") || slices.Contains(b.Keys(), "R") {
			t.Error("why: a command without Rerun declares neither key\nr or R is declared")
		}
	}
}

func TestRerunKeysWaitForTheEnd(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	a := sizedApp(t, newApp(Options{Start: ScreenRun, Rerun: p.rerun}), 200, 30)
	const globals = "tab next screen · shift+tab previous screen · i input · ? help · q quit"
	a = feedApp(t, a, runStartedEvent(), checksDoneEvent(), picked("zzz-a", "zzz-b"))
	for _, k := range []tea.KeyPressMsg{letter('r'), letter('R')} {
		_, cmd := send(t, a, k)
		if len(collect(cmd, time.Second)) != 0 {
			t.Errorf("why: off until pipeline_finished\n%s produced a command while running", k.String())
		}
	}
	if got, want := footerOf(a), "↑/k up · ↓/j down · o job log · "+globals; got != want {
		t.Errorf("footer while running = %q, want %q", got, want)
	}
	a = feedApp(t, a, pipelineDoneEvent("success", 0))
	if got, want := footerOf(a), "↑/k up · ↓/j down · o job log · r run again · R run job · "+globals; got != want {
		t.Errorf("why: SPEC §8.4 the hints after the end\nfooter = %q\nwant     %q", got, want)
	}
	empty := feedApp(t, sizedApp(t, newApp(Options{Start: ScreenRun, Rerun: p.rerun}), 200, 30), pipelineDoneEvent("failed", 1))
	if got, want := footerOf(empty), "r run again · "+globals; got != want {
		t.Errorf("why: with no rows there is no job for R\nfooter = %q, want %q", got, want)
	}
	if _, cmd := send(t, empty, letter('R')); len(collect(cmd, time.Second)) != 0 {
		t.Error("why: R with no rows does nothing\nit produced a command")
	}
}

func TestRerunKeysCallRerunOnce(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		keys []tea.KeyPressMsg
		want []string
		why  string
	}{
		{"r", []tea.KeyPressMsg{letter('r')}, []string{""}, "an empty job repeats the command line"},
		{"R", []tea.KeyPressMsg{keyDown, letter('R')}, []string{"zzz-b"}, "R names the marked job"},
		{"r twice", []tea.KeyPressMsg{letter('r'), letter('r')}, []string{""}, "a second press before the repeat starts adds nothing"},
		{"r then R", []tea.KeyPressMsg{letter('r'), letter('R')}, []string{""}, "the same for the other key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := newRerunProbe()
			a := finishedRun(t, p)
			var cmds []tea.Cmd
			for _, k := range tt.keys {
				var cmd tea.Cmd
				a, cmd = send(t, a, k)
				cmds = append(cmds, cmd)
			}
			for _, cmd := range cmds {
				for _, m := range collect(cmd, time.Second) {
					a, _ = send(t, a, m)
				}
			}
			if diff := cmp.Diff(tt.want, p.jobs); diff != "" {
				t.Errorf("why: %s\nRerun calls (-want +got):\n%s", tt.why, diff)
			}
			if a.active != ScreenRun {
				t.Errorf("why: a repeat stays on Run\nactive = %d", a.active)
			}
		})
	}
}

func TestRerunWaitsForTheStreamOfThePreviousRun(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	a := finishedRun(t, p)
	a.reading = true
	a, cmd := send(t, a, letter('r'))
	a, cmd = send(t, a, drain(t, cmd))
	if cmd != nil || len(a.pending) != 1 {
		t.Fatalf("why: the new channel waits until the current one closes\ncmd nil = %v, pending = %d", cmd == nil, len(a.pending))
	}
	a, _ = send(t, a, streamDoneMsg{})
	if len(a.pending) != 0 {
		t.Errorf("why: the closed stream takes the queued one\npending = %d", len(a.pending))
	}
	if got := bodyOf(a)[0]; got != "phase: checks" {
		t.Errorf("why: a closed stream followed by a queued run does not read as a broken run\nheader = %q", got)
	}
}

func TestRerunWithoutAChannelChangesNothing(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenRun, Rerun: func(string) <-chan events.Event { return nil }}), 200, 30)
	a = feedApp(t, a, picked("zzz-a"), startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 1), pipelineDoneEvent("success", 0))
	before := bodyOf(a)
	a, cmd := send(t, a, letter('r'))
	a, cmd = send(t, a, drain(t, cmd))
	if cmd != nil {
		t.Error("why: a refused repeat reads nothing\nUpdate returned a command")
	}
	if diff := cmp.Diff(before, bodyOf(a)); diff != "" {
		t.Errorf("why: a refused repeat changes no row\nbody (-before +after):\n%s", diff)
	}
}

func TestRerunAllStartsTheTableAgain(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		fresh events.Event
		want  string
		why   string
	}{
		{"same job", picked("zzz-x", "zzz-b", "zzz-a"), "zzz-b", "the cursor returns to the job of the same name"},
		{"job gone", picked("zzz-x", "zzz-y"), "zzz-x", "a job that is gone puts the cursor on the first row"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := newRerunProbe()
			a := finishedRun(t, p)
			a, _ = send(t, a, keyDown)
			a = pressRepeat(t, a, letter('r'))
			if diff := cmp.Diff([]string{"phase: checks", "waiting for the first job"}, trimmed(bodyOf(a))); diff != "" {
				t.Errorf("why: r drops the rows of the previous run\nbody (-want +got):\n%s", diff)
			}
			a = feedApp(t, a, runStartedEvent(), checksDoneEvent(), tt.fresh)
			if got := marked(a); got != tt.want {
				t.Errorf("why: %s\nmarked = %q, want %q", tt.why, got, tt.want)
			}
		})
	}
}

func trimmed(lines []string) []string {
	var out []string
	for _, l := range lines {
		if l = strings.TrimRight(l, " "); l != "" {
			out = append(out, l)
		}
	}

	return out
}

func TestRerunOneKeepsTheOtherRows(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	a := finishedRun(t, p)
	a = pressRepeat(t, a, letter('R'))
	want := [][]string{{"zzz-a", "FAILED (earlier run)", "1", "5ms", "1", "zzz-stage"}, {"zzz-b", "FAILED (earlier run)", "1", "5ms", "2", "zzz-stage"}}
	if diff := cmp.Diff(want, runBodyRows(a)); diff != "" {
		t.Errorf("why: every row is marked until jobs_selected takes it back\nrows (-want +got):\n%s", diff)
	}
	if got := bodyOf(a)[0]; got != "phase: checks" {
		t.Errorf("header = %q", got)
	}

	a = feedApp(t, a, runStartedEvent(), checksDoneEvent(), picked("zzz-a"))
	want = [][]string{{"zzz-a", "WAITING", "zzz-stage"}, {"zzz-b", "FAILED (earlier run)", "1", "5ms", "2", "zzz-stage"}}
	if diff := cmp.Diff(want, runBodyRows(a)); diff != "" {
		t.Errorf("why: only the selected rows are replaced\nrows (-want +got):\n%s", diff)
	}
	if got, want := bodyOf(a)[0], "phase: running · waiting 1"; strings.TrimRight(got, " ") != want {
		t.Errorf("why: the header does not count the earlier rows\nheader = %q, want %q", got, want)
	}

	a = feedApp(t, a, startedEvent("zzz-a"), endedEvent("zzz-a", "success", 0, 7), pipelineDoneEvent("success", 0))
	if got, want := bodyOf(a)[0], "pipeline success, exit code 0 · success 1"; strings.TrimRight(got, " ") != want {
		t.Errorf("why: the verdict counts the repeated run only\nheader = %q, want %q", got, want)
	}
	a, _ = send(t, a, keyDown)
	a, cmd := send(t, a, letter('R'))
	_, _ = send(t, a, drain(t, cmd))
	if diff := cmp.Diff([]string{"zzz-a", "zzz-b"}, p.jobs); diff != "" {
		t.Errorf("why: R works on an earlier row\nRerun calls (-want +got):\n%s", diff)
	}
}

func TestRerunOneStoppedByTheGateKeepsTheMarks(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	a := pressRepeat(t, finishedRun(t, p), letter('R'))
	a = feedApp(t, a, runStartedEvent(), checksDoneEvent(), pipelineDoneEvent("failed", 1))
	want := [][]string{{"zzz-a", "FAILED (earlier run)", "1", "5ms", "1", "zzz-stage"}, {"zzz-b", "FAILED (earlier run)", "1", "5ms", "2", "zzz-stage"}}
	if diff := cmp.Diff(want, runBodyRows(a)); diff != "" {
		t.Errorf("why: nothing was selected, every row stays from the earlier run\nrows (-want +got):\n%s", diff)
	}
	if got, want := strings.TrimRight(bodyOf(a)[0], " "), "pipeline failed, exit code 1 · no jobs ran, the diagnostics are on the Checks screen"; got != want {
		t.Errorf("header = %q, want %q", got, want)
	}
}

func TestRerunOneRestartsAnUnlistedEarlierRow(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	a := pressRepeat(t, finishedRun(t, p), letter('R'))
	a = feedApp(t, a, runStartedEvent(), checksDoneEvent(), startedEvent("zzz-b"))
	want := []string{"zzz-b", "RUNNING", "1", "zzz-stage"}
	if diff := cmp.Diff(want, runBodyRows(a)[1]); diff != "" {
		t.Errorf("why: a start on an earlier row begins at attempt 1\nrow (-want +got):\n%s", diff)
	}
}

func TestRerunOneForgetsOnlyTheSelectedLogs(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	a := pressRepeat(t, finishedRun(t, p), letter('R'))
	a = feedApp(t, a, runStartedEvent(), checksDoneEvent(), picked("zzz-a"), startedEvent("zzz-a"), jobLogEvent("zzz-a", "a-new"))
	log := func(a app, name string) []string {
		t.Helper()
		a, _ = send(t, a, openLogMsg{name: name})

		return trimmed(bodyOf(a))[2:]
	}
	if diff := cmp.Diff([]string{"a-new"}, log(a, "zzz-a")); diff != "" {
		t.Errorf("why: the repeated job starts a new log without an attempt marker\nlog (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"b-old", "finished: failed, exit code 2"}, log(a, "zzz-b")); diff != "" {
		t.Errorf("why: a job the repeat did not select keeps its log\nlog (-want +got):\n%s", diff)
	}
}

func TestRerunAllForgetsEveryLog(t *testing.T) {
	t.Parallel()
	p := newRerunProbe()
	a := pressRepeat(t, finishedRun(t, p), letter('r'))
	a = feedApp(t, a, append(knownJobs("zzz-a", "zzz-b"), runStartedEvent(), checksDoneEvent(), picked("zzz-a", "zzz-b"))...)
	for _, name := range []string{"zzz-a", "zzz-b"} {
		got, _ := send(t, a, openLogMsg{name: name})
		text := strings.Join(bodyOf(got), "\n")
		if strings.Contains(text, "-old") || !strings.Contains(text, "job has not run") {
			t.Errorf("why: r starts the logs again\nlog of %s:\n%s", name, text)
		}
	}
}

func TestJobScreenForgetGivesBackTheLogBudget(t *testing.T) {
	t.Parallel()
	s := jobFed(t, report.NoColor, 100, 20,
		startedEvent("zzz-a"), jobLogEvent("zzz-a", "one\ntwo"), startedEvent("zzz-b"), jobLogEvent("zzz-b", "three"))
	kept := s.(jobScreen).logs["zzz-b"].cost
	before := s.(jobScreen).stored
	s, _ = feed(t, s, picked("zzz-a"))
	js := s.(jobScreen)
	if kept == 0 || before <= kept {
		t.Fatalf("setup: both logs must cost something: stored = %d, kept = %d", before, kept)
	}
	if js.stored != kept {
		t.Errorf("why: the limit counts only the logs still held\nstored = %d, want %d", js.stored, kept)
	}
}

func TestChecksScreenSpinnerName(t *testing.T) {
	t.Parallel()
	frameOnly := func(line string) bool { return frameOf(line) != "" && len([]rune(line)) <= 2 }
	last := func(s screen) string {
		l := linesOf(s.View(100, 20))

		return strings.TrimSpace(l[len(l)-1])
	}
	fresh := func(evs ...events.Event) screen {
		var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
		s = sized(t, s, 100, 20)
		s, _ = feed(t, s, evs...)

		return s
	}
	if got := last(fresh(planned(), checkStarted("A", "zzz.a1"), result("A", "zzz.a2", "skip", "block"))); !frameOnly(got) {
		t.Errorf("why: any check_result ends the wait, a check skipped without a start included\nlast line = %q", got)
	}
	if got := last(fresh(planned(), checkStarted("A", "zzz.a1"), planned())); !frameOnly(got) {
		t.Errorf("why: checks_planned clears the name\nlast line = %q", got)
	}
	s := fresh(planned(), checkStarted("A", "zzz.a1"), runEvent(events.TypePipelineFinished, events.PipelineFinished{Status: "canceled", ExitCode: 3}))
	if got := last(s); frameOf(got) != "" {
		t.Errorf("why: pipeline_finished without checks_finished stops the spinner\nlast line = %q", got)
	}
	s = fresh(planned(), checkStarted("A", "zzz.a1"))
	s, _ = drive(t, s, streamDoneMsg{})
	if got := last(s); frameOf(got) != "" {
		t.Errorf("why: a closed stream stops the spinner\nlast line = %q", got)
	}
}

func TestChecksScreenSpinnerOfAnotherProfile(t *testing.T) {
	t.Parallel()
	started := runEvent(events.TypeCheckStarted, events.CheckStarted{ID: "zzz.b1", Group: "B", Profile: "zzz-b"})
	s := cpScreen(t, 100, cpStarted("zzz-a", events.ResolveRun), cpPlanned("zzz-a"), cpChecked("zzz-a"),
		cpStarted("zzz-b", events.ResolveRun), cpPlanned("zzz-b"), started)
	if view := cpView(s, 100); strings.Contains(view, "zzz.b1") {
		t.Errorf("why: the spinner of a profile that is not shown stays hidden\nview:\n%s", view)
	}
	s, _ = drive(t, s, cpSelect("zzz-b"))
	if view := cpView(s, 100); !strings.HasSuffix(view, "Configuration: zzz.b1") {
		t.Errorf("why: control, the selected profile shows the running check\nview:\n%s", view)
	}
}

func TestChecksScreenSpinnerLineIsNoRow(t *testing.T) {
	t.Parallel()
	evs := append([]events.Event{planned()}, numbered(30)...)
	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 100, 10)
	s, _ = feed(t, s, evs...)
	s, _ = drive(t, s, letter('f'))
	withoutSpinner := func(s screen) []string {
		l := linesOf(s.View(100, 10))

		return l[:len(l)-1]
	}
	before := withoutSpinner(s)
	s, _ = feed(t, s, checkStarted("A", "zzz.a99"))
	if diff := cmp.Diff(before, withoutSpinner(s)); diff != "" {
		t.Errorf("why: the spinner line is outside the list, cursor, filter and follow do not see it\nlines (-before +after):\n%s", diff)
	}
}

func TestJobScreenForgetLeavesTheEarlierValueAndItsSearchAlone(t *testing.T) {
	t.Parallel()
	before := jobFed(t, report.NoColor, 100, 20, startedEvent("zzz-a"), jobLogEvent("zzz-a", "zzz-hit\nother"))
	before, _ = drive(t, before, keyO, keySlash)
	before, _ = drive(t, before, append(typedText("zzz"), keyEnter)...)
	snapshot := before.View(100, 20)
	after, _ := feed(t, before, picked("zzz-a"))
	if got := before.View(100, 20); got != snapshot {
		t.Errorf("why: screens are values, forgetting writes into copies of the maps\n(-before +after):\n%s", cmp.Diff(snapshot, got))
	}
	after, _ = drive(t, after, letter('n'))
	if view := after.View(100, 20); strings.Contains(view, "zzz-hit") || !strings.Contains(view, "job has not run") && !strings.Contains(view, "waiting for the job") {
		t.Errorf("why: neither the log nor the matches of a forgotten job stay\nview:\n%s", view)
	}
}

func TestChecksRerunComesBackAfterARunThatNeverEnded(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Recheck: func([]Answer) <-chan events.Event { return nil }}), 200, 30)
	if strings.Contains(footerOf(a), "c rerun checks") {
		t.Fatal("setup: c is off before the run ends")
	}
	a, _ = send(t, a, streamDoneMsg{})
	if got := footerOf(a); !strings.Contains(got, "c rerun checks") {
		t.Errorf("why: a stream that closed without pipeline_finished does not lock c\nfooter = %q", got)
	}
}
