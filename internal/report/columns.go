package report

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func Columns(rows [][]string) []string {
	if len(rows) == 0 {
		return nil
	}
	last := len(rows[0]) - 1
	widths := make([]int, last)
	for _, row := range rows {
		for i, cell := range row[:last] {
			widths[i] = max(widths[i], width(cell))
		}
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		var b strings.Builder
		for i, cell := range row[:last] {
			b.WriteString(pad(cell, widths[i]) + gap)
		}
		lines = append(lines, b.String()+row[last])
	}

	return lines
}

func pad(s string, w int) string {
	if n := w - width(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}

	return s
}

func width(s string) int {
	return ansi.StringWidth(s)
}
