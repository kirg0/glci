package tui

import (
	"slices"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
)

type helpEntry struct{ label, help string }

type helpSection struct {
	title   string
	entries []helpEntry
}

func (a app) helpSections() []helpSection {
	title, own := "", []key.Binding(nil)
	if a.valid(a.active) {
		title, own = a.screens[a.active].Title(), a.screens[a.active].Keys()
	}
	sections := []helpSection{
		{title: "Global", entries: describe(a.globalKeys())},
		{title: title, entries: describe(own)},
	}
	if a.alone() {
		return sections
	}
	var pending []helpEntry
	for _, r := range keyTable() {
		if r.pending {
			pending = append(pending, helpEntry{r.label, r.help})
		}
	}

	return append(sections, helpSection{title: "Not implemented in this release", entries: pending})
}

func describe(bindings []key.Binding) []helpEntry {
	var out []helpEntry
	for _, r := range keyTable() {
		var descs []string
		for _, c := range r.chords {
			for _, b := range bindings {
				if slices.Contains(b.Keys(), c.names[0]) {
					descs = append(descs, b.Help().Desc)

					break
				}
			}
		}
		if len(descs) > 0 {
			out = append(out, helpEntry{r.label, strings.Join(slices.Compact(descs), " / ")})
		}
	}

	return out
}

func (a app) helpLines() []string {
	sections := a.helpSections()
	width := 0
	for _, s := range sections {
		for _, e := range s.entries {
			width = max(width, utf8.RuneCountInString(e.label))
		}
	}
	var lines []string
	for i, s := range sections {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, a.theme.heading.Render(s.title))
		for _, e := range s.entries {
			pad := strings.Repeat(" ", width-utf8.RuneCountInString(e.label))
			lines = append(lines, e.label+pad+"  "+e.help)
		}
	}

	return lines
}

func (a app) helpLastTop(height int) int {
	return max(len(a.helpLines())-max(height, 0), 0)
}

func (a app) helpScroll(delta int) int {
	return min(max(a.helpTop+delta, 0), a.helpLastTop(bodyHeight(a.height)))
}

func (a app) helpView(width, height int) string {
	room := max(height, 0)
	shown := visible(a.helpLines(), min(a.helpTop, a.helpLastTop(room)), room)
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range shown {
			shown[i] = fit.Render(l)
		}
	}

	return strings.Join(shown, "\n")
}
