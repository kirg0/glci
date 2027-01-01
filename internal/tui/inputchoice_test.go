package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

const choiceField = "includes.remote:zzz-match"

func zzzChoices() []events.FixChoice {
	return []events.FixChoice{
		{Value: "zz_path", Label: "Zzz path menu", Hint: "zzz path hint", Fields: []events.FixField{
			{Field: "zz_file", Label: "Zzz file", Hint: "zzz file hint", Required: true},
		}},
		{Value: "zz_pair", Label: "Zzz pair menu", Hint: "zzz pair hint", Fields: []events.FixField{
			{Field: "zz_first", Label: "Zzz first", Hint: "zzz first hint"},
			{Field: "zz_second", Label: "Zzz second", Hint: "zzz second hint"},
		}},
		{Value: "zz_none", Label: "Zzz none menu", Hint: "zzz none hint", Fields: []events.FixField{}},
		{Value: "zz_opt", Label: "Zzz optional menu", Hint: "zzz optional hint", Fields: []events.FixField{
			{Field: "zz_note", Label: "Zzz note", Hint: ""},
		}},
	}
}

func choiceFixOf(field, hint string) events.Fix {
	return events.Fix{Kind: events.FixPromptChoice, Field: field, Label: "zzz shown address", Hint: hint, Store: events.StoreConfig, Choices: zzzChoices()}
}

func choiceEvent(id string, fixes ...events.Fix) events.Event {
	return needInput("B", id, "block", "zzz detail of "+id, fixes...)
}

func choiceForm(t *testing.T, store bool, evs ...events.Event) screen {
	t.Helper()
	if len(evs) == 0 {
		evs = []events.Event{choiceEvent("zzz.c1", choiceFixOf(choiceField, "zzz failure"))}
	}

	return storeForm(t, store, evs...)
}

func answerOf(t *testing.T, s screen) Answer {
	t.Helper()
	got := formAnswers(t, s)
	if len(got) != 1 {
		t.Fatalf("form answers = %+v, want exactly one", got)
	}

	return got[0]
}

func TestInputChoiceRowShowsMenuAndFieldsOfThePick(t *testing.T) {
	t.Parallel()

	s := choiceForm(t, false)

	view := s.View(100, 40)
	for _, want := range []string{"zzz shown address", "zzz failure", "Zzz path menu", "zzz path hint", "Zzz pair menu", "Zzz none menu", "Zzz optional menu"} {
		if !strings.Contains(view, want) {
			t.Errorf("why: D5: the row shows the label, the hint and every variant\nview lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "(x)") {
		t.Errorf("why: D5: nothing is picked until a key picks it\nview:\n%s", view)
	}
	for _, hidden := range []string{"Zzz file", "Zzz first", "Zzz note"} {
		if strings.Contains(view, hidden) {
			t.Errorf("why: D5: fields show under the picked variant only\nview shows %q before a pick:\n%s", hidden, view)
		}
	}

	s, _ = drive(t, s, keyEnter, keyDown)
	view = s.View(100, 40)
	if !strings.Contains(view, "(x) Zzz path menu") {
		t.Errorf("why: D5: down picks the first variant\nview:\n%s", view)
	}
	if got := strings.Count(view, "(x)"); got != 1 {
		t.Errorf("why: D5: one variant is picked at a time\nview shows %d picks:\n%s", got, view)
	}
	if !strings.Contains(view, "Zzz file") || !strings.Contains(view, "required; zzz file hint") {
		t.Errorf("why: D5: the picked variant shows its fields, a required one marked\nview:\n%s", view)
	}
	if strings.Contains(view, "Zzz first") {
		t.Errorf("why: D5: the fields of another variant stay hidden\nview:\n%s", view)
	}
	at := positions(t, view, "(x) Zzz path menu", "Zzz file", "( ) Zzz pair menu")
	if !slices.IsSorted(at) {
		t.Errorf("why: D5: fields stand under the picked variant\npositions %v in view:\n%s", at, view)
	}
}

func TestInputChoiceArrowsPickWhileTyping(t *testing.T) {
	t.Parallel()

	pickedAfter := func(t *testing.T, keys ...tea.Msg) string {
		t.Helper()
		s := choiceForm(t, false)
		s, _ = drive(t, s, keyEnter)
		s, _ = drive(t, s, keys...)
		view := s.View(100, 40)
		for _, line := range strings.Split(view, "\n") {
			if i := strings.Index(line, "(x) "); i >= 0 {
				return strings.TrimSpace(strings.SplitN(line[i+4:], "  ", 2)[0])
			}
		}

		return ""
	}

	table := []struct {
		name string
		keys []tea.Msg
		want string
		why  string
	}{
		{"nothing yet", nil, "", "entering the row picks nothing"},
		{"down", []tea.Msg{keyDown}, "Zzz path menu", "down from nothing picks the first"},
		{"down down", []tea.Msg{keyDown, keyDown}, "Zzz pair menu", "down moves on"},
		{"down to the end and past it", []tea.Msg{keyDown, keyDown, keyDown, keyDown, keyDown}, "Zzz optional menu", "down stops at the last"},
		{"up from nothing", []tea.Msg{keyUp}, "Zzz optional menu", "up from nothing picks the last"},
		{"down down up", []tea.Msg{keyDown, keyDown, keyUp}, "Zzz path menu", "up moves back"},
		{"up at the first", []tea.Msg{keyDown, keyUp, keyUp}, "Zzz path menu", "up stops at the first"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := pickedAfter(t, c.keys...); got != c.want {
				t.Errorf("why: D5: %s\npicked = %q, want %q", c.why, got, c.want)
			}
		})
	}
}

func TestInputChoiceJAndKAreLettersWhileTyping(t *testing.T) {
	t.Parallel()

	s := choiceForm(t, false)
	s, _ = drive(t, s, keyEnter, keyDown)
	s = typeText(t, s, "jkq")

	a := answerOf(t, s)
	want := Answer{Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "jkq"}}}
	if diff := cmp.Diff(want, a); diff != "" {
		t.Errorf("why: D5: in input mode only the arrows pick; j, k and q are letters\nanswer (-want +got):\n%s", diff)
	}
}

func TestInputChoiceFilledNeedsAPickAndItsRequiredFields(t *testing.T) {
	t.Parallel()

	table := []struct {
		name  string
		keys  []tea.Msg
		text  string
		want  []Answer
		count string
		why   string
	}{
		{
			name: "no pick", keys: nil, want: nil, count: "1 to fill · 0 filled",
			why: "D5: filled needs a pick",
		},
		{
			name: "pick with a required field empty", keys: []tea.Msg{keyDown}, want: nil, count: "1 to fill · 0 filled",
			why: "D5: a required field must be non-empty",
		},
		{
			name: "pick with its required field filled", keys: []tea.Msg{keyDown}, text: "vendor/a.yml", count: "1 to fill · 1 filled",
			want: []Answer{{Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "vendor/a.yml"}}}},
			why:  "D5: Value is the picked variant, Fields carry the typed ones",
		},
		{
			name: "pick with no fields", keys: []tea.Msg{keyDown, keyDown, keyDown}, count: "1 to fill · 1 filled",
			want: []Answer{{Store: "config", Field: choiceField, Value: "zz_none"}},
			why:  "D5: a variant without fields is filled by the pick alone",
		},
		{
			name: "pick with an optional field empty", keys: []tea.Msg{keyUp}, count: "1 to fill · 1 filled",
			want: []Answer{{Store: "config", Field: choiceField, Value: "zz_opt"}},
			why:  "D5: an optional field may stay empty and is then left out",
		},
		{
			name: "pick with an optional field filled", keys: []tea.Msg{keyUp}, text: "zzz note", count: "1 to fill · 1 filled",
			want: []Answer{{Store: "config", Field: choiceField, Value: "zz_opt", Fields: []AnswerField{{Field: "zz_note", Value: "zzz note"}}}},
			why:  "D5: an optional field filled is sent",
		},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := choiceForm(t, false)
			s, _ = drive(t, s, keyEnter)
			s, _ = drive(t, s, c.keys...)
			if c.text != "" {
				s = typeText(t, s, c.text)
			}
			s, cmds := drive(t, s, keyEnter)

			if diff := cmp.Diff(c.want, formAnswers(t, s)); diff != "" {
				t.Errorf("why: %s\nanswers (-want +got):\n%s", c.why, diff)
			}
			sent := answersOf(cmds...)
			if (len(c.want) == 0) != (len(sent) == 0) {
				t.Errorf("why: %s\nleaving sent %d answer messages for %d answers", c.why, len(sent), len(c.want))
			}
			if view := s.View(100, 40); !strings.Contains(view, c.count) {
				t.Errorf("why: %s\nfooter lacks %q\nview:\n%s", c.why, c.count, view)
			}
		})
	}
}

func TestInputChoiceTabWalksTheFieldsOfThePick(t *testing.T) {
	t.Parallel()

	t.Run("tab and shift+tab stay inside the variant", func(t *testing.T) {
		t.Parallel()
		s := choiceForm(t, false)
		s, _ = drive(t, s, keyEnter, keyDown, keyDown)
		s = typeText(t, s, "aa")
		s, _ = drive(t, s, keyTab)
		s = typeText(t, s, "bb")
		s, _ = drive(t, s, keyShiftTab)
		s = typeText(t, s, "cc")

		want := Answer{Store: "config", Field: choiceField, Value: "zz_pair", Fields: []AnswerField{
			{Field: "zz_first", Value: "aacc"}, {Field: "zz_second", Value: "bb"},
		}}
		if diff := cmp.Diff(want, answerOf(t, s)); diff != "" {
			t.Errorf("why: D5: tab moves to the next field of the variant, shift+tab back\nanswer (-want +got):\n%s", diff)
		}
		if !capturing(t, s) {
			t.Error("why: D5: moving between fields keeps input mode\nCapturing = false")
		}
	})

	t.Run("tab on the last field goes to the next row", func(t *testing.T) {
		t.Parallel()
		s := choiceForm(t, false, choiceEvent("zzz.c1", choiceFixOf(choiceField, "zzz failure")), valueField("C", "zzz.v1", "warn", "zzz-after"))
		s, _ = drive(t, s, keyEnter, keyDown, keyDown, keyTab, keyTab)
		s = typeText(t, s, "vvv")

		if got := owner(t, s.View(100, 40), []string{"zzz shown address", "zzz-after"}, "vvv"); got != "zzz-after" {
			t.Errorf("why: D5: tab past the last field moves focus to the next row\nvalue landed under %q", got)
		}
		if diff := cmp.Diff([]AnswerField(nil), answerFields(formAnswers(t, s)[0])); diff != "" {
			t.Errorf("answer of the first row (-want +got):\n%s", diff)
		}
	})

	t.Run("shift+tab on the first field goes to the previous row", func(t *testing.T) {
		t.Parallel()
		s := choiceForm(t, false, valueField("A", "zzz.v1", "block", "zzz-before"), choiceEvent("zzz.c1", choiceFixOf(choiceField, "zzz failure")))
		s, _ = drive(t, s, keyDown, keyEnter, keyDown, keyShiftTab)
		s = typeText(t, s, "vvv")

		if got := owner(t, s.View(100, 40), []string{"zzz-before", "zzz shown address"}, "vvv"); got != "zzz-before" {
			t.Errorf("why: D5: shift+tab before the first field moves focus to the previous row\nvalue landed under %q", got)
		}
	})
}

func answerFields(a Answer) []AnswerField { return a.Fields }

func TestInputChoiceEnterAndEscLeave(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		leave tea.KeyPressMsg
		sends bool
	}{"enter": {keyEnter, true}, "esc": {keyEsc, false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := choiceForm(t, false, choiceEvent("zzz.c1", choiceFixOf(choiceField, "zzz failure")), valueField("C", "zzz.v1", "warn", "zzz-after"))
			s, _ = drive(t, s, keyEnter, keyDown, keyDown)
			s = typeText(t, s, "aa")

			s, cmds := drive(t, s, tc.leave)

			if capturing(t, s) {
				t.Errorf("why: D5: %s leaves input mode on a choice row, it does not advance\nCapturing = true", name)
			}
			sent := answersOf(cmds...)
			if !tc.sends {
				if len(sent) != 0 || len(formAnswers(t, s)) != 0 {
					t.Errorf("why: ADR-0471 D11: esc discards the pick and its field\nmessages = %d, answers = %+v", len(sent), formAnswers(t, s))
				}

				return
			}
			if len(sent) != 1 {
				t.Fatalf("why: D5: leaving sends the answers\nanswers messages = %d, want 1", len(sent))
			}
			want := []Answer{{Store: "config", Field: choiceField, Value: "zz_pair", Fields: []AnswerField{{Field: "zz_first", Value: "aa"}}}}
			if diff := cmp.Diff(want, sent[0].answers); diff != "" {
				t.Errorf("answers (-want +got):\n%s", diff)
			}
		})
	}
}

func TestInputChoiceAnswerCarriesNoFieldOfAnotherVariant(t *testing.T) {
	t.Parallel()

	s := choiceForm(t, false)
	s, _ = drive(t, s, keyEnter, keyDown)
	s = typeText(t, s, "zzz-typed-under-path")

	t.Log("control: the typed value is the answer while its variant is picked")
	if got := answerOf(t, s); len(got.Fields) != 1 || got.Fields[0].Value != "zzz-typed-under-path" {
		t.Fatalf("control: answer = %+v, want the typed field", got)
	}

	s, _ = drive(t, s, keyDown, keyDown)

	want := Answer{Store: "config", Field: choiceField, Value: "zz_none"}
	if diff := cmp.Diff(want, answerOf(t, s)); diff != "" {
		t.Errorf("why: D5: only the picked variant's fields are sent\nanswer (-want +got):\n%s", diff)
	}
	if view := s.View(100, 40); strings.Contains(view, "zzz-typed-under-path") {
		t.Errorf("why: D5: the fields of another variant are not shown\nview:\n%s", view)
	}
}

func TestInputChoiceOffersNoSaveKey(t *testing.T) {
	t.Parallel()

	enabled := func(s screen) bool {
		for _, b := range s.Keys() {
			if slices.Contains(b.Keys(), "s") {
				return b.Enabled()
			}
		}

		return false
	}

	t.Log("control: a savable value row of the same form offers the switch")
	control := storeForm(t, true, sessionEvent("zzz.a1", sessionFix(events.FixPromptValue, "ZZZ_V")))
	if view := control.View(100, 40); !strings.Contains(view, boxOff) || !enabled(control) {
		t.Fatalf("control: the value row shows no switch or leaves s disabled\nview:\n%s", view)
	}

	s := choiceForm(t, true)
	view := s.View(100, 40)
	if strings.Contains(view, "save to secrets.enc") || strings.Contains(view, "glci secrets set") {
		t.Errorf("why: D5: a choice row has no s switch\nview:\n%s", view)
	}
	if enabled(s) {
		t.Error("why: D5: the s binding is disabled on a choice row")
	}

	s, _ = drive(t, s, keyEnter, keyDown)
	s = typeText(t, s, "s")
	s, _ = drive(t, s, keyEnter)
	s, cmds := drive(t, s, keyS)
	if len(answersOf(cmds...)) != 0 {
		t.Error("why: D5: s sent answers on a choice row")
	}
	want := Answer{Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "s"}}}
	if diff := cmp.Diff(want, answerOf(t, s)); diff != "" {
		t.Errorf("why: D5: s in the field is a letter, and outside it does nothing\nanswer (-want +got):\n%s", diff)
	}
}

func TestInputChoiceSecondEventForTheFieldRefreshesTheHintAndKeepsThePick(t *testing.T) {
	t.Parallel()

	s := choiceForm(t, false)
	s, _ = drive(t, s, keyEnter, keyDown)
	s = typeText(t, s, "vendor/a.yml")
	s, _ = drive(t, s, keyEnter)

	s, _ = feed(t, s, choiceEvent("zzz.c1", choiceFixOf(choiceField, "zzz new failure")))

	view := s.View(100, 40)
	if !strings.Contains(view, "zzz new failure") || strings.Contains(view, "zzz failure  ") {
		t.Errorf("why: D5: the row shows the failure of the last run, not the one it was made for\nview:\n%s", view)
	}
	if got := strings.Count(view, "zzz shown address"); got != 1 {
		t.Errorf("why: D5: one row per field\nrow label shown %d times:\n%s", got, view)
	}
	want := Answer{Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "vendor/a.yml"}}}
	if diff := cmp.Diff(want, answerOf(t, s)); diff != "" {
		t.Errorf("why: D5: the pick and the typed fields survive a repeated event\nanswer (-want +got):\n%s", diff)
	}
}

func TestInputChoiceTwoIncludesAreTwoRows(t *testing.T) {
	t.Parallel()

	s := choiceForm(t, false, choiceEvent("zzz.c1",
		choiceFixOf("includes.remote:zzz-one", "zzz failure one"),
		choiceFixOf("includes.remote:zzz-two", "zzz failure two"),
	))
	s, _ = drive(t, s, keyEnter, keyDown)
	s = typeText(t, s, "one.yml")
	s, _ = drive(t, s, keyEnter, keyDown, keyEnter, keyDown, keyDown, keyDown)

	want := []Answer{
		{Store: "config", Field: "includes.remote:zzz-one", Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "one.yml"}}},
		{Store: "config", Field: "includes.remote:zzz-two", Value: "zz_none"},
	}
	if diff := cmp.Diff(want, formAnswers(t, s)); diff != "" {
		t.Errorf("why: D5: each include has its own pick\nanswers (-want +got):\n%s", diff)
	}
}

func TestInputChoiceDigestTellsPicksAndFieldsApart(t *testing.T) {
	t.Parallel()

	base := Answer{Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "a.yml"}}}
	variants := map[string]Answer{
		"another value":       {Store: "config", Field: choiceField, Value: "zz_pair", Fields: base.Fields},
		"another field value": {Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "b.yml"}}},
		"another field name":  {Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_other", Value: "a.yml"}}},
		"no fields":           {Store: "config", Field: choiceField, Value: "zz_path"},
		"a field boundary":    {Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_fil", Value: "ea.yml"}}},
	}
	if base.digest() != (Answer{Store: "config", Field: choiceField, Value: "zz_path", Fields: []AnswerField{{Field: "zz_file", Value: "a.yml"}}}).digest() {
		t.Fatal("control: equal answers have different digests")
	}
	for name, v := range variants {
		if v.digest() == base.digest() {
			t.Errorf("why: an answer that differs by %s must look changed, or the rewrite is never sent\ndigests are equal", name)
		}
	}
}

func TestInputChoiceUnchangedAnswerIsNotSentTwice(t *testing.T) {
	t.Parallel()

	s := choiceForm(t, false)
	s, _ = drive(t, s, keyEnter, keyDown)
	s = typeText(t, s, "a.yml")
	s, first := drive(t, s, keyEnter)
	if len(answersOf(first...)) != 1 {
		t.Fatalf("setup: the first leave sent %d answers messages, want 1", len(answersOf(first...)))
	}

	s, again := drive(t, s, keyEnter, keyEnter)
	if got := answersOf(again...); len(got) != 0 {
		t.Errorf("why: ADR-0294: an unchanged form is not sent again\nresent: %v", got)
	}

	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, "x")
	_, changed := drive(t, s, keyEnter)
	if got := answersOf(changed...); len(got) != 1 {
		t.Errorf("why: a changed field is sent\nanswers messages = %d, want 1", len(got))
	}
}

func TestAppWipeClearsTheFieldsOfAChoiceRow(t *testing.T) {
	t.Parallel()

	a := newApp(Options{Start: ScreenInput})
	a, _ = send(t, a, eventMsg{choiceEvent("zzz.c1", choiceFixOf(choiceField, "zzz failure"))})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 100, Height: 40})
	a, _ = send(t, a, keyEnter)
	a, _ = send(t, a, keyDown)
	for _, r := range "typed-in-choice" {
		a, _ = send(t, a, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	held := a.screens[ScreenInput].(inputScreen).rows[0].choices[0].inputs[0].field.value
	if string(held) != "typed-in-choice" {
		t.Fatalf("setup: the field holds %q", string(held))
	}

	a.wipe()

	if !slices.Equal(held, make([]rune, len(held))) {
		t.Errorf("why: ADR-0294 D7: leaving the program zeroes what the form still holds, a choice field included\nbuffer = %q", string(held))
	}
}
