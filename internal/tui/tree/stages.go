package tree

import (
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"
	"golang.org/x/term"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/report"
)

const DefaultWidth = 120

const NarrowWidth = 100

const columnGap = 3

type frame struct {
	topLeft, topRight       string
	bottomLeft, bottomRight string
	horizontal, vertical    string
	arrow                   string
	wait, manual, delayed   string
	excluded                string
	head                    string
	joints                  [16]string
}

func frameFor(letters bool) frame {
	if letters {
		return frame{
			topLeft: "+", topRight: "+", bottomLeft: "+", bottomRight: "+",
			horizontal: "-", vertical: "|", arrow: "-->",
			wait: fmt.Sprintf("%-8s", "WAIT"), manual: fmt.Sprintf("%-8s", "MANUAL"),
			delayed: fmt.Sprintf("%-8s", "DELAYED"), excluded: "EXCLUDED",
			head: ">", joints: letterJoints(),
		}
	}

	return frame{
		topLeft: "┌", topRight: "┐", bottomLeft: "└", bottomRight: "┘",
		horizontal: "─", vertical: "│", arrow: "──▶",
		wait: "○", manual: "⏸", delayed: "⏱", excluded: "⊘",
		head: "▶", joints: boxJoints(),
	}
}

type column struct {
	stage string
	rows  []row
}

type row struct {
	mark string
	name string
}

func (r row) text() string {
	if r.mark == "" {
		return r.name
	}

	return r.mark + " " + r.name
}

func (r row) painted(depth report.ColorDepth) string {
	if r.mark == "" {
		return r.name
	}

	return report.Paint(r.mark, depth) + " " + r.name
}

func RenderStages(r events.PipelineResolved, width int, letters bool) string {
	return RenderStagesWithHidden(r, nil, width, letters)
}

const hiddenTitle = "hidden"

// The hidden jobs of a template sit in a row of their own: no arrow leads to them, they are not in the pipeline
func RenderStagesWithHidden(r events.PipelineResolved, hidden []string, width int, letters bool) string {
	return RenderStagesColored(r, hidden, width, letters, report.NoColor)
}

func RenderStagesColored(r events.PipelineResolved, hidden []string, width int, letters bool, depth report.ColorDepth) string {
	if !r.Created {
		return ""
	}
	f := frameFor(letters)
	var rows [][]column
	if cols := columns(r, f); len(cols) > 0 {
		rows = append(rows, cols)
	}
	if len(hidden) > 0 {
		rows = append(rows, hiddenRow(hidden))
	}

	return renderRows(rows, width, f, depth)
}

func RenderHidden(hidden []string, letters bool, depth report.ColorDepth) string {
	if len(hidden) == 0 {
		return ""
	}

	return renderRows([][]column{hiddenRow(hidden)}, DefaultWidth, frameFor(letters), depth)
}

func RenderWithHidden(r events.PipelineResolved, hidden []string, graph bool, width int, letters bool, depth report.ColorDepth) string {
	if !graph {
		return RenderStagesColored(r, hidden, width, letters, depth)
	}
	text, row := RenderGraphColored(r, letters, depth), RenderHidden(hidden, letters, depth)
	if text == "" || row == "" {
		return text + row
	}

	return text + "\n" + row
}

func hiddenRow(hidden []string) []column {
	names := make([]row, 0, len(hidden))
	for _, name := range hidden {
		names = append(names, row{name: report.EscapeControl(name)})
	}

	return []column{{stage: hiddenTitle, rows: names}}
}

func renderRows(rows [][]column, width int, f frame, depth report.ColorDepth) string {
	if len(rows) == 0 {
		return ""
	}

	inner := 0
	for _, cols := range rows {
		for _, c := range cols {
			inner = max(inner, textWidth(c.stage)+4)
			for _, r := range c.rows {
				inner = max(inner, textWidth(r.text())+2)
			}
		}
	}
	perBand := 1
	if width >= NarrowWidth {
		perBand = max(1, (width+columnGap)/(inner+2+columnGap))
	}

	var b strings.Builder
	for _, cols := range rows {
		for start := 0; start < len(cols); start += perBand {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			writeBand(&b, cols[start:min(start+perBand, len(cols))], inner, f, depth)
		}
	}

	return b.String()
}

func columns(r events.PipelineResolved, f frame) []column {
	var cols []column
	for _, stage := range r.Stages {
		var rows []row
		for _, j := range r.Jobs {
			if j.Stage == stage {
				rows = append(rows, row{mark: mark(j, f), name: report.EscapeControl(j.Name)})
			}
		}
		if len(rows) > 0 {
			cols = append(cols, column{stage: report.EscapeControl(stage), rows: rows})
		}
	}

	return cols
}

func mark(j events.ResolvedJob, f frame) string {
	switch {
	case !j.Included:
		return f.excluded
	case j.When == string(model.WhenManual):
		return f.manual
	case j.When == string(model.WhenDelayed):
		return f.delayed
	default:
		return f.wait
	}
}

func writeBand(b *strings.Builder, band []column, inner int, f frame, depth report.ColorDepth) {
	height := 0
	for _, c := range band {
		height = max(height, len(c.rows))
	}
	last := height + 1

	for line := 0; line <= last; line++ {
		for i, c := range band {
			if i > 0 {
				if line == 1 {
					b.WriteString(f.arrow)
				} else {
					b.WriteString(strings.Repeat(" ", columnGap))
				}
			}
			switch line {
			case 0:
				b.WriteString(f.topLeft + f.horizontal + " " + c.stage + " ")
				b.WriteString(strings.Repeat(f.horizontal, inner-textWidth(c.stage)-3) + f.topRight)
			case last:
				b.WriteString(f.bottomLeft + strings.Repeat(f.horizontal, inner) + f.bottomRight)
			default:
				var r row
				if line-1 < len(c.rows) {
					r = c.rows[line-1]
				}
				b.WriteString(f.vertical + " " + r.painted(depth) + strings.Repeat(" ", inner-1-textWidth(r.text())) + f.vertical)
			}
		}
		b.WriteString("\n")
	}
}

func textWidth(s string) int {
	return lipgloss.Width(s)
}

func Width(w io.Writer) int {
	f, ok := w.(interface{ Fd() uintptr })
	if !ok {
		return DefaultWidth
	}
	fd := int(f.Fd())
	if !term.IsTerminal(fd) {
		return DefaultWidth
	}
	cols, _, err := term.GetSize(fd)
	if err != nil || cols <= 0 {
		return DefaultWidth
	}

	return cols
}

func RenderSkipped(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("incomplete pipeline: the jobs of these includes are missing")
	for _, s := range skipped {
		b.WriteString("\n  ")
		b.WriteString(report.EscapeControl(s))
	}

	return b.String()
}
