package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/events"
)

const menuFooter = "↑ previous option · ↓ next option · tab next field · shift+tab previous field · enter done · esc discard"

func TestInputMenuFooter(t *testing.T) {
	t.Parallel()

	a := sizedApp(t, newApp(Options{Start: ScreenInput}), 200, 30)
	a, _ = send(t, a, eventMsg{strategyEvent()})
	a, _ = send(t, a, eventMsg{valueField("C", "zzz.v1", "warn", "zzz-after")})
	a, _ = send(t, a, keyEnter)
	if got := footerOf(a); got != menuFooter {
		t.Errorf("why: ADR-0471 D10\nfooter = %q\nwant     %q", got, menuFooter)
	}
	a, _ = send(t, a, keyTab)
	if got, want := footerOf(a), "tab/enter next field · shift+tab previous field · esc done"; got != want {
		t.Errorf("why: ADR-0471 D10: a text field keeps its footer\nfooter = %q\nwant     %q", got, want)
	}
}

func TestInputMenuEscSendsNoPick(t *testing.T) {
	t.Parallel()

	session := events.Fix{Kind: events.FixPromptChoice, Field: "zzz_host", Label: "zzz host", Hint: "zzz", Store: "session",
		Choices: []events.FixChoice{{Value: "allow", Label: "Zzz allow", Hint: "zzz", Fields: []events.FixField{}}}}
	tests := []struct {
		name  string
		event events.Event
	}{
		{"a strategy for config.yml", strategyEvent()},
		{"a host allowed", needInput("B", "zzz.c1", "block", "zzz", session)},
		{"Apply", statusEvent("warn", "zzz.c1", actionFix())},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			picked, _ := drive(t, newForm(t, tc.event), keyEnter, keyDown, keyDown, keyDown)
			if got := formAnswers(t, picked); len(got) != 1 {
				t.Fatalf("setup: down picks, answers = %+v", got)
			}
			_, cmds := drive(t, picked, keyEnter)
			if got := answersSent(cmds); len(got) != 1 {
				t.Fatalf("control: enter sends the pick, sent = %+v", got)
			}

			s, cmds := drive(t, picked, keyEsc)

			if got := answersSent(cmds); len(got) != 0 {
				t.Errorf("why: ADR-0471 D11: esc sends no pick\nsent %+v", got)
			}
			if got := formAnswers(t, s); len(got) != 0 || capturing(t, s) {
				t.Errorf("why: ADR-0471 D11: the row is as it was and input is left\nanswers = %+v, capturing = %v", got, capturing(t, s))
			}
			if view := s.View(100, 40); strings.Contains(view, "(x)") {
				t.Errorf("view still shows a pick:\n%s", view)
			}
		})
	}
}

func TestInputMenuEscKeepsTheEditsOfOtherFields(t *testing.T) {
	t.Parallel()

	s := newForm(t, strategyEvent(), valueField("C", "zzz.v1", "warn", "zzz-after"))
	s, _ = drive(t, s, keyEnter, keyTab)
	s = typeText(t, s, "abc")
	s, _ = drive(t, s, keyShiftTab, keyDown)

	_, cmds := drive(t, s, keyEsc)

	want := [][]Answer{{{Store: "zzz-store", Field: "f-zzz-after", Value: "abc"}}}
	if diff := cmp.Diff(want, answersSent(cmds)); diff != "" {
		t.Errorf("why: ADR-0471 D11: the other edit is sent, the menu pick is not (-want +got):\n%s", diff)
	}
}

func secondMenu() events.Event {
	return needInput("B", "zzz.c2", "warn", "zzz", choiceFixOf("includes.remote:zzz-two", "zzz"))
}

func TestInputMenuEscUndoesEveryMenu(t *testing.T) {
	t.Parallel()

	down3 := []tea.Msg{keyDown, keyDown, keyDown}
	tests := []struct {
		name string
		why  string
		keys []tea.Msg
	}{
		{"pick, shift+tab, tab", "coming back to a row is no new start", slices.Concat([]tea.Msg{keyTab, keyTab, keyTab, keyTab}, down3, []tea.Msg{keyShiftTab, keyTab})},
		{"a pick in both menus", "the menu left behind goes too", slices.Concat(down3, []tea.Msg{keyTab}, down3)},
		{"pick, then esc from the other menu", "only the focus moved", slices.Concat(down3, []tea.Msg{keyTab})},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s, _ := drive(t, newForm(t, strategyEvent(), secondMenu()), keyEnter)
			s, _ = drive(t, s, tc.keys...)
			if got := formAnswers(t, s); len(got) == 0 {
				t.Fatalf("setup: nothing is picked before esc: %s", s.View(100, 40))
			}

			s, cmds := drive(t, s, keyEsc)

			if got := answersSent(cmds); len(got) != 0 || capturing(t, s) {
				t.Errorf("why: ADR-0471 D11: %s\nsent %+v, capturing = %v", tc.why, got, capturing(t, s))
			}
			if got := formAnswers(t, s); len(got) != 0 {
				t.Errorf("why: ADR-0471 D11: %s\nanswers = %+v", tc.why, got)
			}
		})
	}
}

func TestInputMenuEscUndoesAMenuThatArrivedWhileTyping(t *testing.T) {
	t.Parallel()

	s, _ := drive(t, newForm(t, strategyEvent()), keyEnter, keyDown, keyDown, keyDown)
	s, _ = feed(t, s, secondMenu())
	s, _ = drive(t, s, keyTab, keyDown, keyDown, keyDown)
	if got := formAnswers(t, s); len(got) != 2 {
		t.Fatalf("setup: answers = %+v, want a pick in both menus", got)
	}

	s, cmds := drive(t, s, keyEsc)

	if got := answersSent(cmds); len(got) != 0 {
		t.Errorf("why: ADR-0471 D11: a menu that appeared during the input goes back too\nsent %+v", got)
	}
	if got := formAnswers(t, s); len(got) != 0 {
		t.Errorf("answers = %+v", got)
	}
}

func TestInputMenuEscKeepsASentPickAndSendsTheTextEdit(t *testing.T) {
	t.Parallel()

	first := Answer{Store: "config", Field: choiceField, Value: "zz_none"}
	s := newForm(t, strategyEvent(), secondMenu(), valueField("C", "zzz.v1", "info", "zzz-after"))
	s, cmds := drive(t, s, keyEnter, keyDown, keyDown, keyDown, keyEnter)
	if diff := cmp.Diff([][]Answer{{first}}, answersSent(cmds)); diff != "" {
		t.Fatalf("setup: the first send (-want +got):\n%s", diff)
	}

	s, _ = drive(t, s, keyEnter, keyDown, keyTab, keyDown, keyDown, keyDown, keyTab)
	s = typeText(t, s, "abc")
	s, _ = drive(t, s, keyShiftTab)
	_, cmds = drive(t, s, keyEsc)

	want := [][]Answer{{first, {Store: "zzz-store", Field: "f-zzz-after", Value: "abc"}}}
	byField := cmpopts.SortSlices(func(a, b Answer) bool { return a.Field < b.Field })
	if diff := cmp.Diff(want, answersSent(cmds), byField); diff != "" {
		t.Errorf("why: ADR-0471 D11: menus go back to the sent pick, the text edit goes (-want +got):\n%s", diff)
	}
}

func TestInputEscOnATextFieldSendsEverything(t *testing.T) {
	t.Parallel()

	s := newForm(t, strategyEvent(), valueField("C", "zzz.v1", "warn", "zzz-after"))
	s, _ = drive(t, s, keyEnter, keyDown, keyDown, keyDown, keyTab)
	s = typeText(t, s, "abc")

	_, cmds := drive(t, s, keyEsc)

	want := [][]Answer{{
		{Store: "config", Field: choiceField, Value: "zz_none"},
		{Store: "zzz-store", Field: "f-zzz-after", Value: "abc"},
	}}
	byField := cmpopts.SortSlices(func(a, b Answer) bool { return a.Field < b.Field })
	if diff := cmp.Diff(want, answersSent(cmds), byField); diff != "" {
		t.Errorf("why: ADR-0471 D11: esc on a text field ends the input and sends all (-want +got):\n%s", diff)
	}
}

func TestInputMenuEscRestoresTheSentPick(t *testing.T) {
	t.Parallel()

	s, _ := drive(t, newForm(t, strategyEvent()), keyEnter, keyDown, keyTab)
	s = typeText(t, s, "a.yml")
	s, cmds := drive(t, s, keyEnter)
	sent := formAnswers(t, s)
	if len(answersSent(cmds)) != 1 || len(sent) != 1 {
		t.Fatalf("setup: sent = %+v, answers = %+v", answersSent(cmds), sent)
	}
	shown := s.View(100, 40)

	s, cmds = drive(t, s, keyEnter, keyDown, keyEsc)

	if got := answersSent(cmds); len(got) != 0 {
		t.Errorf("why: ADR-0471 D11: nothing changed, nothing is sent\nsent %+v", got)
	}
	if diff := cmp.Diff(sent, formAnswers(t, s)); diff != "" {
		t.Errorf("why: ADR-0471 D11: the sent pick and its field come back (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(shown, s.View(100, 40)); diff != "" {
		t.Errorf("view (-before +after):\n%s", diff)
	}
}

func TestInputMenuEscDoesNotBringBackADroppedMove(t *testing.T) {
	t.Parallel()

	s := pickMove(t, newForm(t, leakEvent(moveHint)), "ZZZ_A")
	s, cmds := drive(t, s, keyEnter)
	if len(answersSent(cmds)) != 1 {
		t.Fatalf("setup: the move was not sent")
	}
	s, _ = drive(t, s, keyEnter)
	s = rerun(t, s, leakEvent(moveHint))
	assertDropped(t, "setup: the run refused the move while input is on its row", s, movedNote)

	s, cmds = drive(t, s, keyEsc)

	assertDropped(t, "ADR-0471 D11: esc does not bring a refused move back", s, movedNote)
	if got := answersSent(cmds); len(got) != 0 {
		t.Errorf("sent %+v", got)
	}

	s, _ = drive(t, s, keyEnter, keyDown, keyEsc)
	assertDropped(t, "ADR-0471 D11: the note of the refusal comes back too", s, movedNote)
}

func TestInitScreenArrowsScrollWhileAsked(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := initApp(t, 40, 8)
	for i := range 20 {
		a = sendAll(t, a, initLine(fmt.Sprintf("line-%02d", i)))
	}
	a = sendAll(t, a, r.ask("zzz-prompt: ", false))
	for range 40 {
		a = sendAll(t, a, keyUp)
	}
	if !strings.Contains(viewText(a), "line-00") {
		t.Fatalf("why: ADR-0471 D10: up scrolls the ribbon while a question is open\n%s", viewText(a))
	}
	a = sendAll(t, a, keyJ, keyK)
	if got := string(fieldRunes(t, a)); got != "jk" || !strings.Contains(viewText(a), "line-00") {
		t.Errorf("why: ADR-0471 D10: j and k are the answer, not a scroll\nfield = %q\n%s", got, viewText(a))
	}
	a = sendAll(t, a, keyDown)
	if strings.Contains(viewText(a), "line-00") {
		t.Errorf("down does not scroll back:\n%s", viewText(a))
	}
}

func TestInitFooterWhileAsked(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 100, 8), r.ask("zzz-prompt: ", false))
	footer := footerOf(a)
	for _, want := range []string{"↑ scroll up", "↓ scroll down", "enter send"} {
		if !strings.Contains(footer, want) {
			t.Errorf("why: ADR-0471 D10: the footer names %q\nfooter = %q", want, footer)
		}
	}
	if strings.Contains(footer, "/k") || strings.Contains(footer, "/j") {
		t.Errorf("why: ADR-0471 D10: letters give text and are no hint\nfooter = %q", footer)
	}
}
