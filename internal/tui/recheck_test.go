package tui

import (
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func typedKey(r rune) tea.Msg { return tea.KeyPressMsg{Code: r, Text: string(r)} }

func answersOf(cmds ...tea.Cmd) []answersMsg {
	var out []answersMsg
	for _, c := range cmds {
		for _, m := range collect(c, time.Second) {
			if a, ok := m.(answersMsg); ok {
				out = append(out, a)
			}
		}
	}

	return out
}

func formAnswers(t *testing.T, s screen) []Answer {
	t.Helper()
	in, ok := s.(inputScreen)
	if !ok {
		t.Fatalf("the form is %T, want inputScreen", s)
	}

	return in.answers()
}

func TestInputLeaveSendsAnswersOnlyWhenValuesChanged(t *testing.T) {
	t.Parallel()
	steps := []struct {
		name string
		keys []tea.Msg
		want []Answer
		why  string
	}{
		{"first typed value", append(append([]tea.Msg{keyEnter}, typed("abc")...), keyEsc), []Answer{{Store: "zzz-store", Field: "f-zzz-one", Value: "abc"}}, "ADR-0294 D2: a new value is sent when the field is left"},
		{"leave again untouched", []tea.Msg{keyEnter, keyEsc}, nil, "ADR-0294 D4: the same set must not start another recheck"},
		{"edit then revert", []tea.Msg{keyEnter, typedKey('d'), keyBackspace, keyEsc}, nil, "ADR-0294 D4: an edit that restores the sent set is no change"},
		{"edit", []tea.Msg{keyEnter, typedKey('d'), keyEsc}, []Answer{{Store: "zzz-store", Field: "f-zzz-one", Value: "abcd"}}, "ADR-0294 D2: a changed value is sent again"},
	}
	s := newForm(t, valueField("A", "zzz.a1", "block", "zzz-one"))
	for _, st := range steps {
		var cmds []tea.Cmd
		s, cmds = drive(t, s, st.keys...)
		got := answersOf(cmds...)
		var want []answersMsg
		if st.want != nil {
			want = []answersMsg{{answers: st.want}}
		}
		if diff := cmp.Diff(want, got, cmp.AllowUnexported(answersMsg{})); diff != "" {
			t.Errorf("step %q: messages (-want +got):\n%s\nwhy: %s", st.name, diff, st.why)
		}
		if capturing(t, s) {
			t.Errorf("step %q: the form still captures keys after leaving\nwhy: leaving ends input mode", st.name)
		}
	}
}

func TestInputEnterOnLastFieldLeavesAndSends(t *testing.T) {
	t.Parallel()
	s := newForm(t, valueField("A", "zzz.a1", "block", "zzz-one"), valueField("A", "zzz.a2", "block", "zzz-two"))
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, "aaa")
	s, cmds := drive(t, s, keyEnter)
	if got := answersOf(cmds...); len(got) != 0 || !capturing(t, s) {
		t.Fatalf("why: control, enter on a non-last field moves on and sends nothing\nmessages = %v, capturing = %v", got, capturing(t, s))
	}
	s = typeText(t, s, "bbb")
	s, cmds = drive(t, s, keyEnter)
	want := []answersMsg{{answers: []Answer{
		{Store: "zzz-store", Field: "f-zzz-one", Value: "aaa"},
		{Store: "zzz-store", Field: "f-zzz-two", Value: "bbb"},
	}}}
	if diff := cmp.Diff(want, answersOf(cmds...), cmp.AllowUnexported(answersMsg{})); diff != "" {
		t.Errorf("why: ADR-0294 D2: enter on the last field leaves the form and sends every filled value\nmessages (-want +got):\n%s", diff)
	}
	if capturing(t, s) {
		t.Error("why: leaving ends input mode\nthe form still captures keys")
	}
}

func TestInputAnswersAreSortedAndNonEmpty(t *testing.T) {
	t.Parallel()
	evs := []events.Event{
		needInput("A", "zzz.a1", "block", "d", fieldFix(events.FixPromptValue, "f-b", "zzz-b", "zzz-b")),
		needInput("A", "zzz.a2", "warn", "d", fieldFix(events.FixPromptValue, "f-z", "zzz-z", "zzz-a")),
		needInput("A", "zzz.a3", "info", "d", fieldFix(events.FixPromptValue, "f-a", "zzz-a", "zzz-a")),
		needInput("A", "zzz.a4", "info", "d", fieldFix(events.FixPromptValue, "f-empty", "zzz-e", "zzz-a")),
	}
	s := newForm(t, evs...)
	view := s.View(100, 40)
	if p := positions(t, view, "zzz-b", "zzz-z", "zzz-a", "zzz-e"); !slices.IsSorted(p) {
		t.Fatalf("why: the display order must differ from the (store, field) order, or sorting is not exercised\nview:\n%s", view)
	}
	for _, v := range []string{"v1", "v2", "v3"} {
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, v)
		s, _ = drive(t, s, keyEsc, keyDown)
	}
	want := []Answer{
		{Store: "zzz-a", Field: "f-a", Value: "v3"},
		{Store: "zzz-a", Field: "f-z", Value: "v2"},
		{Store: "zzz-b", Field: "f-b", Value: "v1"},
	}
	first := formAnswers(t, s)
	if diff := cmp.Diff(want, first); diff != "" {
		t.Errorf("why: ADR-0294 D4: answers are the non-empty values ordered by (Store, Field)\nanswers (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(first, formAnswers(t, s)); diff != "" {
		t.Errorf("why: two calls over the same form must agree\n%s", diff)
	}
}

func TestInputRowsSurviveRecheck(t *testing.T) {
	t.Parallel()
	need := valueField("A", "zzz.a1", "block", "zzz-one")
	s := newForm(t, need)
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, "abc")
	s, _ = drive(t, s, keyEsc)
	want := []Answer{{Store: "zzz-store", Field: "f-zzz-one", Value: "abc"}}

	s, _ = drive(t, s, rerunMsg{})
	s, _ = feed(t, s, need)

	if diff := cmp.Diff(want, formAnswers(t, s)); diff != "" {
		t.Errorf("why: ADR-0294 D8: form rows and their values live through a recheck\nanswers (-want +got):\n%s", diff)
	}
	if got := owner(t, s.View(100, 40), []string{"zzz-one"}, "abc"); got != "zzz-one" {
		t.Errorf("why: ADR-0294 D8: the typed value is still shown under its row\nowner = %q", got)
	}
	s, cmds := drive(t, s, keyEnter, keyEsc)
	if got := answersOf(cmds...); len(got) != 0 {
		t.Errorf("why: ADR-0294 D8: the sent set survives too, so leaving untouched starts no second recheck\nmessages = %v", got)
	}
	_, cmds = drive(t, s, keyEnter, typedKey('d'), keyEsc)
	if got := answersOf(cmds...); len(got) != 1 {
		t.Errorf("why: control, a real edit after the recheck is still sent\nmessages = %v", got)
	}
}

func TestChecksScreenStartsFreshOnRerun(t *testing.T) {
	t.Parallel()
	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 200, 100)
	s, _ = feed(t, s, planned(), result("A", "zzz.a1", "fail", "block"), finished())
	old := linesOf(s.View(200, 100))

	s, _ = drive(t, s, rerunMsg{})
	s, _ = feed(t, s, planned(), result("A", "zzz.a2", "pass", "block"), finished())

	var fresh screen = newChecksScreen(report.Symbols, report.NoColor, false)
	fresh = sized(t, fresh, 200, 100)
	fresh, _ = feed(t, fresh, planned(), result("A", "zzz.a2", "pass", "block"), finished())
	want := linesOf(fresh.View(200, 100))
	if diff := cmp.Diff(want, linesOf(s.View(200, 100))); diff != "" {
		t.Errorf("why: ADR-0294 D4: a recheck replaces the Checks lines, none of the old run stays\nlines (-fresh screen +rerun screen):\n%s", diff)
	}
	if cmp.Equal(old, want) {
		t.Error("why: the two runs must differ, or the test proves nothing")
	}
}

type recheckProbe struct {
	calls  [][]Answer
	queue  []chan events.Event
	handed []<-chan events.Event
}

func (p *recheckProbe) recheck(a []Answer) <-chan events.Event {
	p.calls = append(p.calls, a)
	ch := p.queue[len(p.calls)-1]
	p.handed = append(p.handed, ch)

	return ch
}

func newProbe(n int) *recheckProbe {
	p := &recheckProbe{}
	for range n {
		p.queue = append(p.queue, make(chan events.Event, 4))
	}

	return p
}

func bare(typ events.Type) events.Event {
	return events.Event{Schema: events.Schema, Type: typ, TS: fixedTS}
}

func rerunsSeen(fs []*fakeScreen) int {
	n := 0
	for _, m := range fs[0].msgs() {
		if _, ok := m.(rerunMsg); ok {
			n++
		}
	}

	return n
}

func TestAnswersWithoutRecheckChangeNothing(t *testing.T) {
	t.Parallel()
	ss, fs := fakes(wantTitles...)
	a := newAppWith(Options{Start: ScreenInput}, ss)

	a, cmd := send(t, a, answersMsg{answers: []Answer{{Store: "session", Field: "ZZZ", Value: "v"}}})
	if a.active != ScreenInput || cmd != nil || rerunsSeen(fs) != 0 {
		t.Errorf("why: ADR-0294 D5: --non-interactive passes no Recheck, and the form stays\nactive = %d, cmd nil = %v, reruns = %d", a.active, cmd == nil, rerunsSeen(fs))
	}
}

func TestAnswersStartRecheckOnChecksScreen(t *testing.T) {
	t.Parallel()
	p := newProbe(1)
	ss, fs := fakes(wantTitles...)
	a := newAppWith(Options{Start: ScreenInput, Recheck: p.recheck}, ss)
	given := []Answer{{Store: "session", Field: "ZZZ", Value: "v"}}
	p.queue[0] <- bare(events.TypeChecksPlanned)

	a, cmd := send(t, a, answersMsg{answers: given})

	if diff := cmp.Diff([][]Answer{given}, p.calls); diff != "" {
		t.Errorf("why: ADR-0294 D4: the answers go to Recheck as they are\ncalls (-want +got):\n%s", diff)
	}
	if a.active != ScreenChecks {
		t.Errorf("why: ADR-0294 D4: the screen switches to Checks\nactive = %d, want %d", a.active, ScreenChecks)
	}
	var got []tea.Msg
	for _, m := range collect(cmd, time.Second) {
		if _, ok := m.(eventMsg); ok {
			got = append(got, m)
		}
	}
	if diff := cmp.Diff([]tea.Msg{eventMsg{bare(events.TypeChecksPlanned)}}, got); diff != "" {
		t.Errorf("why: ADR-0294 D4: the new channel is read at once when no run is being read\nmessages (-want +got):\n%s", diff)
	}
	if n := rerunsSeen(fs); n != 1 {
		t.Errorf("why: ADR-0294 D4: every screen is told the run starts over\nrerunMsg seen %d times, want 1", n)
	}
}

func TestRecheckChannelIsReadOnlyAfterTheCurrentOneCloses(t *testing.T) {
	t.Parallel()
	p := newProbe(2)
	old := make(chan events.Event, 4)
	ss, fs := fakes(wantTitles...)
	a := newAppWith(Options{Start: ScreenInput, Events: old, Recheck: p.recheck}, ss)
	p.queue[0] <- bare(events.TypeChecksPlanned)
	p.queue[1] <- bare(events.TypeChecksFinished)

	a, cmd := send(t, a, answersMsg{answers: []Answer{{Store: "session", Field: "ZZZ", Value: "1"}}})
	if a.active != ScreenChecks {
		t.Errorf("why: ADR-0294 D4: the screen switches at once, before the old run ends\nactive = %d", a.active)
	}
	if cmd != nil || rerunsSeen(fs) != 0 {
		t.Fatalf("why: ADR-0294 D4: the old run is still being read, so the new channel waits\ncmd nil = %v, reruns = %d", cmd == nil, rerunsSeen(fs))
	}
	a, cmd = send(t, a, answersMsg{answers: []Answer{{Store: "session", Field: "ZZZ", Value: "2"}}})
	if cmd != nil || len(p.calls) != 2 {
		t.Fatalf("why: ADR-0294 D4: a second answer set queues behind the first\ncmd nil = %v, Recheck calls = %d", cmd == nil, len(p.calls))
	}

	oldEv := bare(events.TypeRunStarted)
	a, _ = send(t, a, eventMsg{oldEv})
	if got := rerunsSeen(fs); got != 0 {
		t.Fatalf("why: an old event does not switch the stream\nreruns = %d", got)
	}
	if a.events == p.handed[0] {
		t.Fatal("why: ADR-0294 D4: the channel is not switched while the old one is open\nthe app reads the new channel")
	}
	a, _ = send(t, a, eventMsg{pipelineDoneEvent("failed", 4)})

	a, cmd = send(t, a, streamDoneMsg{})
	if n := rerunsSeen(fs); n != 1 {
		t.Fatalf("why: ADR-0294 D4: the first queued channel is taken once the old one closed\nreruns = %d, want 1", n)
	}
	if a.events != p.handed[0] {
		t.Fatal("why: ADR-0294 D4: the queue is FIFO, the first answer set's channel comes first\nthe app reads another channel")
	}
	first := collect(cmd, time.Second)
	if !slices.ContainsFunc(first, func(m tea.Msg) bool { e, ok := m.(eventMsg); return ok && e.Type == events.TypeChecksPlanned }) {
		t.Errorf("why: the first recheck's events are read\nmessages = %v", first)
	}
	for _, m := range first {
		if e, ok := m.(eventMsg); ok && e.Type == events.TypeRunStarted {
			t.Error("why: no event of the old run reaches the screens after the switch")
		}
	}

	a, _ = send(t, a, streamDoneMsg{})
	if a.events != p.handed[1] || rerunsSeen(fs) != 2 {
		t.Errorf("why: ADR-0294 D4: the second queued channel follows the first\nsecond channel read = %v, reruns = %d, want true, 2", a.events == p.handed[1], rerunsSeen(fs))
	}
	_, cmd = send(t, a, streamDoneMsg{})
	if cmd != nil {
		t.Error("why: nothing queued, nothing to read\nthe last close produced a command")
	}
}
