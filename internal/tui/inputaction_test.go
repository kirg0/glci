package tui

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

func actionFix() events.Fix {
	return events.Fix{Kind: events.FixRunAction, Field: "@secrets_perms", Label: "zzz action label", Hint: "zzz action hint", Store: events.StoreSecrets}
}

func TestInputFormRowsOfARunAction(t *testing.T) {
	t.Parallel()

	manual := fieldFix(events.FixManual, "zzz_place", "zzz manual label", events.StoreConfig)
	choice := choiceFixOf(choiceField, "zzz failure")

	tests := []struct {
		name   string
		why    string
		status string
		fixes  []events.Fix
		rows   int
		hidden []string
	}{
		{name: "warn with an action", why: "ADR-0459 D2: sec.perms warns and the form offers its action", status: "warn", fixes: []events.Fix{actionFix()}, rows: 1},
		{name: "needs_input with an action", why: "ADR-0459 D2: every fix of an asking result", status: "needs_input", fixes: []events.Fix{actionFix()}, rows: 1},
		{name: "warn with an action and a choice", why: "ADR-0459: at warn only run_action passes", status: "warn", fixes: []events.Fix{choice, actionFix()}, rows: 1, hidden: []string{"zzz shown address"}},
		{name: "warn with a choice alone", why: "ADR-0459: at warn a choice is no row", status: "warn", fixes: []events.Fix{choice}},
		{name: "warn with a step by hand", why: "ADR-0459 D7: manual never reaches the form", status: "warn", fixes: []events.Fix{manual}},
		{name: "fail with an action", why: "ADR-0459: at fail only a choice passes", status: "fail", fixes: []events.Fix{actionFix()}},
		{name: "pass with an action", why: "only fail, warn and needs_input reach the form", status: "pass", fixes: []events.Fix{actionFix()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := newForm(t, statusEvent(tt.status, "zzz.c1", tt.fixes...))

			if got := len(rowsOf(t, s)); got != tt.rows {
				t.Errorf("why: %s\nrows = %d, want %d", tt.why, got, tt.rows)
			}
			view := s.View(100, 40)
			for _, want := range []string{"zzz action label", "zzz action hint", "Apply"} {
				if shown := strings.Contains(view, want); shown != (tt.rows > 0) {
					t.Errorf("why: %s\n%q shown = %v:\n%s", tt.why, want, shown, view)
				}
			}
			for _, bad := range tt.hidden {
				if strings.Contains(view, bad) {
					t.Errorf("why: %s\nview shows %q:\n%s", tt.why, bad, view)
				}
			}
		})
	}
}

func TestInputFormRunsAnActionOnlyWhenPicked(t *testing.T) {
	t.Parallel()

	s := newForm(t, statusEvent("warn", "zzz.c1", actionFix()))
	if got := formAnswers(t, s); len(got) != 0 {
		t.Fatalf("why: ADR-0459 D2: without an action of the user check writes nothing\nanswers = %+v", got)
	}
	looked, _ := drive(t, s, keyEnter, keyEnter)
	if got := formAnswers(t, looked); len(got) != 0 {
		t.Errorf("why: opening the row and leaving it picks nothing\nanswers = %+v", got)
	}

	s, _ = drive(t, s, keyEnter, keyDown)

	want := Answer{Store: "secrets", Field: "@secrets_perms", Value: "apply"}
	if diff := cmp.Diff(want, answerOf(t, s)); diff != "" {
		t.Errorf("answer (-want +got):\n%s", diff)
	}
	if ActionApply != "apply" {
		t.Errorf("ActionApply = %q, want apply", ActionApply)
	}
}
