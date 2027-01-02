package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

var (
	keyEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	keyEsc   = tea.KeyPressMsg{Code: tea.KeyEscape}
	keyE     = tea.KeyPressMsg{Code: 'e', Text: "e"}
)

func fieldFix(kind, field, label, store string) events.Fix {
	return events.Fix{Kind: kind, Field: field, Label: label, Hint: "zzz hint", Store: store}
}

func needInput(group, id, severity, detail string, fixes ...events.Fix) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeCheckResult, TS: fixedTS, Data: events.CheckResult{
		ID: id, Group: group, Severity: severity, Status: "needs_input", Detail: detail, Fixes: fixes,
	}}
}

func valueField(group, id, severity, label string) events.Event {
	return needInput(group, id, severity, "zzz detail of "+id, fieldFix(events.FixPromptValue, "f-"+label, label, "zzz-store"))
}

func typeText(t *testing.T, s screen, text string) screen {
	t.Helper()
	msgs := make([]tea.Msg, 0, len(text))
	for _, r := range text {
		msgs = append(msgs, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	s, _ = drive(t, s, msgs...)

	return s
}

func newForm(t *testing.T, evs ...events.Event) screen {
	t.Helper()
	var s screen = newInputScreen()
	s, _ = feed(t, s, evs...)

	return sized(t, s, 100, 40)
}

func capturing(t *testing.T, s screen) bool {
	t.Helper()
	c, ok := s.(capturer)
	if !ok {
		t.Fatalf("why: ADR-0278 consequences: an input screen must be able to claim keys before the globals\n%T does not implement capturer", s)
	}

	return c.Capturing()
}

func positions(t *testing.T, view string, needles ...string) []int {
	t.Helper()
	out := make([]int, len(needles))
	for i, n := range needles {
		out[i] = strings.Index(view, n)
		if out[i] < 0 {
			t.Fatalf("view lacks %q\nview:\n%s", n, view)
		}
	}

	return out
}

func owner(t *testing.T, view string, labels []string, value string) string {
	t.Helper()
	at := positions(t, view, value)[0]
	pos := positions(t, view, labels...)
	got := ""
	best := -1
	for i, p := range pos {
		if p < at && p > best {
			best, got = p, labels[i]
		}
	}

	return got
}

func TestInputTitle(t *testing.T) {
	t.Parallel()
	if got := newInputScreen().Title(); got != "Input" {
		t.Errorf("why: SPEC §8.1 names the screen Input\nTitle = %q", got)
	}
}

func TestInputEmptyForm(t *testing.T) {
	t.Parallel()
	table := []struct {
		name string
		evs  []events.Event
		why  string
	}{
		{"no events", nil, "SPEC §5.8: nothing is asked when nothing is missing"},
		{"only passing checks", []events.Event{result("A", "zzz.a1", "pass", "block"), result("B", "zzz.b1", "fail", "warn")}, "only needs_input results make a form"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newForm(t, c.evs...)
			if got := s.View(100, 40); !strings.Contains(got, "Nothing to fill in") {
				t.Errorf("why: %s\nview:\n%s", c.why, got)
			}
			if capturing(t, s) {
				t.Errorf("why: a form without fields has nothing to capture keys for\nCapturing = true")
			}
			s, _ = drive(t, s, keyEnter)
			if capturing(t, s) {
				t.Errorf("why: enter on an empty form must not start text input\nCapturing = true")
			}
		})
	}
}

func TestInputFieldsFromFixKinds(t *testing.T) {
	t.Parallel()
	table := []struct {
		name  string
		kind  string
		field bool
		why   string
	}{
		{"prompt_value", events.FixPromptValue, true, "SPEC §5.8: a value prompt is a form field"},
		{"prompt_secret", events.FixPromptSecret, true, "SPEC §5.8: a secret prompt is a form field"},
		{"prompt_choice", events.FixPromptChoice, true, "SPEC §5.8: a choice prompt is a form field"},
		{"run_action", events.FixRunAction, true, "ADR-0459 D2: an action is a menu of one item, claimed as a choice is"},
		{"manual", events.FixManual, false, "ADR-0278: a manual step is not something to type into"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newForm(t, needInput("A", "zzz.a1", "block", "zzz detail", fieldFix(c.kind, "zzz-field", "zzz label", "zzz-store")))
			s, _ = drive(t, s, keyEnter)
			if got := capturing(t, s); got != c.field {
				t.Errorf("why: %s\nCapturing after enter = %v, want %v", c.why, got, c.field)
			}
		})
	}
}

func TestInputEnterKeysStartTyping(t *testing.T) {
	t.Parallel()
	for name, k := range map[string]tea.KeyPressMsg{"enter": keyEnter, "e": keyE} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newForm(t, valueField("A", "zzz.a1", "block", "zzz label"))
			if capturing(t, s) {
				t.Fatalf("why: navigation mode is the default\nCapturing = true before any key")
			}
			s, _ = drive(t, s, k)
			if !capturing(t, s) {
				t.Errorf("why: SPEC §8.4 enter/e enter text input\nCapturing = false after %s", name)
			}
		})
	}
}

func TestInputRowWithoutPromptFix(t *testing.T) {
	t.Parallel()
	table := []struct {
		name   string
		reason string
		detail string
		want   string
	}{
		{"detail", "zzz reason", "zzz detail text", "zzz detail text"},
		{"empty detail falls back to reason", "zzz reason text", "", "zzz reason text"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ev := events.Event{Schema: events.Schema, Type: events.TypeCheckResult, TS: fixedTS, Data: events.CheckResult{
				ID: "zzz.nofix", Group: "A", Severity: "block", Status: "needs_input", Reason: c.reason, Detail: c.detail,
			}}
			s := newForm(t, ev)
			view := s.View(100, 40)
			for _, w := range []string{"zzz.nofix", c.want} {
				if !strings.Contains(view, w) {
					t.Errorf("why: SPEC §5.8: a check that needs input without a prompt is still shown\nview lacks %q:\n%s", w, view)
				}
			}
			s, _ = drive(t, s, keyEnter)
			if capturing(t, s) {
				t.Errorf("why: a row without a prompt cannot take focus\nCapturing = true")
			}
		})
	}
}

func TestInputOrder(t *testing.T) {
	t.Parallel()
	table := []struct {
		name string
		evs  []events.Event
		want []string
		why  string
	}{
		{
			"block before warn",
			[]events.Event{valueField("A", "zzz.a1", "warn", "zzz-warn"), valueField("D", "zzz.d1", "block", "zzz-block")},
			[]string{"zzz-block", "zzz-warn"},
			"SPEC §5.8 / ADR-0010: blocking checks first, even from a later group",
		},
		{
			"group A before D",
			[]events.Event{valueField("D", "zzz.d1", "block", "zzz-d"), valueField("A", "zzz.a1", "block", "zzz-a")},
			[]string{"zzz-a", "zzz-d"},
			"SPEC §5.8: groups in order within one severity",
		},
		{
			"arrival order within a group",
			[]events.Event{valueField("B", "zzz.b1", "block", "zzz-first"), valueField("B", "zzz.b2", "block", "zzz-second")},
			[]string{"zzz-first", "zzz-second"},
			"ties keep the order of arrival",
		},
		{
			"all together",
			[]events.Event{
				valueField("E", "zzz.e1", "warn", "zzz-wE"),
				valueField("B", "zzz.b1", "warn", "zzz-wB"),
				valueField("D", "zzz.d1", "block", "zzz-bD"),
				valueField("A", "zzz.a1", "block", "zzz-bA1"),
				valueField("A", "zzz.a2", "block", "zzz-bA2"),
				valueField("A", "zzz.a3", "warn", "zzz-wA"),
			},
			[]string{"zzz-bA1", "zzz-bA2", "zzz-bD", "zzz-wA", "zzz-wB", "zzz-wE"},
			"block first, then A..E, then arrival",
		},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newForm(t, c.evs...)
			view := s.View(100, 40)
			pos := positions(t, view, c.want...)
			if !slices.IsSorted(pos) {
				t.Errorf("why: %s\nwant labels in order %v, positions %v\nview:\n%s", c.why, c.want, pos, view)
			}
		})
	}
}

func TestInputDedupByStoreAndField(t *testing.T) {
	t.Parallel()
	same := func(id, label string) events.Event {
		return needInput("A", id, "block", "d", fieldFix(events.FixPromptValue, "zzz-field", label, "zzz-store"))
	}
	other := needInput("A", "zzz.a3", "block", "d", fieldFix(events.FixPromptValue, "zzz-field", "zzz-other-store", "zzz-store-2"))
	s := newForm(t, same("zzz.a1", "zzz-first"), same("zzz.a2", "zzz-second"), other)
	view := s.View(100, 40)

	for _, want := range []string{"zzz-first", "zzz-other-store"} {
		if !strings.Contains(view, want) {
			t.Errorf("why: the first field of a (store, field) pair wins; a different store is another field\nview lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "zzz-second") {
		t.Errorf("why: a repeated (store, field) pair is asked once\nview:\n%s", view)
	}
	if !strings.Contains(view, "2 to fill") {
		t.Errorf("why: the footer counts deduplicated fields\nview:\n%s", view)
	}
}

func TestInputSecretNeverInView(t *testing.T) {
	t.Parallel()
	const secret = "s3cr3t"
	const plain = "zzz-visible-value"
	secretEv := needInput("A", "zzz.a1", "block", "zzz detail", fieldFix(events.FixPromptSecret, "zzz-secret", "zzz secret label", "zzz-store"))
	valueEv := valueField("A", "zzz.a2", "block", "zzz plain label")

	s := newForm(t, secretEv, valueEv)
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, secret)
	if !strings.Contains(s.View(100, 40), "1 filled") {
		t.Fatalf("why: the typed secret must reach the field before the absence in View proves anything\nview:\n%s", s.View(100, 40))
	}
	if strings.Contains(s.View(100, 40), secret) {
		t.Errorf("why: SPEC §8.4 / §24: a secret is never printed, while it is being typed\nview:\n%s", s.View(100, 40))
	}
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, plain)
	s, _ = drive(t, s, keyEsc)
	view := s.View(100, 40)
	if !strings.Contains(view, plain) {
		t.Errorf("why: control run: a non-secret value is shown\nview:\n%s", view)
	}
	if strings.Contains(view, secret) {
		t.Errorf("why: SPEC §8.4 / §24: a secret is never printed, after leaving input\nview:\n%s", view)
	}
}

func TestInputCapturingKeysStayInField(t *testing.T) {
	t.Parallel()
	a := newApp(Options{Start: ScreenInput})
	a, _ = send(t, a, eventMsg{valueField("A", "zzz.a1", "block", "zzz-label")})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 100, Height: 40})
	a, _ = send(t, a, keyEnter)

	a, cmd := send(t, a, keyQ)
	if hasQuit(cmd) {
		t.Errorf("why: ADR-0278: while typing, q is a letter, not quit")
	}
	a, _ = send(t, a, keyTab)
	if a.active != ScreenInput {
		t.Errorf("why: ADR-0278: while typing, tab does not switch screens\nactive = %d, want %d", a.active, ScreenInput)
	}
	a, _ = send(t, a, keyShiftTab)
	if a.active != ScreenInput {
		t.Errorf("why: ADR-0278: while typing, shift+tab does not switch screens\nactive = %d, want %d", a.active, ScreenInput)
	}
	if view := a.View().Content; !strings.Contains(view, "q") {
		t.Errorf("why: q must land in the field\nview:\n%s", view)
	}

	a, _ = send(t, a, keyEsc)
	a, cmd = send(t, a, keyQ)
	if !hasQuit(cmd) {
		t.Errorf("why: ADR-0278: after esc the global q quits again")
	}
	a, _ = send(t, a, keyTab)
	if a.active != ScreenTree {
		t.Errorf("why: ADR-0278: after esc tab switches to the next screen\nactive = %d, want %d", a.active, ScreenTree)
	}
}

func TestInputQLandsInValue(t *testing.T) {
	t.Parallel()
	s := newForm(t, valueField("A", "zzz.a1", "block", "zzz-label"))
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, "zzqzz")
	if view := s.View(100, 40); !strings.Contains(view, "zzqzz") {
		t.Errorf("why: ADR-0278: q typed in input mode is part of the value\nview:\n%s", view)
	}
}

func TestInputGlobalKeysWhenNavigating(t *testing.T) {
	t.Parallel()
	a := newApp(Options{Start: ScreenInput})
	a, _ = send(t, a, eventMsg{valueField("A", "zzz.a1", "block", "zzz-label")})

	_, cmd := send(t, a, keyQ)
	if !hasQuit(cmd) {
		t.Errorf("why: ADR-0278 D2: in navigation mode q is global")
	}
	a, _ = send(t, a, keyTab)
	if a.active != ScreenTree {
		t.Errorf("why: ADR-0278 D2: in navigation mode tab is global\nactive = %d, want %d", a.active, ScreenTree)
	}
}

func TestOnlyInputScreenCaptures(t *testing.T) {
	t.Parallel()
	a := newApp(Options{})
	for _, s := range a.screens {
		if c, ok := s.(capturer); ok && c.Capturing() {
			t.Errorf("why: no screen captures keys before a user asked for text input\n%s Capturing = true at start", s.Title())
		}
	}
	if _, ok := a.screens[ScreenInput].(capturer); !ok {
		t.Errorf("why: the Input screen is the capturer\n%T is not", a.screens[ScreenInput])
	}
}

func TestInputNavigationAndTyping(t *testing.T) {
	t.Parallel()
	labels := []string{"zzz-one", "zzz-two", "zzz-three"}
	evs := []events.Event{
		valueField("A", "zzz.a1", "block", labels[0]),
		valueField("A", "zzz.a2", "block", labels[1]),
		valueField("A", "zzz.a3", "block", labels[2]),
	}

	t.Run("first field has focus", func(t *testing.T) {
		t.Parallel()
		s := newForm(t, evs...)
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "vvv")
		if got := owner(t, s.View(100, 40), labels, "vvv"); got != labels[0] {
			t.Errorf("why: focus starts on the first field\nvalue landed under %q", got)
		}
	})

	table := []struct {
		name string
		move []tea.Msg
		want string
		why  string
	}{
		{"down", []tea.Msg{keyDown}, labels[1], "SPEC §8.4 down moves focus"},
		{"j", []tea.Msg{keyJ}, labels[1], "SPEC §8.4 j moves focus"},
		{"down down up", []tea.Msg{keyDown, keyDown, keyUp}, labels[1], "up moves back"},
		{"down down k", []tea.Msg{keyDown, keyDown, keyK}, labels[1], "k moves back"},
		{"j j", []tea.Msg{keyJ, keyJ}, labels[2], "focus reaches the last field"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newForm(t, evs...)
			s, _ = drive(t, s, c.move...)
			s, _ = drive(t, s, keyEnter)
			s = typeText(t, s, "vvv")
			if got := owner(t, s.View(100, 40), labels, "vvv"); got != c.want {
				t.Errorf("why: %s\nvalue landed under %q, want %q", c.why, got, c.want)
			}
		})
	}
}

func TestInputFieldSwitchingWhileTyping(t *testing.T) {
	t.Parallel()
	labels := []string{"zzz-one", "zzz-two", "zzz-three"}
	evs := []events.Event{
		valueField("A", "zzz.a1", "block", labels[0]),
		valueField("A", "zzz.a2", "block", labels[1]),
		valueField("A", "zzz.a3", "block", labels[2]),
	}

	t.Run("tab and enter advance, enter on the last field leaves input", func(t *testing.T) {
		t.Parallel()
		for name, next := range map[string]tea.KeyPressMsg{"tab": keyTab, "enter": keyEnter} {
			s := newForm(t, evs...)
			s, _ = drive(t, s, keyEnter)
			s = typeText(t, s, "aaa")
			s, _ = drive(t, s, next)
			s = typeText(t, s, "bbb")
			s, _ = drive(t, s, next)
			s = typeText(t, s, "ccc")
			view := s.View(100, 40)
			for i, v := range []string{"aaa", "bbb", "ccc"} {
				if got := owner(t, view, labels, v); got != labels[i] {
					t.Errorf("why: %s advances to the next field\n%q landed under %q, want %q", name, v, got, labels[i])
				}
			}
			if !capturing(t, s) {
				t.Errorf("why: %s on a non-last field stays in input mode\nCapturing = false", name)
			}
			s, _ = drive(t, s, next)
			if name == "enter" && capturing(t, s) {
				t.Errorf("why: enter on the last field leaves input mode\nCapturing = true")
			}
		}
	})

	t.Run("shift+tab goes back", func(t *testing.T) {
		t.Parallel()
		s := newForm(t, evs...)
		s, _ = drive(t, s, keyDown, keyEnter, keyShiftTab)
		s = typeText(t, s, "vvv")
		if got := owner(t, s.View(100, 40), labels, "vvv"); got != labels[0] {
			t.Errorf("why: shift+tab moves to the previous field\nvalue landed under %q, want %q", got, labels[0])
		}
	})

	t.Run("esc leaves input and keeps the value", func(t *testing.T) {
		t.Parallel()
		s := newForm(t, evs...)
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "kept")
		s, _ = drive(t, s, keyEsc)
		if capturing(t, s) {
			t.Errorf("why: esc leaves input mode\nCapturing = true")
		}
		if view := s.View(100, 40); !strings.Contains(view, "kept") {
			t.Errorf("why: esc keeps the typed value\nview:\n%s", view)
		}
	})
}

func TestInputFocusSurvivesResort(t *testing.T) {
	t.Parallel()
	labels := []string{"zzz-early", "zzz-late"}
	s := newForm(t, valueField("C", "zzz.c1", "warn", labels[1]))
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, "aaa")

	s, _ = feed(t, s, valueField("A", "zzz.a1", "block", labels[0]))
	s = typeText(t, s, "bbb")

	view := s.View(100, 40)
	if p := positions(t, view, labels...); !slices.IsSorted(p) {
		t.Fatalf("why: the new block field must sort first, or the test proves nothing\nview:\n%s", view)
	}
	if got := owner(t, view, labels, "aaabbb"); got != labels[1] {
		t.Errorf("why: ADR-0278 / SPEC §5.8: focus stays on the same field when events re-sort the form\n\"aaabbb\" landed under %q, want %q", got, labels[1])
	}
	if !capturing(t, s) {
		t.Errorf("why: a new event does not end input mode\nCapturing = false")
	}
}

func TestInputFooterCountsFilled(t *testing.T) {
	t.Parallel()
	s := newForm(t, valueField("A", "zzz.a1", "block", "zzz-one"), valueField("A", "zzz.a2", "block", "zzz-two"))
	if view := s.View(100, 40); !strings.Contains(view, "2 to fill · 0 filled") {
		t.Errorf("why: footer is \"<N> to fill · <M> filled\"\nview:\n%s", view)
	}
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, "a")
	s, _ = drive(t, s, keyEsc)
	if view := s.View(100, 40); !strings.Contains(view, "· 1 filled") {
		t.Errorf("why: one non-empty field counts as filled\nview:\n%s", view)
	}
	s, _ = drive(t, s, keyDown, keyEnter)
	s = typeText(t, s, "b")
	s, _ = drive(t, s, keyEsc)
	if view := s.View(100, 40); !strings.Contains(view, "· 2 filled") {
		t.Errorf("why: both fields filled\nview:\n%s", view)
	}
}

func TestInputKeysAreNavigationOnly(t *testing.T) {
	t.Parallel()
	a := newApp(Options{})
	s := a.screens[ScreenInput]
	var got []string
	for _, b := range s.Keys() {
		got = append(got, b.Keys()...)
	}
	for _, want := range []string{"up", "k", "down", "j", "enter", "e"} {
		if !slices.Contains(got, want) {
			t.Errorf("why: SPEC §8.4 navigation keys of Input\nKeys() lacks %q, has %v", want, got)
		}
	}
	for _, banned := range []string{"tab", "shift+tab", "q"} {
		if slices.Contains(got, banned) {
			t.Errorf("why: Keys() is navigation only; %q belongs to the globals or to input mode\nKeys() = %v", banned, got)
		}
	}
	if diff := cmp.Diff([]string(nil), duplicateKeys(a.globalKeys(), s.Keys())); diff != "" {
		t.Errorf("why: SPEC §8.4 no duplicates between global keys and Input keys (-want +got):\n%s", diff)
	}
}

func TestInputSecretWinsOverEarlierValuePrompt(t *testing.T) {
	t.Parallel()
	const secret = "s3cr3t"
	valueFirst := needInput("A", "zzz.a1", "block", "d", fieldFix(events.FixPromptValue, "zzz-field", "zzz-label", "zzz-store"))
	secretLater := needInput("A", "zzz.a2", "block", "d", fieldFix(events.FixPromptSecret, "zzz-field", "zzz-label-2", "zzz-store"))

	s := newForm(t, valueFirst, secretLater)
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, secret)
	view := s.View(100, 40)
	if !strings.Contains(view, "1 filled") {
		t.Fatalf("why: the typed value must reach the field before the absence in View proves anything\nview:\n%s", view)
	}
	if strings.Contains(view, secret) {
		t.Errorf("why: SPEC §24: one secret prompt for a (store, field) makes the field secret, whichever came first\nview:\n%s", view)
	}
	s, _ = drive(t, s, keyEsc)
	if view := s.View(100, 40); strings.Contains(view, secret) {
		t.Errorf("why: SPEC §24: the field stays masked after leaving input\nview:\n%s", view)
	}
}

func TestInputFooterHintsFollowMode(t *testing.T) {
	t.Parallel()
	a := newApp(Options{Start: ScreenInput})
	a, _ = send(t, a, eventMsg{valueField("A", "zzz.a1", "block", "zzz-label")})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 300, Height: 40})

	lastLine := func(a app) string {
		lines := strings.Split(a.View().Content, "\n")

		return lines[len(lines)-1]
	}
	globals := []string{"tab next screen", "shift+tab previous screen", "q quit"}

	nav := lastLine(a)
	for _, g := range globals {
		if !strings.Contains(nav, g) {
			t.Errorf("why: control run: navigation mode shows the global hints\nfooter lacks %q: %q", g, nav)
		}
	}

	a, _ = send(t, a, keyEnter)
	typing := lastLine(a)
	for _, g := range globals {
		if strings.Contains(typing, g) {
			t.Errorf("why: ADR-0278: the globals do not fire while typing, so the footer must not offer them\nfooter has %q: %q", g, typing)
		}
	}
	if !strings.Contains(typing, "esc") {
		t.Errorf("why: ADR-0278: esc is the way out of input mode and the footer must say so\nfooter = %q", typing)
	}

	a, _ = send(t, a, keyEsc)
	for _, g := range globals {
		if !strings.Contains(lastLine(a), g) {
			t.Errorf("why: leaving input restores the global hints\nfooter lacks %q: %q", g, lastLine(a))
		}
	}
}
