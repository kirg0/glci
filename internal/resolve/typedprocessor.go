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

	var dropped, diags errs.List
	jobs, groups := expandInstances(pipe, t.target.MatrixLimit(), &dropped)
	stages := graph.ComposeStages(pipe.Stages)
	available := uniqueStages(stages)
	stageAt := stageIndices(stages)
	byName := instanceNames(jobs)
	base := baseNeeds(jobs, groups)

	var deps []string
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job == nil {
			continue
		}
		t.undeclaredStage(rj, available, &diags)
		if rj.Dependencies != nil && !skipped[rj.Job] {
			if i == 0 || jobs[i-1].Job != rj.Job {
				deps = expandDependencies(rj.Job, groups, &dropped)
			}
			processorDependencies(rj, deps, jobs, groups, byName, stageAt, &diags)
		}
		configNeeds(rj, base[i], jobs, groups, byName, stageAt, &diags)
	}
	// A longer cycle is glci's "a -> b -> a": the server's TSort text is not taken (oracle-open)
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
