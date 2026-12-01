package tree

import (
	"strings"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const downstreamTitle = "child pipelines, not run:"

func RenderDownstream(r events.PipelineResolved, letters bool, depth report.ColorDepth) string {
	if !hasDownstream(r.Jobs) {
		return ""
	}
	marker := "▸"
	if letters {
		marker, depth = ">", report.NoColor
	}
	var b strings.Builder
	b.WriteString(report.PaintNotRun(downstreamTitle, depth))
	writeDownstream(&b, r.Jobs, "  ", report.PaintNotRun(marker, depth))

	return b.String()
}

func hasDownstream(jobs []events.ResolvedJob) bool {
	for _, j := range jobs {
		if j.Downstream != nil {
			return true
		}
	}

	return false
}

func writeDownstream(b *strings.Builder, jobs []events.ResolvedJob, indent, marker string) {
	for _, j := range jobs {
		if j.Downstream == nil {
			continue
		}
		b.WriteString("\n" + indent + marker + " " + report.EscapeControl(j.Name+": "+j.Downstream.Summary))
		if j.Downstream.Pipeline != nil {
			writeDownstream(b, j.Downstream.Pipeline.Jobs, indent+"  ", marker)
		}
	}
}
