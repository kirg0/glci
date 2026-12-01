package tui

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
)

var keyS = tea.KeyPressMsg{Code: 's', Text: "s"}

const (
	passwordField = "@master_password"
	wrongDetail   = "wrong master password"
	boxOff        = "[ ] save to secrets.enc (s)"
	boxOn         = "[x] save to secrets.enc (s)"
)

func storeForm(t *testing.T, store bool, evs ...events.Event) screen {
	t.Helper()
	in := newInputScreen()
	in.store = store
	var s screen = in
	s, _ = feed(t, s, evs...)

	return sized(t, s, 100, 40)
}

func sessionFix(kind, field string) events.Fix {
	return events.Fix{Kind: kind, Field: field, Label: "zzz " + field, Store: events.StoreSession}
}

func sessionEvent(id string, fixes ...events.Fix) events.Event {
	return needInput("A", id, "block", "zzz detail of "+id, fixes...)
}

func passwordEvent(detail string) events.Event {
	return needInput("A", "sec.store", "block", detail, sessionFix(events.FixPromptSecret, passwordField))
}

func lastAnswers(t *testing.T, cmds []tea.Cmd) []Answer {
	t.Helper()
	got := answersOf(cmds...)
	if len(got) == 0 {
		t.Fatalf("no answers were sent")
	}

	return got[len(got)-1].answers
}

func TestInputSaveToggleSwitchesTheStore(t *testing.T) {
	t.Parallel()

	t.Run("value field", func(t *testing.T) {
		t.Parallel()
		s := storeForm(t, true, sessionEvent("zzz.a1", sessionFix(events.FixPromptValue, "ZZZ_V")))
		if view := s.View(100, 40); !strings.Contains(view, boxOff) {
			t.Fatalf("why: ADR-0294 D5: a savable row shows its switch off\nview:\n%s", view)
		}
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "vvv")
		s, cmds := drive(t, s, keyEsc)
		if diff := cmp.Diff([]Answer{{Store: "session", Field: "ZZZ_V", Value: "vvv"}}, lastAnswers(t, cmds)); diff != "" {
			t.Errorf("why: ADR-0294 D5: leaving the field sends it to the session\nanswers (-want +got):\n%s", diff)
		}

		s, cmds = drive(t, s, keyS)
		if diff := cmp.Diff([]Answer{{Store: "secrets", Field: "ZZZ_V", Value: "vvv"}}, lastAnswers(t, cmds)); diff != "" {
			t.Errorf("why: ADR-0294 D5: s moves the value to secrets.enc\nanswers (-want +got):\n%s", diff)
		}
		if view := s.View(100, 40); !strings.Contains(view, boxOn) || strings.Contains(view, boxOff) {
			t.Errorf("why: ADR-0294 D5: the switch shows on\nview:\n%s", view)
		}

		s, cmds = drive(t, s, keyS)
		if diff := cmp.Diff([]Answer{{Store: "session", Field: "ZZZ_V", Value: "vvv"}}, lastAnswers(t, cmds)); diff != "" {
			t.Errorf("why: ADR-0294 D5: a second s turns the switch off\nanswers (-want +got):\n%s", diff)
		}
		if view := s.View(100, 40); !strings.Contains(view, boxOff) {
			t.Errorf("why: ADR-0294 D5: the switch shows off again\nview:\n%s", view)
		}
	})

	t.Run("secret field carries bytes", func(t *testing.T) {
		t.Parallel()
		s := storeForm(t, true, sessionEvent("zzz.a1", sessionFix(events.FixPromptSecret, "ZZZ_S")))
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "sss")
		s, _ = drive(t, s, keyEsc)
		s, cmds := drive(t, s, keyS)
		want := []Answer{{Store: "secrets", Field: "ZZZ_S", Secret: []byte("sss")}}
		if diff := cmp.Diff(want, lastAnswers(t, cmds)); diff != "" {
			t.Errorf("why: ADR-0294 D7: a secret answer holds Secret and leaves Value empty\nanswers (-want +got):\n%s", diff)
		}
		if view := s.View(100, 40); strings.Contains(view, "sss") {
			t.Errorf("why: SPEC §24: the secret is not in the view\nview:\n%s", view)
		}
	})

	t.Run("s while typing lands in the value", func(t *testing.T) {
		t.Parallel()
		s := storeForm(t, true, sessionEvent("zzz.a1", sessionFix(events.FixPromptValue, "ZZZ_V")))
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "as")
		s, cmds := drive(t, s, keyEsc)
		if diff := cmp.Diff([]Answer{{Store: "session", Field: "ZZZ_V", Value: "as"}}, lastAnswers(t, cmds)); diff != "" {
			t.Errorf("why: ADR-0294 D5: s is a key of navigation only; in the field it is a letter\nanswers (-want +got):\n%s", diff)
		}
		if view := s.View(100, 40); strings.Contains(view, boxOn) {
			t.Errorf("why: ADR-0294 D5: typing s must not turn the switch on\nview:\n%s", view)
		}
	})
}

func TestInputSaveIsOfferedOnlyWhereItCan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		why       string
		store     bool
		fix       events.Fix
		wantBox   bool
		wantHint  string
		wantStore string
	}{
		{
			name: "value in session with a store file", why: "ADR-0294 D5",
			store: true, fix: sessionFix(events.FixPromptValue, "ZZZ_V"),
			wantBox: true, wantStore: "secrets",
		},
		{
			name: "secret in session with a store file", why: "ADR-0294 D5",
			store: true, fix: sessionFix(events.FixPromptSecret, "ZZZ_V"),
			wantBox: true, wantStore: "secrets",
		},
		{
			name: "no store file", why: "ADR-0294 D5: without secrets.enc the row names the command instead of a switch",
			fix:      sessionFix(events.FixPromptValue, "ZZZ_V"),
			wantHint: "to keep it: glci secrets set ZZZ_V", wantStore: "session",
		},
		{
			name: "master password", why: "ADR-0294 D5: the password is never saved",
			store: true, fix: sessionFix(events.FixPromptSecret, passwordField),
			wantStore: "session",
		},
		{
			name: "master password without a store file", why: "ADR-0294 D5: no hint for the password either",
			fix:       sessionFix(events.FixPromptSecret, passwordField),
			wantStore: "session",
		},
		{
			name: "value for another store", why: "ADR-0294 D5: only Store=session is savable",
			store: true, fix: fieldFix(events.FixPromptValue, "ZZZ_V", "zzz label", "zzz-store"),
			wantStore: "zzz-store",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storeForm(t, tc.store, sessionEvent("zzz.a1", tc.fix))
			view := s.View(100, 40)
			if has := strings.Contains(view, boxOff); has != tc.wantBox {
				t.Errorf("why: %s\nswitch shown = %v, want %v\nview:\n%s", tc.why, has, tc.wantBox, view)
			}
			if has := strings.Contains(view, "glci secrets set"); has != (tc.wantHint != "") {
				t.Errorf("why: %s\nhint shown = %v, want %v\nview:\n%s", tc.why, has, tc.wantHint != "", view)
			}
			if tc.wantHint != "" && !strings.Contains(view, tc.wantHint) {
				t.Errorf("why: %s\nview lacks %q\nview:\n%s", tc.why, tc.wantHint, view)
			}

			s, _ = drive(t, s, keyEnter)
			s = typeText(t, s, "vvv")
			s, _ = drive(t, s, keyEsc)
			s, cmds := drive(t, s, keyS)
			switched := len(answersOf(cmds...)) > 0
			if switched != tc.wantBox {
				t.Errorf("why: %s\ns sent answers = %v, want %v", tc.why, switched, tc.wantBox)
			}
			s, _ = drive(t, s, keyS)
			var stores []string
			for _, a := range formAnswers(t, s) {
				stores = append(stores, a.Store)
			}
			if tc.wantBox {
				stores = []string{formAnswers(t, s)[0].Store}
				s, _ = drive(t, s, keyS)
				stores = append(stores[:0], formAnswers(t, s)[0].Store)
			}
			if diff := cmp.Diff([]string{tc.wantStore}, stores); diff != "" {
				t.Errorf("why: %s\nstore of the answer after s (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestInputKeysOfferSaveOnlyOnASavableRow(t *testing.T) {
	t.Parallel()

	enabled := func(s screen) bool {
		for _, b := range s.Keys() {
			if slices.Contains(b.Keys(), "s") {
				return b.Enabled()
			}
		}

		return false
	}
	savable := storeForm(t, true, sessionEvent("zzz.a1", sessionFix(events.FixPromptValue, "ZZZ_V")))
	password := storeForm(t, true, passwordEvent("zzz"))
	noStore := storeForm(t, false, sessionEvent("zzz.a1", sessionFix(events.FixPromptValue, "ZZZ_V")))
	if !enabled(savable) {
		t.Error("why: ADR-0294 D5: control: the s binding is enabled on a savable row")
	}
	if enabled(password) || enabled(noStore) {
		t.Errorf("why: ADR-0294 D5: s is disabled on the password row (%v) and without a store (%v)", enabled(password), enabled(noStore))
	}
}

func TestInputRefusedPasswordIsWipedAndExplained(t *testing.T) {
	t.Parallel()

	typedPassword := func(t *testing.T) (screen, []rune) {
		t.Helper()
		s := storeForm(t, true, passwordEvent("secrets store is locked: master password not provided"))
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "wrong-pw")
		s, cmds := drive(t, s, keyEsc)
		if got := lastAnswers(t, cmds); len(got) != 1 || string(got[0].Secret) != "wrong-pw" {
			t.Fatalf("setup: the password was not sent: %v", got)
		}
		in := s.(inputScreen)
		if len(in.rows) != 1 || string(in.rows[0].field.value) != "wrong-pw" {
			t.Fatalf("setup: the row does not hold the password")
		}

		return s, in.rows[0].field.value
	}

	t.Run("the sent password is cleared and the detail sits under the field", func(t *testing.T) {
		t.Parallel()
		s, held := typedPassword(t)
		s, _ = feed(t, s, passwordEvent(wrongDetail))

		if len(formAnswers(t, s)) != 0 {
			t.Errorf("why: ADR-0294 D3: the refused password leaves the form\nanswers = %v", formAnswers(t, s))
		}
		if !slices.Equal(held, make([]rune, len(held))) {
			t.Errorf("why: ADR-0294 D7: the refused password is zeroed in place, not just dropped\nbuffer = %q", string(held))
		}
		view := s.View(100, 40)
		if !strings.Contains(view, wrongDetail) || strings.Contains(view, "wrong-pw") {
			t.Errorf("why: ADR-0294 D3: Detail under the field, never the password\nview:\n%s", view)
		}
		lines := strings.Split(view, "\n")
		at := slices.IndexFunc(lines, func(l string) bool {
			return strings.Contains(l, passwordField) || strings.Contains(l, "zzz "+passwordField)
		})
		if at < 0 || at+1 >= len(lines) || !strings.Contains(lines[at+1], wrongDetail) {
			t.Errorf("why: ADR-0294 D3: Detail is the line right under the password row (row at %d)\nview:\n%s", at, view)
		}

		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "x")
		if view := s.View(100, 40); strings.Contains(view, wrongDetail) {
			t.Errorf("why: ADR-0294 D3: editing the field drops the Detail\nview:\n%s", view)
		}
	})

	t.Run("the same password typed again is sent again", func(t *testing.T) {
		t.Parallel()
		s, _ := typedPassword(t)
		s, _ = feed(t, s, passwordEvent(wrongDetail))
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "wrong-pw")
		_, cmds := drive(t, s, keyEsc)
		if got := lastAnswers(t, cmds); len(got) != 1 || string(got[0].Secret) != "wrong-pw" {
			t.Errorf("why: ADR-0294 D3: the refusal forgets what was sent, or the retry would be taken for a repeat\nanswers = %v", got)
		}
	})

	t.Run("a password still being typed is not the refused one", func(t *testing.T) {
		t.Parallel()
		s := storeForm(t, true, passwordEvent("secrets store is locked: master password not provided"))
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "abc")
		s, _ = feed(t, s, passwordEvent(wrongDetail))
		if got := formAnswers(t, s); len(got) != 1 || string(got[0].Secret) != "abc" {
			t.Errorf("why: ADR-0294 D3: only the value that was sent is refused\nanswers = %v", got)
		}
		if view := s.View(100, 40); strings.Contains(view, wrongDetail) {
			t.Errorf("why: nothing was refused, so no Detail\nview:\n%s", view)
		}
	})

	t.Run("an ordinary field asked twice keeps its value", func(t *testing.T) {
		t.Parallel()
		ev := sessionEvent("zzz.a1", sessionFix(events.FixPromptSecret, "ZZZ_S"))
		s := storeForm(t, true, ev)
		s, _ = drive(t, s, keyEnter)
		s = typeText(t, s, "sss")
		s, _ = drive(t, s, keyEsc)
		s, _ = feed(t, s, ev)
		if got := formAnswers(t, s); len(got) != 1 || string(got[0].Secret) != "sss" {
			t.Errorf("why: ADR-0294 D3: only the master password is refused by being asked again\nanswers = %v", got)
		}
	})
}

func TestWipeAnswersZeroesSecretBytes(t *testing.T) {
	t.Parallel()

	one, two := []byte("first"), []byte("second")
	answers := []Answer{{Store: "session", Field: "A", Secret: one}, {Store: "session", Field: "B", Value: "plain"}, {Store: "secrets", Field: "C", Secret: two}}
	WipeAnswers(answers)

	if !bytes.Equal(one, make([]byte, 5)) || !bytes.Equal(two, make([]byte, 6)) {
		t.Errorf("why: ADR-0294 D7: both secrets are zeroed in the caller's buffers\nfirst = %q, second = %q", one, two)
	}
	if answers[1].Value != "plain" {
		t.Errorf("a plain Value is not a secret and stays: %q", answers[1].Value)
	}
	WipeAnswers(nil)
}

func TestInputSentDigestsHoldNoOpenValue(t *testing.T) {
	t.Parallel()

	s := storeForm(t, true, sessionEvent("zzz.a1", sessionFix(events.FixPromptSecret, "ZZZ_S")))
	s, _ = drive(t, s, keyEnter)
	s = typeText(t, s, "open-value-9")
	s, cmds := drive(t, s, keyEsc)
	sent := lastAnswers(t, cmds)

	for _, d := range s.(inputScreen).sent {
		if bytes.Contains(d[:], []byte("open-value-9")) {
			t.Errorf("why: ADR-0294 D7: sent keeps digests, not values\ndigest = %x", d)
		}
	}
	if len(s.(inputScreen).sent) != 1 {
		t.Fatalf("sent holds %d digests, want 1", len(s.(inputScreen).sent))
	}

	WipeAnswers(sent)
	s, cmds = drive(t, s, keyEnter)
	_, cmds2 := drive(t, s, keyEsc)
	if got := answersOf(append(cmds, cmds2...)...); len(got) != 0 {
		t.Errorf("why: ADR-0294 D7: wiping the answers handed out must not make the unchanged form look changed\nresent: %v", got)
	}
}

func TestAnswerDigestTellsAnswersApart(t *testing.T) {
	t.Parallel()

	base := Answer{Store: "session", Field: "ZZZ_A", Secret: []byte("v1")}
	same := Answer{Store: "session", Field: "ZZZ_A", Secret: []byte("v1")}
	if base.digest() != same.digest() {
		t.Error("equal answers must have equal digests")
	}
	for name, other := range map[string]Answer{
		"store":  {Store: "secrets", Field: "ZZZ_A", Secret: []byte("v1")},
		"field":  {Store: "session", Field: "ZZZ_B", Secret: []byte("v1")},
		"secret": {Store: "session", Field: "ZZZ_A", Secret: []byte("v2")},
		"value":  {Store: "session", Field: "ZZZ_A", Value: "v2"},
		"shift":  {Store: "session", Field: "ZZZ_", Value: "A", Secret: []byte("v1")},
	} {
		if base.digest() == other.digest() {
			t.Errorf("why: a changed %s must change the digest, or the form would not resend it", name)
		}
	}
}

func TestAppWipeClearsTheRowsOfTheForm(t *testing.T) {
	t.Parallel()

	a := newApp(Options{Start: ScreenInput, SecretsStore: true})
	a, _ = send(t, a, eventMsg{passwordEvent("zzz")})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 100, Height: 40})
	a, _ = send(t, a, keyEnter)
	for _, r := range "pw-in-form" {
		a, _ = send(t, a, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	held := a.screens[ScreenInput].(inputScreen).rows[0].field.value
	if string(held) != "pw-in-form" {
		t.Fatalf("setup: the form holds %q", string(held))
	}

	a.wipe()
	if !slices.Equal(held, make([]rune, len(held))) {
		t.Errorf("why: ADR-0294 D7: leaving the program zeroes what the form still holds\nbuffer = %q", string(held))
	}
}

func TestInputOffersNoSaveForAnInputOfASpec(t *testing.T) {
	t.Parallel()

	inputFix := events.Fix{Kind: events.FixPromptValue, Field: "inputs.count", Label: "zzz count", Hint: "type: number", Store: events.StoreSession}
	enabled := func(s screen) bool {
		for _, b := range s.Keys() {
			if slices.Contains(b.Keys(), "s") {
				return b.Enabled()
			}
		}

		return false
	}

	t.Log("control: a variable field of the same event shape offers the switch with a store file")
	control := storeForm(t, true, sessionEvent("zzz.a1", sessionFix(events.FixPromptValue, "ZZZ_V")))
	if view := control.View(100, 40); !strings.Contains(view, boxOff) || !enabled(control) {
		t.Fatalf("control: the variable row shows no switch or leaves s disabled\nview:\n%s", view)
	}

	for _, store := range []bool{true, false} {
		name := "without a store file"
		if store {
			name = "with a store file"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := storeForm(t, store, sessionEvent("zzz.a1", inputFix))
			view := s.View(100, 40)
			if strings.Contains(view, boxOff) || strings.Contains(view, "save to secrets.enc") {
				t.Errorf("why: ADR-0297 D2: the key s does not appear at an input of a spec\nview:\n%s", view)
			}
			if strings.Contains(view, "glci secrets set") {
				t.Errorf("why: ADR-0297 D2: nothing of secrets.enc is named at an input of a spec\nview:\n%s", view)
			}
			if enabled(s) {
				t.Error("why: ADR-0297 D2: the s binding is disabled on the row of an input")
			}

			s, _ = drive(t, s, keyEnter)
			s = typeText(t, s, "5")
			s, _ = drive(t, s, keyEsc)
			s, cmds := drive(t, s, keyS)
			if len(answersOf(cmds...)) > 0 {
				t.Error("why: ADR-0297 D2: s sent answers on the row of an input")
			}
			got := formAnswers(t, s)
			if len(got) != 1 || got[0].Field != "inputs.count" || got[0].Value != "5" || got[0].Store != "session" {
				t.Errorf("answers = %+v, want one session answer 5 for inputs.count", got)
			}
		})
	}
}
