package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

const (
	moveField   = "includes[0].headers.X-T"
	movedNote   = "not done: the reason is on the Checks screen"
	ruledNote   = "the include rules may have changed: check the address and pick it again"
	moveHint    = "zzz move hint: config.yml:6"
	moveLabel   = "zzz move label"
	strategyTag = "zzz shown address"
)

func moveFixOf(hint string) events.Fix {
	return events.Fix{Kind: events.FixPromptChoice, Field: moveField, Label: moveLabel, Hint: hint, Store: events.StoreSecrets, Choices: []events.FixChoice{
		{Value: "move", Label: "Zzz move", Hint: "zzz", Fields: []events.FixField{{Field: "name", Label: "Zzz secret name", Required: true}}},
		{Value: "keep", Label: "Zzz keep", Hint: "zzz", Fields: []events.FixField{}},
	}}
}

func failedEvent(id string, fixes ...events.Fix) events.Event {
	return statusEvent("fail", id, fixes...)
}

func leakEvent(hint string) events.Event { return failedEvent("sec.leak", moveFixOf(hint)) }

func strategyEvent() events.Event {
	return needInput("B", "zzz.c1", "block", "zzz detail", choiceFixOf(choiceField, "zzz failure"))
}

func moveAnswerOf(name string) Answer {
	return Answer{Store: "secrets", Field: moveField, Value: "move", Fields: []AnswerField{{Field: "name", Value: name}}}
}

// Picks move on the focused row and types the name, without leaving
func pickMove(t *testing.T, s screen, name string) screen {
	t.Helper()
	s, _ = drive(t, s, keyEnter, keyDown)

	return typeText(t, s, name)
}

func answersSent(cmds []tea.Cmd) [][]Answer {
	var out [][]Answer
	for _, m := range answersOf(cmds...) {
		out = append(out, m.answers)
	}

	return out
}

func rerun(t *testing.T, s screen, evs ...events.Event) screen {
	t.Helper()
	s, _ = drive(t, s, rerunMsg{})
	s, _ = feed(t, s, evs...)

	return s
}

func assertDropped(t *testing.T, why string, s screen, note string) {
	t.Helper()
	if got := formAnswers(t, s); len(got) != 0 {
		t.Errorf("why: %s\nthe pick is still there: %+v", why, got)
	}
	view := s.View(100, 40)
	if !strings.Contains(view, note) {
		t.Errorf("why: %s\nview lacks %q:\n%s", why, note, view)
	}
}

func TestInputMoveIsNotSentWithoutAName(t *testing.T) {
	t.Parallel()

	for name, leave := range map[string]tea.KeyPressMsg{"esc": keyEsc, "enter": keyEnter} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newForm(t, leakEvent(moveHint))
			s, _ = drive(t, s, keyEnter, keyDown)

			s, cmds := drive(t, s, leave)

			if got := answersSent([]tea.Cmd(cmds)); len(got) != 0 {
				t.Errorf("why: ADR-0463 D4: the name is required, %s must not move\nsent %+v", name, got)
			}
			if got := formAnswers(t, s); len(got) != 0 {
				t.Errorf("answers = %+v", got)
			}
		})
	}
}

func TestInputMoveIsDroppedWhenItsRunOffersItAgain(t *testing.T) {
	t.Parallel()

	s := pickMove(t, newForm(t, leakEvent(moveHint)), "ZZZ_A")
	s, cmds := drive(t, s, keyEnter)
	if diff := cmp.Diff([][]Answer{{moveAnswerOf("ZZZ_A")}}, answersSent(cmds)); diff != "" {
		t.Fatalf("setup: answers (-want +got):\n%s", diff)
	}

	// The same result of the run that is still going says nothing about the move
	s, _ = feed(t, s, leakEvent(moveHint))
	if diff := cmp.Diff([]Answer{moveAnswerOf("ZZZ_A")}, formAnswers(t, s)); diff != "" {
		t.Errorf("why: ADR-0463 D7: the drop waits for the run the move was sent to\n(-want +got):\n%s", diff)
	}
	s = rerun(t, s, leakEvent(moveHint))
	assertDropped(t, "ADR-0463 D7: offered again after its run, the pick goes", s, movedNote)
	s, _ = feed(t, s, leakEvent(moveHint))
	assertDropped(t, "a second section of the same run changes nothing", s, movedNote)

	s, _ = drive(t, s, keyEnter, keyDown)
	if strings.Contains(s.View(100, 40), movedNote) {
		t.Errorf("why: a new pick removes the note\n%s", s.View(100, 40))
	}
	_, cmds = drive(t, s, keyEnter)
	if diff := cmp.Diff([][]Answer{{moveAnswerOf("ZZZ_A")}}, answersSent(cmds)); diff != "" {
		t.Errorf("why: ADR-0463 D7: the name is kept and the same set is sent again\n(-want +got):\n%s", diff)
	}
}

func TestInputMoveKeepsWhatIsNotAMove(t *testing.T) {
	t.Parallel()

	keep := Answer{Store: "secrets", Field: moveField, Value: "keep"}
	s := newForm(t, leakEvent(moveHint))
	s, _ = drive(t, s, keyEnter, keyDown, keyDown, keyEnter)
	if diff := cmp.Diff([]Answer{keep}, formAnswers(t, s)); diff != "" {
		t.Fatalf("setup (-want +got):\n%s", diff)
	}
	s = rerun(t, s, leakEvent("zzz other hint"))
	if diff := cmp.Diff([]Answer{keep}, formAnswers(t, s)); diff != "" {
		t.Errorf("why: ADR-0463 D7: keep is not dropped\n(-want +got):\n%s", diff)
	}

	action := statusEvent("warn", "zzz.c2", actionFix())
	a := newForm(t, action)
	a, _ = drive(t, a, keyEnter, keyDown, keyEnter)
	a = rerun(t, a, action)
	if diff := cmp.Diff([]Answer{{Store: "secrets", Field: "@secrets_perms", Value: ActionApply}}, formAnswers(t, a)); diff != "" {
		t.Errorf("why: ADR-0463 D7: run_action is not dropped\n(-want +got):\n%s", diff)
	}
}

// The strategy row is above the move row: keyDown reaches the second one
func twoRows(t *testing.T) screen {
	t.Helper()
	s := newForm(t, strategyEvent(), leakEvent(moveHint))
	view := s.View(100, 40)
	if p := positions(t, view, strategyTag, moveLabel); p[0] > p[1] {
		t.Fatalf("setup: the move row is first:\n%s", view)
	}

	return s
}

func sendStrategy(t *testing.T, s screen) screen {
	t.Helper()
	s, cmds := drive(t, s, keyEnter, keyDown, keyDown, keyDown, keyEnter)
	want := [][]Answer{{{Store: "config", Field: choiceField, Value: "zz_none"}}}
	if diff := cmp.Diff(want, answersSent(cmds)); diff != "" {
		t.Fatalf("setup: strategy answers (-want +got):\n%s", diff)
	}
	s, _ = drive(t, s, keyDown)

	return s
}

func TestInputMovePickedButNotSentIsDroppedOnceRulesChanged(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, hint, why string }{
		{"the hint changed", "zzz move hint: config.yml:9", "the number of the include may have moved"},
		{"the hint is the same", moveHint, "the neighbor may sit on the same line with the same host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := sendStrategy(t, twoRows(t))
			s = pickMove(t, s, "ZZZ_A")

			s = rerun(t, s, leakEvent(tc.hint))

			if got := formAnswers(t, s); len(got) != 1 || got[0].Store != "config" {
				t.Errorf("why: %s\nthe move is still there: %+v", tc.why, got)
			}
			if view := s.View(100, 40); !strings.Contains(view, ruledNote) {
				t.Errorf("why: %s\nview:\n%s", tc.why, view)
			}
			s, cmds := drive(t, s, keyEnter)
			if got := answersSent(cmds); len(got) != 0 {
				t.Errorf("why: leaving must not send the dropped move\nsent %+v", got)
			}
			_, cmds = drive(t, s, keyEnter, keyDown, keyEnter)
			sent := answersSent(cmds)
			if len(sent) != 1 || len(sent[0]) != 2 {
				t.Fatalf("why: the pick made again is sent with its name\nsent %+v", sent)
			}
			if diff := cmp.Diff(moveAnswerOf("ZZZ_A"), sent[0][1]); diff != "" {
				t.Errorf("why: the name is kept (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("control: no strategy, same hint", func(t *testing.T) {
		t.Parallel()
		s := pickMove(t, newForm(t, leakEvent(moveHint)), "ZZZ_A")

		s = rerun(t, s, leakEvent(moveHint))

		if diff := cmp.Diff([]Answer{moveAnswerOf("ZZZ_A")}, formAnswers(t, s)); diff != "" {
			t.Errorf("why: nothing changed, the pick stays\n(-want +got):\n%s", diff)
		}
	})

	t.Run("the hint changed without a config answer", func(t *testing.T) {
		t.Parallel()
		s := pickMove(t, newForm(t, leakEvent(moveHint)), "ZZZ_A")

		s = rerun(t, s, leakEvent("zzz move hint: config.yml:9"))

		assertDropped(t, "the file was edited under the form", s, ruledNote)
	})
}

// A move that left in the same set as the strategy is applied before the rule, so it is not dropped by it
func TestInputMoveSentWithAStrategyIsJudgedByItsOwnRun(t *testing.T) {
	t.Parallel()

	s := sendStrategy(t, twoRows(t))
	s = pickMove(t, s, "ZZZ_A")
	s, cmds := drive(t, s, keyEnter)
	if len(answersSent(cmds)) != 1 {
		t.Fatalf("setup: the second set was not sent")
	}

	s = rerun(t, s, leakEvent("zzz move hint: config.yml:9"))

	if got := formAnswers(t, s); len(got) != 2 {
		t.Errorf("why: ADR-0463 D7: the move is on its way to the second run, the app judges it\nanswers = %+v", got)
	}
	s = rerun(t, s, leakEvent("zzz move hint: config.yml:9"))
	if got := formAnswers(t, s); len(got) != 1 || got[0].Store != "config" {
		t.Errorf("why: ADR-0463 D7: offered after its own run, the move goes\nanswers = %+v", got)
	}
	if view := s.View(100, 40); !strings.Contains(view, movedNote) {
		t.Errorf("view lacks %q:\n%s", movedNote, view)
	}
}
