package resolve

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
)

const checkLimits = "cfg.limits"

// glci's guard against untrusted input (SPEC §24), not a GitLab limit: past it needs and dependencies stay as written
const expansionCeiling = 1 << 14

type matrixPhase struct{}

func NewMatrixPhase() Phase {
	return matrixPhase{}
}

func (matrixPhase) ID() PhaseID { return PhaseMatrix }

func (matrixPhase) Run(_ context.Context, st *State) errs.List {
	st.Jobs = nil
	pipe := st.Typed
	if pipe == nil {
		return errs.List{}
	}

	jobs, groups := expandInstances(pipe, st.Target.MatrixLimit())

	var dropped errs.List
	// A job's instances share these slices read-only, capped so an append copies: ADR-0178
	for i := range jobs {
		if i > 0 && jobs[i].Job == jobs[i-1].Job {
			jobs[i].EffectiveNeeds = jobs[i-1].EffectiveNeeds
			jobs[i].EffectiveDependencies = jobs[i-1].EffectiveDependencies

			continue
		}
		jobs[i].EffectiveNeeds = expandNeeds(jobs[i].Job, groups, &dropped)
		jobs[i].EffectiveDependencies = expandDependencies(jobs[i].Job, groups, &dropped)
	}
	st.Jobs = jobs

	return errs.List{}
}

func expandInstances(pipe *model.Pipeline, limit int) ([]model.ResolvedJob, map[string][]string) {
	jobs := []model.ResolvedJob{}
	for _, name := range pipe.Order {
		job := pipe.Jobs[name]
		if job == nil || strings.HasPrefix(name, ".") {
			continue
		}
		jobs = append(jobs, expandJob(job, limit)...)
	}

	return jobs, instanceGroups(pipe, jobs)
}

// One name per combination, repeats included: needs expand over all of them, dependencies over the distinct ones
func instanceGroups(pipe *model.Pipeline, jobs []model.ResolvedJob) map[string][]string {
	groups := make(map[string][]string)
	if pipe != nil {
		for _, name := range pipe.Order {
			if job := pipe.Jobs[name]; job != nil && !strings.HasPrefix(name, ".") && noInstances(job) {
				groups[name] = []string{}
			}
		}
	}
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job == nil || rj.Instance == 0 {
			continue
		}
		if _, listed := groups[rj.Job.Name]; !listed {
			groups[rj.Job.Name] = combinationNames(rj.Job)
		}
	}

	return groups
}

func combinationNames(job *model.Job) []string {
	if p := job.Parallel; len(p.Matrix) > 0 {
		return needMatrixNames(job.Name, p.Matrix)
	}

	out := make([]string, 0, job.Parallel.Count)
	total := strconv.Itoa(job.Parallel.Count)
	for i := 1; i <= job.Parallel.Count; i++ {
		out = append(out, job.Name+" "+strconv.Itoa(i)+"/"+total)
	}

	return out
}

func noInstances(job *model.Job) bool {
	p := job.Parallel

	return p != nil && p.Matrix != nil && matrixSize(p.Matrix) == 0
}

func expandJob(job *model.Job, limit int) []model.ResolvedJob {
	single := []model.ResolvedJob{{Job: job, Name: job.Name}}
	p := job.Parallel
	switch {
	case p == nil:
		return single
	case noInstances(job):
		return nil
	}

	if len(p.Matrix) == 0 {
		if p.Count < 1 || p.Count > limit {
			return single
		}

		out := make([]model.ResolvedJob, 0, p.Count)
		total := strconv.Itoa(p.Count)
		for i := 1; i <= p.Count; i++ {
			out = append(out, model.ResolvedJob{
				Job:      job,
				Name:     job.Name + " " + strconv.Itoa(i) + "/" + total,
				Instance: i,
				Total:    p.Count,
			})
		}

		return out
	}

	total := matrixSize(p.Matrix)
	if total > limit {
		return single
	}

	out := make([]model.ResolvedJob, 0, total)
	seen := make(map[string]int, total)
	instance := 0
	for _, entry := range p.Matrix {
		forEachCombination(entry, func(values []string) {
			instance++
			rj := model.ResolvedJob{
				Job:      job,
				Name:     matrixName(job.Name, values),
				Instance: instance,
				Total:    total,
				Matrix:   matrixVariables(entry.Order, values),
			}
			// Same name: the first's place, the last's attributes, Total counting both; read off the Normalizer, not observed
			if first, dup := seen[rj.Name]; dup {
				out[first] = rj

				return
			}
			seen[rj.Name] = len(out)
			out = append(out, rj)
		})
	}

	return out
}

func matrixSize(matrix []model.MatrixEntry) int {
	total := 0
	for _, entry := range matrix {
		product := 1
		for _, name := range entry.Order {
			n := len(entry.Values[name])
			if n == 0 {
				product = 0

				break
			}
			if product > (expansionCeiling+1)/n {
				product = expansionCeiling + 1
			} else {
				product *= n
			}
		}
		total = min(total+product, expansionCeiling+1)
	}

	return total
}

func forEachCombination(entry model.MatrixEntry, fn func(values []string)) {
	lists := make([][]string, 0, len(entry.Order))
	for _, name := range entry.Order {
		values := entry.Values[name]
		if len(values) == 0 {
			return
		}
		lists = append(lists, values)
	}
	if len(lists) == 0 {
		return
	}

	index := make([]int, len(lists))
	values := make([]string, len(lists))
	for {
		for k, list := range lists {
			values[k] = list[index[k]]
		}
		fn(values)

		k := len(lists) - 1
		for ; k >= 0; k-- {
			index[k]++
			if index[k] < len(lists[k]) {
				break
			}
			index[k] = 0
		}
		if k < 0 {
			return
		}
	}
}

func matrixName(job string, values []string) string {
	return job + ": [" + strings.Join(values, ", ") + "]"
}

func matrixVariables(names, values []string) model.Variables {
	out := model.Variables{
		Values: make(map[string]model.Variable, len(names)),
		Order:  make([]string, 0, len(names)),
	}
	for k, name := range names {
		out.Values[name] = model.Variable{Value: values[k]}
		out.Order = append(out.Order, name)
	}

	return out
}

func expandNeeds(job *model.Job, groups map[string][]string, warns *errs.List) []model.Need {
	needs := job.Needs
	if needs == nil {
		return nil
	}
	at := errs.At(job.Pos.File, job.Pos.Line, job.Pos.Col)
	ceiling := strconv.Itoa(expansionCeiling)

	sizes := make([]int, len(needs))
	total := 0
	for k, n := range needs {
		names, parallel := groups[n.Job]
		switch {
		case !isJobNeed(n) || !parallel:
			sizes[k] = -1
		case n.Parallel != nil:
			sizes[k] = matrixSize(n.Parallel.Matrix)
			if sizes[k] > expansionCeiling {
				warns.Add(errs.New(checkLimits, at,
					serverText("jobs:"+job.Name+":needs", "config need on "+n.Job+" selects more than "+ceiling+
						" instances through parallel:matrix; it was kept as written")))
				sizes[k] = -1
			}
		default:
			sizes[k] = len(names)
		}
		total = min(total+max(sizes[k], 1), expansionCeiling+1)
	}
	if total > expansionCeiling {
		warns.Add(errs.New(checkLimits, at,
			serverText("jobs:"+job.Name+":needs", "config expands to more than "+ceiling+
				" needs; they were kept as written")))

		return slices.Clip(slices.Clone(needs))
	}

	out := make([]model.Need, 0, total)
	for k, n := range needs {
		if sizes[k] < 0 {
			out = append(out, n)

			continue
		}
		names := groups[n.Job]
		if n.Parallel != nil {
			names = needMatrixNames(n.Job, n.Parallel.Matrix)
		}
		for _, name := range names {
			instance := n
			instance.Job = name
			instance.Parallel = nil
			out = append(out, instance)
		}
	}

	return slices.Clip(out)
}

func needMatrixNames(job string, matrix []model.MatrixEntry) []string {
	var out []string
	for _, entry := range matrix {
		forEachCombination(entry, func(values []string) {
			out = append(out, matrixName(job, values))
		})
	}

	return out
}

func expandDependencies(job *model.Job, groups map[string][]string, warns *errs.List) []string {
	if job.Dependencies == nil {
		return nil
	}
	deps := *job.Dependencies

	total := 0
	for _, name := range deps {
		total = min(total+max(len(groups[name]), 1), expansionCeiling+1)
	}
	if total > expansionCeiling {
		warns.Add(errs.New(checkLimits, errs.At(job.Pos.File, job.Pos.Line, job.Pos.Col),
			serverText("jobs:"+job.Name+":dependencies", "config expands to more than "+
				strconv.Itoa(expansionCeiling)+" names; they were kept as written")))

		return slices.Clip(slices.Clone(deps))
	}

	out := make([]string, 0, total)
	for _, name := range deps {
		if names, parallel := groups[name]; parallel {
			out = append(out, uniqueNames(names)...)

			continue
		}
		out = append(out, name)
	}

	return slices.Clip(out)
}
