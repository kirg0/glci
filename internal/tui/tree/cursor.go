package tree

import (
	"slices"

	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type Cursor struct {
	// The first job when the diagram has none of this name
	Job   string
	Style lipgloss.Style
	// Cells of the graph already off the screen on the left
	Left int
}

type Job struct {
	Name         string
	Column, Line int
}

type Diagram struct {
	Text string
	Jobs []Job
	// -1 when there are no jobs
	At   int
	Left int
}

func Draw(r events.PipelineResolved, hidden []string, graph bool, width int, letters bool, depth report.ColorDepth, cursor Cursor) Diagram {
	return drawWithHidden(r, hidden, graph, width, letters, depth, &cursor)
}

func (c *Cursor) find(jobs []Job, b brush) (int, brush) {
	if len(jobs) == 0 {
		return -1, b
	}
	at := max(slices.IndexFunc(jobs, func(j Job) bool { return j.Name == c.Job }), 0)
	b.selected, b.style = jobs[at].Name, c.Style

	return at, b
}
