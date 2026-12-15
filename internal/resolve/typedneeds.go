package resolve

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
)

const (
	needUndefined     = " job: undefined need: "
	needForwardPrefix = " job: need "
	needForwardSuffix = " is not defined in current or prior stages"
	needLongPrefix    = " job: need `"
	needLongSuffix    = "` " + nameAttr + " " + textNameTooLong
)

const needNameMax = jobNameMax

const needDuplicated = " has the following needs duplicated: "

func (t *typer) needs(pipe *model.Pipeline, asTemplate bool) {
	if asTemplate {
		return
	}
	var dropped errs.List
	jobs, groups := expandInstances(pipe, t.target.MatrixLimit(), &dropped)
	t.diags.Append(staticNeeds(pipe.Stages, jobs, groups))
}

// A longer cycle is glci's "a -> b -> a": the server's TSort text is not taken (oracle-open)
func staticNeeds(declared []string, jobs []model.ResolvedJob, groups map[string][]string) errs.List {
	var diags errs.List
	byName := instanceNames(jobs)
	base := baseNeeds(jobs, groups)
	stageAt := stageIndices(graph.ComposeStages(declared))

	for i := range jobs {
		configNeeds(&jobs[i], base[i], jobs, groups, byName, stageAt, &diags)
	}
	if cycle := needsCycle(jobs, base, byName); cycle != nil {
		diags.Add(errs.New(checkNeeds, jobPos(jobs[cycle[0]].Job), needsCycleText(jobs, cycle)))
	}

	return diags
}

func stageIndices(stages []string) map[string]int {
	out := make(map[string]int, len(stages))
	for i, s := range stages {
		if _, seen := out[s]; !seen {
			out[s] = i
		}
	}

	return out
}

func configNeeds(rj *model.ResolvedJob, base []model.Need, jobs []model.ResolvedJob, groups map[string][]string,
	byName, stageAt map[string]int, diags *errs.List,
) {
	if rj.Job == nil {
		return
	}
	at := jobPos(rj.Job)
	jobStage, jobKnown := stageAt[rj.Stage]
	report := func(n model.Need, groups map[string][]string) {
		t, found := lookupJob(n.Job, byName, groups)
		if !found {
			if !n.Optional {
				diags.Add(errs.New(checkNeeds, at, rj.Name+needUndefined+n.Job))
			}

			return
		}
		if utf8.RuneCountInString(n.Job) > needNameMax {
			diags.Add(errs.New(checkNeeds, at,
				rj.Name+needLongPrefix+n.Job+needLongSuffix+strconv.Itoa(needNameMax)+" characters)"))

			// One diagnostic per need: error! stops at the first failing branch, ADR-0181 D3
			return
		}
		depStage, depKnown := stageAt[jobs[t].Stage]
		if jobKnown && depKnown && depStage > jobStage {
			diags.Add(errs.New(checkNeeds, at, rj.Name+needForwardPrefix+n.Job+needForwardSuffix))
		}
	}
	list := func(needs []model.Need, groups map[string][]string) {
		for _, n := range needs {
			if isJobNeed(n) {
				report(n, groups)
			}
		}
		if dups := duplicatedNeeds(needs); len(dups) > 0 {
			diags.Add(errs.New(checkNeeds, at, rj.Name+needDuplicated+strings.Join(dups, ", ")))
		}
	}

	// Past expansionCeiling expandNeeds keeps the base needs as written; a rule's needs are never expanded
	list(base, groups)
	for k := range rj.Rules {
		list(rj.Rules[k].Needs, nil)
	}
}

// Read off needs.select { count > 1 }.uniq, not measured (oracle-open)
func duplicatedNeeds(needs []model.Need) []string {
	count := make(map[string]int, len(needs))
	for _, n := range needs {
		if isJobNeed(n) {
			count[n.Job]++
		}
	}

	var out []string
	for _, n := range needs {
		if !isJobNeed(n) || count[n.Job] < 2 {
			continue
		}
		out = append(out, n.Job)
		count[n.Job] = 0
	}

	return out
}
