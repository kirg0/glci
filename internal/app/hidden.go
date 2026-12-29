package app

import (
	"maps"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
)

type HiddenJob struct {
	Name string
	Pos  errs.Position
}

// Hidden jobs are the product of a template, SPEC §4.4, yet no member of the pipeline: phases 10-12 leave them out
func hiddenJobs(res LintResult) []HiddenJob {
	if !res.asTemplate || res.Pipeline == nil {
		return nil
	}

	var out []HiddenJob
	for _, name := range slices.Sorted(maps.Keys(res.Pipeline.Jobs)) {
		job := res.Pipeline.Jobs[name]
		if job == nil || !strings.HasPrefix(name, ".") {
			continue
		}
		out = append(out, HiddenJob{Name: name, Pos: errs.At(job.Pos.File, job.Pos.Line, job.Pos.Col)})
	}

	return out
}

func announceHidden(opts LintOptions, res LintResult) []HiddenJob {
	hidden := hiddenJobs(res)
	if len(hidden) > 0 && opts.OnHidden != nil {
		opts.OnHidden(hidden)
	}

	return hidden
}

func emitHidden(em *events.Emitter, hidden []HiddenJob) {
	for _, h := range hidden {
		em.Emit(events.TypeHiddenJobListed, events.HiddenJobListed{Name: h.Name, Pos: eventPos(h.Pos)})
	}
}
