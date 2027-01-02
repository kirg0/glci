package tui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const maskRune = '•'

type field struct {
	value  []rune
	cursor int
	secret bool
}

func (f field) update(msg tea.Msg) field {
	switch msg := msg.(type) {
	case tea.PasteMsg:
		return f.insert(msg.Content)
	case tea.KeyPressMsg:
		return f.key(msg)
	}

	return f
}

func (f field) key(msg tea.KeyPressMsg) field {
	switch msg.String() {
	case "backspace":
		if f.cursor > 0 {
			f.value = slices.Delete(slices.Clone(f.value), f.cursor-1, f.cursor)
			f.cursor--
		}
	case "delete":
		if f.cursor < len(f.value) {
			f.value = slices.Delete(slices.Clone(f.value), f.cursor, f.cursor+1)
		}
	case "left":
		f.cursor = max(f.cursor-1, 0)
	case "right":
		f.cursor = min(f.cursor+1, len(f.value))
	case "home", "ctrl+a":
		f.cursor = 0
	case "end", "ctrl+e":
		f.cursor = len(f.value)
	default:
		if msg.Mod&^tea.ModShift == 0 {
			return f.insert(msg.Text)
		}
	}

	return f
}

func (f field) insert(text string) field {
	runes := make([]rune, 0, len(text))
	for _, r := range text {
		if !unicode.IsControl(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) == 0 {
		return f
	}
	f.value = slices.Insert(slices.Clone(f.value), f.cursor, runes...)
	f.cursor += len(runes)

	return f
}

func (f field) bytes() []byte {
	out := make([]byte, 0, utf8.UTFMax*len(f.value))
	for _, r := range f.value {
		out = utf8.AppendRune(out, r)
	}

	return out
}

func (f field) view(editing bool, cursor lipgloss.Style) string {
	shown := f.value
	if f.secret {
		shown = []rune(strings.Repeat(string(maskRune), len(f.value)))
	}
	if !editing {
		return string(shown)
	}
	at := min(f.cursor, len(shown))
	under := " "
	rest := ""
	if at < len(shown) {
		under = string(shown[at])
		rest = string(shown[at+1:])
	}

	return string(shown[:at]) + cursor.Render(under) + rest
}

func (f field) scrolled(room int) field {
	if room <= 0 {
		return f
	}
	used := 1
	if f.cursor < len(f.value) {
		used = lipgloss.Width(string(f.value[f.cursor]))
	}
	from := f.cursor
	for from > 0 {
		used += lipgloss.Width(string(f.value[from-1]))
		if used > room {
			break
		}
		from--
	}
	f.value, f.cursor = f.value[from:], f.cursor-from

	return f
}
