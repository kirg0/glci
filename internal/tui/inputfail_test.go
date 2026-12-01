package tui

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

func statusEvent(status, id string, fixes ...events.Fix) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeCheckResult, TS: fixedTS, Data: events.CheckResult{
		ID: id, Group: "C", Severity: "block", Status: status, Detail: "zzz detail of " + id, Fixes: fixes,
	}}
}

func rowsOf(t *testing.T, s screen) []inputRow {
	t.Helper()
	in, ok := s.(inputScreen)
	if !ok {
		t.Fatalf("the form is %T, want inputScreen", s)
	}

	return in.rows
}

func TestInputFormOffersTheStrategyChoiceOfAFailedCheck(t *testing.T) {
	t.Parallel()

	fix := choiceFixOf(choiceField, "zzz failure")
	for _, status := range []string{"fail", "needs_input"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()

			s := choiceForm(t, false, statusEvent(status, "zzz.c1", fix))

			if rows := rowsOf(t, s); len(rows) != 1 || !rows[0].choice {
				t.Fatalf("rows = %+v, want exactly one choice row (ADR-0352)", rows)
			}
			view := s.View(100, 40)
			for _, want := range []string{"zzz shown address", "zzz failure", "Zzz path menu", "Zzz pair menu", "Zzz none menu", "Zzz optional menu"} {
				if !strings.Contains(view, want) {
					t.Errorf("view lacks %q:\n%s", want, view)
				}
			}
			s, _ = drive(t, s, keyEnter, keyDown)
			s = typeText(t, s, "abc")

			want := Answer{Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "abc"}}}
			if diff := cmp.Diff(want, answerOf(t, s)); diff != "" {
				t.Errorf("answer (-want +got):\n%s", diff)
			}
		})
	}
}

func TestInputFormShowsOnlyTheChoiceOfAFailedCheck(t *testing.T) {
	t.Parallel()

	value := fieldFix(events.FixPromptValue, "input:zzz", "Zzz input label", events.StoreSession)
	secret := fieldFix(events.FixPromptSecret, "zzz_secret", "Zzz secret label", events.StoreSession)
	choice := choiceFixOf(choiceField, "zzz failure")
	tests := []struct {
		name   string
		why    string
		fixes  []events.Fix
		rows   int
		shown  []string
		hidden []string
	}{
		{name: "a value field alone", why: "ADR-0297: inc.inputs at Fail gets no field", fixes: []events.Fix{value}, rows: 0, hidden: []string{"Zzz input label"}},
		{name: "a secret field alone", why: "only a choice survives a fail", fixes: []events.Fix{secret}, rows: 0, hidden: []string{"Zzz secret label"}},
		{name: "no fix at all", why: "a failed check without a fix is no form row", fixes: nil, rows: 0},
		{
			name: "a value field and a choice", why: "the choice stays, the value goes", fixes: []events.Fix{value, choice}, rows: 1,
			shown: []string{"zzz shown address", "Zzz path menu"}, hidden: []string{"Zzz input label"},
		},
		{
			name: "a choice and a value field", why: "the order of the fixes does not matter", fixes: []events.Fix{choice, secret, value}, rows: 1,
			shown: []string{"zzz shown address"}, hidden: []string{"Zzz input label", "Zzz secret label"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := newForm(t, statusEvent("fail", "zzz.c1", tt.fixes...))

			if got := len(rowsOf(t, s)); got != tt.rows {
				t.Errorf("rows = %d, want %d (%s)", got, tt.rows, tt.why)
			}
			view := s.View(100, 40)
			for _, want := range tt.shown {
				if !strings.Contains(view, want) {
					t.Errorf("view lacks %q (%s):\n%s", want, tt.why, view)
				}
			}
			for _, bad := range tt.hidden {
				if strings.Contains(view, bad) {
					t.Errorf("view shows %q (%s):\n%s", bad, tt.why, view)
				}
			}
		})
	}
}

func TestInputFormTakesNoRowFromAResultThatIsNeitherFailedNorAsking(t *testing.T) {
	t.Parallel()

	fix := choiceFixOf(choiceField, "zzz failure")
	for _, status := range []string{"pass", "warn", "skip", "running", ""} {
		t.Run("status "+status, func(t *testing.T) {
			t.Parallel()

			s := newForm(t, statusEvent(status, "zzz.c1", fix))

			if rows := rowsOf(t, s); len(rows) != 0 {
				t.Errorf("rows = %+v, want none: only fail and needs_input reach the form", rows)
			}
		})
	}
}

func TestInputFormLeavesTheFixesOfTheEventAsTheyWere(t *testing.T) {
	t.Parallel()

	fixes := []events.Fix{
		fieldFix(events.FixPromptValue, "input:zzz", "Zzz input label", events.StoreSession),
		choiceFixOf(choiceField, "zzz failure"),
	}
	want := []string{events.FixPromptValue, events.FixPromptChoice}

	newForm(t, statusEvent("fail", "zzz.c1", fixes...))

	got := []string{fixes[0].Kind, fixes[1].Kind}
	if len(fixes) != 2 || !cmp.Equal(want, got) {
		t.Errorf("fix kinds after the form took the event = %v over %d fixes, want %v: other screens read the same event", got, len(fixes), want)
	}
}
