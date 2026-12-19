package resolve

import (
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
)

const (
	depsSamePipeline     = "corresponding to dependencies must be from the same pipeline"
	depsNotInNeedsSuffix = " should be part of needs"
	depUndefined         = " job: undefined dependency: "
	depForwardPrefix     = " job: dependency "
	depForwardSuffix     = " is not defined in current or prior stages"
	depsNotInNeedsPrefix = "the "
)

type jobDiag struct {
	job  string
	diag errs.Error
}

// Entry::Job's layer, then YamlProcessor's; the second never runs once any entry fails: ADR-0198
func entryLayerDependencies(pipe *model.Pipeline) ([]jobDiag, map[*model.Job]bool) {
	var composed []jobDiag
	skipped := make(map[*model.Job]bool)
	for _, name := range pipe.Order {
		job := pipe.Jobs[name]
		if job == nil || strings.HasPrefix(name, ".") || job.Dependencies == nil {
			continue
		}
		if foreignNeed(job.Needs) {
			skipped[job] = true

			continue
		}
		if text, refused := entryDependencies(job); refused {
			composed = append(composed, jobDiag{job: name, diag: errs.New(checkDependencies, jobPos(job), text)})
			skipped[job] = true
		}
	}

	return composed, skipped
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
	for _, d := range deps {
		t, found := lookupJob(d, byName, groups)
		if !found {
			diags.Add(errs.New(checkDependencies, at, rj.Name+depUndefined+d))

			continue
		}
		if laterStage(stageAt, rj.Stage, jobs[t].Stage) {
			diags.Add(errs.New(checkDependencies, at, rj.Name+depForwardPrefix+d+depForwardSuffix))
		}
	}
}

func foreignNeed(needs []model.Need) bool {
	for _, n := range needs {
		if keys := modelNeedKeys(n); keys.project || keys.jobVerdict(false) != needAccepted {
			return true
		}
	}

	return false
}
