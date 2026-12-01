package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var (
	keyBackspace = tea.KeyPressMsg{Code: tea.KeyBackspace}
	keyDelete    = tea.KeyPressMsg{Code: tea.KeyDelete}
	keyLeft      = tea.KeyPressMsg{Code: tea.KeyLeft}
	keyRight     = tea.KeyPressMsg{Code: tea.KeyRight}
	keyHome      = tea.KeyPressMsg{Code: tea.KeyHome}
	keyEnd       = tea.KeyPressMsg{Code: tea.KeyEnd}
	keyCtrlX     = tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}
)

func typed(text string) []tea.Msg {
	msgs := make([]tea.Msg, 0, len(text))
	for _, r := range text {
		msgs = append(msgs, tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	return msgs
}

func play(f field, msgs ...tea.Msg) field {
	for _, m := range msgs {
		f = f.update(m)
	}

	return f
}

func TestFieldEditing(t *testing.T) {
	t.Parallel()
	table := []struct {
		name   string
		start  string
		msgs   []tea.Msg
		value  string
		cursor int
		why    string
	}{
		{"typing appends", "", typed("abc"), "abc", 3, "characters go in at the cursor"},
		{"typing at the middle", "ac", []tea.Msg{keyLeft, tea.KeyPressMsg{Code: 'b', Text: "b"}}, "abc", 2, "insert happens at the cursor, not at the end"},
		{"backspace at the end", "abc", []tea.Msg{keyBackspace}, "ab", 2, "backspace removes the rune before the cursor"},
		{"backspace in the middle", "abc", []tea.Msg{keyLeft, keyBackspace}, "ac", 1, "backspace removes the rune before the cursor"},
		{"backspace at the start", "abc", []tea.Msg{keyHome, keyBackspace}, "abc", 0, "nothing before the cursor, nothing removed"},
		{"backspace on empty", "", []tea.Msg{keyBackspace}, "", 0, "empty value stays empty"},
		{"backspace removes a whole rune", "éé", []tea.Msg{keyBackspace}, "é", 1, "the cursor counts runes, not bytes"},
		{"delete in the middle", "abc", []tea.Msg{keyLeft, keyLeft, keyDelete}, "ac", 1, "delete removes the rune under the cursor"},
		{"delete at the end", "abc", []tea.Msg{keyDelete}, "abc", 3, "nothing under the cursor, nothing removed"},
		{"delete at the start", "abc", []tea.Msg{keyHome, keyDelete}, "bc", 0, "delete keeps the cursor in place"},
		{"left stops at the start", "ab", []tea.Msg{keyLeft, keyLeft, keyLeft, keyLeft}, "ab", 0, "the cursor does not go below zero"},
		{"right stops at the end", "ab", []tea.Msg{keyLeft, keyRight, keyRight, keyRight}, "ab", 2, "the cursor does not pass the value"},
		{"left then right", "abc", []tea.Msg{keyLeft, keyLeft, keyRight}, "abc", 2, "right undoes left"},
		{"home", "abc", []tea.Msg{keyHome}, "abc", 0, "home jumps to the start"},
		{"end", "abc", []tea.Msg{keyHome, keyEnd}, "abc", 3, "end jumps to the end"},
		{"home then typing", "bc", []tea.Msg{keyHome, tea.KeyPressMsg{Code: 'a', Text: "a"}}, "abc", 1, "typing after home prepends"},
		{"ctrl chord does not insert", "ab", []tea.Msg{keyCtrlX}, "ab", 2, "a modified key is not text"},
		{"shifted letter inserts", "", []tea.Msg{tea.KeyPressMsg{Code: 'a', Mod: tea.ModShift, Text: "A"}}, "A", 1, "shift only changes the text"},
		{"unrelated message", "ab", []tea.Msg{tickMsg{N: 1}}, "ab", 2, "only keys and paste edit"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := play(field{}, typed(c.start)...)
			f = play(f, c.msgs...)
			if got := string(f.value); got != c.value {
				t.Errorf("why: %s\nvalue = %q, want %q", c.why, got, c.value)
			}
			if f.cursor != c.cursor {
				t.Errorf("why: %s\ncursor = %d, want %d", c.why, f.cursor, c.cursor)
			}
		})
	}
}

func TestFieldPaste(t *testing.T) {
	t.Parallel()
	table := []struct {
		name   string
		start  string
		back   int
		paste  string
		value  string
		cursor int
		why    string
	}{
		{"plain at the end", "ab", 0, "cd", "abcd", 4, "paste lands at the cursor"},
		{"plain in the middle", "ad", 1, "bc", "abcd", 3, "paste lands at the cursor, not at the end"},
		{"newline dropped", "", 0, "a\nb", "ab", 2, "a value is one line"},
		{"carriage return dropped", "", 0, "a\r\nb\r", "ab", 2, "a value is one line"},
		{"tab dropped", "", 0, "a\tb", "ab", 2, "control characters are not part of a value"},
		{"only newlines", "xy", 1, "\n\r\n", "xy", 1, "an empty effective paste changes nothing"},
		{"multibyte", "", 0, "éà", "éà", 2, "cursor counts runes"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := play(field{}, typed(c.start)...)
			for range c.back {
				f = f.update(keyLeft)
			}
			f = f.update(tea.PasteMsg{Content: c.paste})
			if got := string(f.value); got != c.value {
				t.Errorf("why: %s\nvalue = %q, want %q", c.why, got, c.value)
			}
			if f.cursor != c.cursor {
				t.Errorf("why: %s\ncursor = %d, want %d", c.why, f.cursor, c.cursor)
			}
		})
	}
}

func TestFieldUpdateDoesNotAliasPreviousValue(t *testing.T) {
	t.Parallel()
	before := play(field{}, typed("abc")...)
	_ = before.update(keyBackspace)
	_ = before.update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	_ = before.update(tea.PasteMsg{Content: "zz"})
	if got := string(before.value); got != "abc" {
		t.Errorf("why: screens are value types; an edit must not write through a shared slice\nvalue = %q, want %q", got, "abc")
	}
}

func TestFieldView(t *testing.T) {
	t.Parallel()
	plain := lipgloss.NewStyle()

	t.Run("plain value not editing", func(t *testing.T) {
		t.Parallel()
		f := play(field{}, typed("abc")...)
		if got := f.view(false, plain); got != "abc" {
			t.Errorf("why: a non-secret value is shown as typed\nview = %q", got)
		}
	})
	t.Run("plain value editing keeps the text", func(t *testing.T) {
		t.Parallel()
		f := play(field{}, typed("abc")...)
		if got := f.view(true, plain); got != "abc " {
			t.Errorf("why: the cursor at the end is drawn as a blank cell after the text\nview = %q", got)
		}
	})
	t.Run("secret is masked", func(t *testing.T) {
		t.Parallel()
		f := play(field{secret: true}, typed("s3cr3t")...)
		for _, editing := range []bool{false, true} {
			got := f.view(editing, plain)
			if want := "••••••"; editing && got != want+" " || !editing && got != want {
				t.Errorf("why: SPEC §8.4 a secret is shown only as mask runes\nediting=%v view = %q", editing, got)
			}
		}
	})
	t.Run("secret mask follows rune count", func(t *testing.T) {
		t.Parallel()
		f := play(field{secret: true}, typed("éé")...)
		if got := f.view(false, plain); got != "••" {
			t.Errorf("why: the mask hides bytes as well as characters\nview = %q", got)
		}
	})
}
