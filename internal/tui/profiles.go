package tui

import (
	"strings"
	"unicode/utf8"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/report"
)

type MatrixColumn struct {
	Profile string
	// Nil when the profile failed to resolve
	Resolved *events.PipelineResolved
}

type cellState int

const (
	cellCreated cellState = iota
	cellExcluded
	cellManual
	cellDelayed
	cellAllowFailure
	cellAbsent
	cellFailed
)

type matrixStyle struct {
	marks   map[cellState]string
	manual  string
	delayed string
}

func matrixStyleFor(letters bool) matrixStyle {
	if letters {
		return matrixStyle{
			marks: map[cellState]string{
				cellCreated: "OK", cellExcluded: "EXCLUDED", cellManual: "MANUAL", cellDelayed: "DELAYED",
				cellAllowFailure: "WARN", cellAbsent: "-", cellFailed: "ERROR",
			},
			manual:  "MANUAL",
			delayed: "DELAYED",
		}
	}

	return matrixStyle{
		marks: map[cellState]string{
			cellCreated: "✓", cellExcluded: "⊘", cellManual: "⏸", cellDelayed: "⏱",
			cellAllowFailure: "⚠", cellAbsent: "·", cellFailed: "✗",
		},
		manual:  "⏸ manual",
		delayed: "⏱ delayed",
	}
}

func (s matrixStyle) painted(depth report.ColorDepth) matrixStyle {
	marks := make(map[cellState]string, len(s.marks))
	for state, mark := range s.marks {
		marks[state] = report.Paint(mark, depth)
	}

	return matrixStyle{marks: marks, manual: report.Paint(s.manual, depth), delayed: report.Paint(s.delayed, depth)}
}

const (
	matrixJobTitle = "JOB"
	matrixGap      = "  "
	legendGap      = "   "
)

func RenderMatrix(cols []MatrixColumn, letters bool) string {
	return RenderMatrixColored(cols, letters, report.NoColor)
}

func RenderMatrixColored(cols []MatrixColumn, letters bool, depth report.ColorDepth) string {
	style := matrixStyleFor(letters)
	shown := style.painted(depth)
	rows := matrixRows(cols)
	index := make([]map[string]events.ResolvedJob, len(cols))
	for i, c := range cols {
		if c.Resolved == nil {
			continue
		}
		index[i] = make(map[string]events.ResolvedJob, len(c.Resolved.Jobs))
		for _, j := range c.Resolved.Jobs {
			index[i][j.Name] = j
		}
	}

	header := []string{matrixJobTitle}
	for _, c := range cols {
		header = append(header, report.EscapeControl(c.Profile))
	}
	table, painted := [][]string{header}, [][]string{header}
	seen := map[cellState]bool{}
	for _, name := range rows {
		line, paintedLine := []string{report.EscapeControl(name)}, []string{report.EscapeControl(name)}
		for i, c := range cols {
			line = append(line, style.cell(c, index[i], name, seen))
			paintedLine = append(paintedLine, shown.cell(c, index[i], name, seen))
		}
		table, painted = append(table, line), append(painted, paintedLine)
	}

	var b strings.Builder
	writeTable(&b, table, painted)
	if !letters {
		if legend := shown.legend(seen); legend != "" {
			b.WriteString("\n" + legend + "\n")
		}
	}

	return b.String()
}

func matrixRows(cols []MatrixColumn) []string {
	resolved := make([]*events.PipelineResolved, 0, len(cols))
	for _, c := range cols {
		resolved = append(resolved, c.Resolved)
	}

	return report.InstanceNames(resolved...)
}

func (s matrixStyle) cell(c MatrixColumn, jobs map[string]events.ResolvedJob, name string, seen map[cellState]bool) string {
	if c.Resolved == nil {
		seen[cellFailed] = true

		return s.marks[cellFailed]
	}
	var job *events.ResolvedJob
	if j, ok := jobs[name]; ok {
		job = &j
	}

	return s.state(report.CellOf(report.SideOf(c.Resolved, job)), seen)
}

func (s matrixStyle) state(c report.Cell, seen map[cellState]bool) string {
	mark := func(st cellState) string {
		seen[st] = true

		return s.marks[st]
	}
	switch c.Mark {
	case report.CellNotCreated, report.CellExcluded:
		return mark(cellExcluded)
	case report.CellAbsent:
		return mark(cellAbsent)
	}

	var cell string
	switch model.When(c.When) {
	case model.WhenManual:
		seen[cellManual] = true

		return s.manual
	case model.WhenDelayed:
		seen[cellDelayed] = true
		cell = s.delayed
	case "":
		cell = mark(cellCreated)
	default:
		cell = mark(cellCreated) + " " + report.EscapeControl(c.When)
	}
	if c.AllowFailure {
		cell += " " + mark(cellAllowFailure)
	}

	return cell
}

func (s matrixStyle) legend(seen map[cellState]bool) string {
	entries := []struct {
		state cellState
		text  string
	}{
		{cellCreated, "created"},
		{cellExcluded, "excluded"},
		{cellManual, "manual"},
		{cellDelayed, "delayed"},
		{cellAllowFailure, "allow_failure"},
		{cellAbsent, "not in this profile"},
		{cellFailed, "does not resolve"},
	}
	var parts []string
	for _, e := range entries {
		if seen[e.state] {
			parts = append(parts, s.marks[e.state]+" "+e.text)
		}
	}

	return strings.Join(parts, legendGap)
}

// Widths come from table, the text written from painted: an SGR sequence takes bytes and no column
func writeTable(b *strings.Builder, table, painted [][]string) {
	widths := make([]int, len(table[0]))
	for _, line := range table {
		for i, cell := range line {
			widths[i] = max(widths[i], utf8.RuneCountInString(cell))
		}
	}
	for n, line := range table {
		var row strings.Builder
		for i, cell := range line {
			if i > 0 {
				row.WriteString(matrixGap)
			}
			row.WriteString(painted[n][i] + strings.Repeat(" ", widths[i]-utf8.RuneCountInString(cell)))
		}
		b.WriteString(strings.TrimRight(row.String(), " ") + "\n")
	}
}
