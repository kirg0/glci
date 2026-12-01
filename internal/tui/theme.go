package tui

import (
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/kirg0/glci/internal/report"
)

type theme struct {
	tab, activeTab, hint, heading, cursor, faint, title, matched, selected lipgloss.Style
}

func newTheme() theme {
	return theme{
		tab:       lipgloss.NewStyle().Padding(0, 1),
		activeTab: lipgloss.NewStyle().Padding(0, 1).Bold(true).Reverse(true),
		hint:      lipgloss.NewStyle().Faint(true),
		heading:   lipgloss.NewStyle().Bold(true),
		cursor:    lipgloss.NewStyle().Reverse(true),
		faint:     lipgloss.NewStyle().Faint(true),
		title:     lipgloss.NewStyle().Bold(true),
		matched:   lipgloss.NewStyle().Bold(true),
		selected:  lipgloss.NewStyle().Bold(true).Reverse(true),
	}
}

// NoColor maps to ASCII, not NoTTY: no-color.org forbids color only, and NoTTY
// semantics strip reverse video too, which would hide the input cursor.
func colorProfile(depth report.ColorDepth) colorprofile.Profile {
	switch depth {
	case report.NoColor:
		return colorprofile.ASCII
	case report.Color16:
		return colorprofile.ANSI
	case report.Color256:
		return colorprofile.ANSI256
	default:
		return colorprofile.TrueColor
	}
}
