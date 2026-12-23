package resolve

import (
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
)

// The order of YamlProcessor#validate_job!: it decides which error is the one reported
func (t *typer) processor(pipe *model.Pipeline) {
	composed, skipped := entryLayerDependencies(pipe)
	for _, jd := range composed {
		t.diags.addTo(t.entries.add(t.jobEntries[jd.job], entryComposed), jd.diag)
	}

	var diags errs.List
	jobs, groups := expandInstances(pipe, t.target.MatrixLimit())
	stages := graph.ComposeStages(pipe.Stages)
	available := t.availableStages(stages)
	stageAt := stageIndices(stages)
	byName := instanceNames(jobs)
	base := make([][]model.Need, len(jobs))

	var deps []string
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job == nil {
			continue
		}
		if i > 0 && jobs[i-1].Job == rj.Job {
			base[i] = base[i-1]
		} else {
			base[i] = expandNeeds(rj.Job, groups, &t.warns)
			deps = expandDependencies(rj.Job, groups, &t.warns)
		}
		t.undeclaredStage(rj, available, &diags)
		if rj.Dependencies != nil && !skipped[rj.Job] {
			processorDependencies(rj, deps, jobs, groups, byName, stageAt, &diags)
		}
		configNeeds(rj, base[i], jobs, groups, byName, stageAt, &diags)
	}
	if cycle := needsCycle(jobs, base, byName); cycle != nil {
		diags.Add(errs.New(checkNeeds, jobPos(jobs[cycle[0]].Job), needsCycleText(jobs, cycle)))
	}
	t.diags.Append(diags)
}

func laterStage(stageAt map[string]int, stage, targetStage string) bool {
	target, targetKnown := stageAt[targetStage]
	if !targetKnown {
		return true
	}
	own, ownKnown := stageAt[stage]

	return ownKnown && target > own
}
