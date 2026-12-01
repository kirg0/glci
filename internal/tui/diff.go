package tui

import (
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
)

// The pipelines of A and B name what left a profile without one: workflow or pipe.empty
func RenderDiff(d events.ProfileDiff, a, b *events.PipelineResolved, letters bool) string {
	return RenderDiffColored(d, a, b, letters, report.NoColor)
}

func RenderDiffColored(d events.ProfileDiff, a, b *events.PipelineResolved, letters bool, depth report.ColorDepth) string {
	if len(d.Rows) == 0 {
		return "no differences between profiles " + strconv.Quote(d.A) + " and " + strconv.Quote(d.B) + "\n"
	}

	style := matrixStyleFor(letters)
	shown := style.painted(depth)
	seen := map[cellState]bool{}
	header := []string{matrixJobTitle, report.EscapeControl(d.A), report.EscapeControl(d.B)}
	table, painted := [][]string{header}, [][]string{header}
	for _, row := range d.Rows {
		table = append(table, []string{report.EscapeControl(row.Name), style.diffCell(row.A, a, seen), style.diffCell(row.B, b, seen)})
		painted = append(painted, []string{report.EscapeControl(row.Name), shown.diffCell(row.A, a, seen), shown.diffCell(row.B, b, seen)})
	}

	var out strings.Builder
	writeTable(&out, table, painted)
	if !letters {
		if legend := shown.legend(seen); legend != "" {
			out.WriteString("\n" + legend + "\n")
		}
	}

	return out.String()
}

func (s matrixStyle) diffCell(side events.ProfileSide, r *events.PipelineResolved, seen map[cellState]bool) string {
	cell := s.state(report.CellOf(side), seen)
	if rule := decidedBy(side, r); rule != "" {
		cell += " " + rule
	}

	return cell
}

func decidedBy(side events.ProfileSide, r *events.PipelineResolved) string {
	switch {
	case !side.Created && r != nil && r.Created:
		return "pipe.empty"
	case !side.Created:
		return "workflow"
	case side.RuleDecision == nil:
		return ""
	}
	switch d := side.RuleDecision; d.Kind {
	case events.DecisionRules:
		if d.Matched {
			return "rules #" + strconv.Itoa(d.Index+1)
		}

		return "no rule matched"
	case events.DecisionOnlyExcept:
		return "only/except"
	default:
		return "default"
	}
}
