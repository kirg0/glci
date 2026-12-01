package resolve

import (
	"context"
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/graph"
	"github.com/kiril/glci/internal/model"
)

const (
	checkNeeds         = "cfg.needs"
	checkNeedsExcluded = "job.needs.excluded"
)

const cyclePrefix = "The pipeline has circular dependencies: "

type graphPhase struct{}

func NewGraphPhase() Phase {
	return graphPhase{}
}

func (graphPhase) ID() PhaseID { return PhaseGraph }

// A cycle only rule needs close is reported here; whether GitLab finds it is oracle-open
func (graphPhase) Run(_ context.Context, st *State) errs.List {
	st.Graph = nil
	if st.Jobs == nil {
		return errs.List{}
	}
	if wf := st.Workflow; wf != nil && !wf.Created {
		return errs.List{}
	}

	var diags errs.List
	jobs := st.Jobs
	byName := instanceNames(jobs)
	base := baseNeeds(jobs)
	stages := graph.ComposeStages(stagesOf(st.Typed))

	// Phase 8 reports this cycle; it is found again only so the graph's is not said twice
	configCycle := needsCycle(jobs, base, byName)

	limit := st.Target.Limits.WithDefaults().CINeedsSizeLimit
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job == nil || !rj.Included {
			continue
		}
		profileNeeds(rj, base[i], jobs, byName, limit, &diags)
	}

	g := graph.Build(stages, jobs)
	if g.Cycle != nil && configCycle == nil {
		cycle := make([]int, 0, len(g.Cycle))
		for _, n := range g.Cycle {
			cycle = append(cycle, g.Nodes[n].Job)
		}
		diags.Add(errs.New(checkNeeds, jobPos(jobs[cycle[0]].Job), needsCycleText(jobs, cycle)))
	}
	st.Graph = g

	return diags
}

func stagesOf(pipe *model.Pipeline) []string {
	if pipe == nil {
		return nil
	}

	return pipe.Stages
}

func instanceNames(jobs []model.ResolvedJob) map[string]int {
	out := make(map[string]int, len(jobs))
	for i := range jobs {
		if jobs[i].Job == nil {
			continue
		}
		if _, dup := out[jobs[i].Name]; !dup {
			out[jobs[i].Name] = i
		}
	}

	return out
}

// A parallel job's name stands for its instances
func lookupJob(name string, byName map[string]int, groups map[string][]string) (int, bool) {
	if t, found := byName[name]; found {
		return t, true
	}
	if names := groups[name]; len(names) > 0 {
		t, found := byName[names[0]]

		return t, found
	}

	return 0, false
}

// Needs before any rule: Seed::Build checks these, not the rule's, ADR-0178
func baseNeeds(jobs []model.ResolvedJob) [][]model.Need {
	groups := make(map[string][]string)
	for i := range jobs {
		if rj := &jobs[i]; rj.Job != nil && rj.Instance > 0 {
			groups[rj.Job.Name] = append(groups[rj.Job.Name], rj.Name)
		}
	}

	out := make([][]model.Need, len(jobs))
	var dropped errs.List
	for i := range jobs {
		job := jobs[i].Job
		if job == nil {
			continue
		}
		if i > 0 && jobs[i-1].Job == job {
			out[i] = out[i-1]

			continue
		}
		out[i] = expandNeeds(job, groups, &dropped)
	}

	return out
}

func needsCycle(jobs []model.ResolvedJob, base [][]model.Need, byName map[string]int) []int {
	preds := make([][]int, len(jobs))
	for i := range jobs {
		for _, n := range base[i] {
			if !isJobNeed(n) {
				continue
			}
			if t, found := byName[n.Job]; found {
				preds[i] = append(preds[i], t)
			}
		}
	}
	return graph.FindCycle(preds)
}

func needsCycleText(jobs []model.ResolvedJob, cycle []int) string {
	names := make([]string, 0, len(cycle))
	for _, i := range cycle {
		names = append(names, jobs[i].Name)
	}
	if len(names) == 1 {
		return cyclePrefix + "self-dependency: " + names[0]
	}

	return cyclePrefix + strings.Join(names, " -> ") + " -> " + names[0]
}

func profileNeeds(rj *model.ResolvedJob, base []model.Need, jobs []model.ResolvedJob, byName map[string]int,
	limit int, diags *errs.List,
) {
	count := 0
	for _, n := range base {
		if isJobNeed(n) {
			count++
		}
	}
	if count > limit {
		diags.Add(errs.New(checkNeeds, jobPos(rj.Job), rj.Name+": one job can only need "+strconv.Itoa(limit)+
			" others, but you have listed "+strconv.Itoa(count)+". See needs keyword documentation for more details"))
	}

	for _, n := range base {
		if !isJobNeed(n) || n.Optional {
			continue
		}
		t, found := byName[n.Job]
		if !found || jobs[t].Included {
			continue
		}
		diags.Add(errs.New(checkNeedsExcluded, jobPos(rj.Job), "'"+rj.Name+"' job needs '"+n.Job+"' job, but '"+n.Job+
			"' does not exist in the pipeline. This might be because of the only, except, or rules keywords."+
			" To need a job that sometimes does not exist in the pipeline, use needs:optional."))
	}
}

func jobPos(job *model.Job) errs.Position {
	if job == nil {
		return errs.Position{}
	}

	return errs.At(job.Pos.File, job.Pos.Line, job.Pos.Col)
}
