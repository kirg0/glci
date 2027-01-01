package tui

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const (
	cursorMark    = "> "
	noCursorMark  = "  "
	detailsIndent = "      "
	noDetails     = "no more details"
	// Lines of elsewhere stand after any line of the checklist, however long it grows
	elsewhereLine = math.MaxInt32 / 2
)

type checksLine struct {
	text  string
	group int
	check *events.CheckResult
}

// A place in the checklist, not on the screen: width, filter and unfolded details move rows, not places
type checksPlace struct{ line, part, row int }

func (p checksPlace) after(q checksPlace) bool {
	if p.line != q.line {
		return p.line > q.line
	}
	if p.part != q.part {
		return p.part > q.part
	}

	return p.row > q.row
}

type checksRow struct {
	place checksPlace
	text  string
	check *events.CheckResult
}

type checkKey struct{ fixture, profile, id string }

func keyOf(r *events.CheckResult) checkKey {
	return checkKey{fixture: r.Fixture, profile: r.Profile, id: r.ID}
}

// What report printed for one event: of a check the last line is its own, those before it open its group
func (c *checksScreen) take(ev events.Event) {
	if c.buf.Len() == 0 {
		return
	}
	printed := strings.Split(strings.TrimSuffix(c.buf.String(), "\n"), "\n")
	c.buf.Reset()
	r, isCheck := ev.Data.(events.CheckResult)
	if isCheck && len(printed) > 1 {
		c.groups++
	}
	for i, t := range printed {
		l := checksLine{text: t}
		if isCheck {
			l.group = c.groups
			if i == len(printed)-1 {
				l.check = &r
			}
		}
		c.lines = append(c.lines, l)
	}
}

func (c checksScreen) problemGroups() map[int]bool {
	groups := map[int]bool{}
	for _, l := range c.lines {
		if l.check != nil && l.check.Problem() {
			groups[l.group] = true
		}
	}

	return groups
}

func (c checksScreen) rows(width int) []checksRow {
	var groups map[int]bool
	if c.problems {
		groups = c.problemGroups()
	}
	rows := make([]checksRow, 0, len(c.lines))
	for i, l := range c.lines {
		if c.problems && l.group > 0 && (!groups[l.group] || l.check != nil && !l.check.Problem()) {
			continue
		}
		rows = append(rows, checksRow{place: checksPlace{line: i}, text: l.text, check: l.check})
		if l.check != nil && c.opened[keyOf(l.check)] {
			rows = append(rows, detailRows(i, l, width)...)
		}
	}
	for i, text := range c.elsewhere() {
		rows = append(rows, checksRow{place: checksPlace{line: elsewhereLine + i}, text: text})
	}

	return rows
}

func detailRows(line int, l checksLine, width int) []checksRow {
	long := l.check.Long
	if long == l.check.Detail {
		long = ""
	}
	rest := escapedLines(long)
	full := ""
	if width > 0 && lipgloss.Width(noCursorMark+l.text) > width {
		full = report.CheckDetail(*l.check)
	}
	if slices.Contains(rest, full) {
		full = ""
	}
	for _, f := range l.check.Fixes {
		if f.Kind == events.FixManual && !strings.Contains(long, f.Hint) {
			rest = append(rest, escapedLines(f.Label+": "+f.Hint)...)
		}
	}
	if full == "" && len(rest) == 0 {
		full = noDetails
	}
	room := 0
	if width > 0 {
		room = max(width-len(noCursorMark)-len(detailsIndent), 1)
	}

	var rows []checksRow
	for i, text := range append([]string{full}, rest...) {
		if i == 0 && full == "" {
			continue
		}
		for row, t := range wrapped([]string{text}, room) {
			rows = append(rows, checksRow{place: checksPlace{line: line, part: i + 1, row: row}, text: detailsIndent + t, check: l.check})
		}
	}

	return rows
}

func escapedLines(text string) []string {
	text = strings.Trim(text, "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = report.EscapeControl(l)
	}

	return lines
}

func (c checksScreen) filterLine() string {
	shown, total := 0, 0
	for _, l := range c.lines {
		if l.check == nil {
			continue
		}
		total++
		if l.check.Problem() {
			shown++
		}
	}

	return fmt.Sprintf("problems only: %d of %d checks", shown, total)
}
