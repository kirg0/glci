package resolve

import (
	"strings"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/graph"
	"github.com/kiril/glci/internal/model"
)

const (
	depsSamePipeline     = "corresponding to dependencies must be from the same pipeline"
	depsNotInNeedsSuffix = " should be part of needs"
	depUndefined         = " job: undefined dependency: "
	depForwardPrefix     = " job: dependency "
	depForwardSuffix     = " is not defined in current or prior stages"
	depsNotInNeedsPrefix = "the "
)

func (t *typer) dependencies(pipe *model.Pipeline, asTemplate bool) {
	if asTemplate {
		return
	}
	var dropped errs.List
	jobs, groups := expandInstances(pipe, t.target.MatrixLimit(), &dropped)
	composed, processor := staticDependencies(pipe, jobs, groups)
	for _, jd := range composed {
		t.diags.addTo(t.entries.add(t.jobEntries[jd.job], entryComposed), jd.diag)
	}
	t.diags.Append(processor)
}

type jobDiag struct {
	job  string
	diag errs.Error
}

// Entry::Job's layer, then YamlProcessor's; the second never runs once any entry fails: ADR-0198
func staticDependencies(pipe *model.Pipeline, jobs []model.ResolvedJob, groups map[string][]string) ([]jobDiag, errs.List) {
	var composed []jobDiag
	var diags errs.List
	skipped := make(map[*model.Job]bool)
	for _, name := range pipe.Order {
		job := pipe.Jobs[name]
		if job == nil || strings.HasPrefix(name, ".") || job.Dependencies == nil {
			continue
		}
		if hasProjectNeed(job.Needs) {
			skipped[job] = true

			continue
		}
		if text, refused := entryDependencies(job); refused {
			composed = append(composed, jobDiag{job: name, diag: errs.New(checkDependencies, jobPos(job), text)})
			skipped[job] = true
		}
	}

	byName := instanceNames(jobs)
	stageAt := stageIndices(graph.ComposeStages(pipe.Stages))
	var dropped errs.List
	var deps []string
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job == nil || rj.Dependencies == nil || skipped[rj.Job] {
			continue
		}
		if i == 0 || jobs[i-1].Job != rj.Job {
			deps = expandDependencies(rj.Job, groups, &dropped)
		}
		processorDependencies(rj, deps, jobs, groups, byName, stageAt, &diags)
	}

	return composed, diags
}

func entryDependencies(job *model.Job) (string, bool) {
	deps := *job.Dependencies
	if len(deps) == 0 || len(job.Needs) == 0 {
		return "", false
	}

	loc := "jobs:" + job.Name
	named := make(map[string]bool, len(job.Needs))
	hasJob, hasCross := false, false
	for _, n := range job.Needs {
		switch {
		case isJobNeed(n):
			hasJob = true
			named[n.Job] = true
		case n.Pipeline != "" && n.Job != "":
			hasCross = true
		}
	}
	if !hasJob && hasCross {
		return entryText(loc, "needs", depsSamePipeline), true
	}

	var missing []string
	for _, d := range deps {
		if !named[d] {
			missing = append(missing, d)
		}
	}
	if len(missing) == 0 {
		return "", false
	}

	return entryText(loc, "dependencies", depsNotInNeedsPrefix+strings.Join(missing, ", ")+depsNotInNeedsSuffix), true
}

func processorDependencies(rj *model.ResolvedJob, deps []string, jobs []model.ResolvedJob, groups map[string][]string,
	byName, stageAt map[string]int, diags *errs.List,
) {
	at := jobPos(rj.Job)
	jobStage, jobKnown := stageAt[rj.Stage]
	for _, d := range deps {
		t, found := lookupJob(d, byName, groups)
		if !found {
			diags.Add(errs.New(checkDependencies, at, rj.Name+depUndefined+d))

			continue
		}
		depStage, depKnown := stageAt[jobs[t].Stage]
		if jobKnown && depKnown && depStage > jobStage {
			diags.Add(errs.New(checkDependencies, at, rj.Name+depForwardPrefix+d+depForwardSuffix))
		}
	}
}

func hasProjectNeed(needs []model.Need) bool {
	for _, n := range needs {
		if n.Project != "" && n.Pipeline == "" {
			return true
		}
	}

	return false
}
