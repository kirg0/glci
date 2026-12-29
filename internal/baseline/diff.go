package baseline

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

type Pair string

const (
	PairBoth         Pair = "both"
	PairRunOnly      Pair = "run_only"
	PairBaselineOnly Pair = "baseline_only"
)

const (
	FieldJob            = "job"
	FieldStages         = "stages"
	FieldNeeds          = "needs"
	FieldStage          = "stage"
	FieldWhen           = "when"
	FieldAllowFailure   = "allow_failure"
	FieldParallel       = "parallel"
	FieldNeedsOptional  = "needs.optional"
	FieldNeedsArtifacts = "needs.artifacts"
	FieldSchedulingType = "scheduling_type"
)

type Item struct {
	Job   string
	Field string
	Value string
}

type Change struct {
	Job   string
	Field string
	Need  string
	From  string
	To    string
}

type PairDiff struct {
	Key
	Pair    Pair
	Added   []Item
	Removed []Item
	Changed []Change
}

func (d PairDiff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Changed) == 0
}

type Report struct {
	// Pairs with a difference and pairs present on one side only, by key
	Pairs    []PairDiff
	Compared int
	Run      int
}

// Pairs on one side only are reported and do not drift: a run over part of the fixtures stays green. Comparing nothing
// at all does drift, or a run that matches no pair of the baseline would pass in CI
func (r Report) Drift() bool {
	return slices.ContainsFunc(r.Pairs, func(p PairDiff) bool { return PairDrifts(p.Pair, p.Empty(), r.Disjoint()) })
}

func (r Report) Disjoint() bool {
	return r.Run > 0 && r.Compared == 0
}

// A disjoint run reports every entry of its own as run_only, so Drift needs no case of its own for it
func PairDrifts(pair Pair, empty, disjoint bool) bool {
	switch pair {
	case PairBoth:
		return !empty
	case PairRunOnly:
		return disjoint
	default:
		return false
	}
}

func Diff(base, run []Entry) Report {
	rep := Report{Run: len(run)}
	baseAt := make(map[int]bool, len(base))
	for _, r := range run {
		i := slices.IndexFunc(base, func(b Entry) bool { return CompareKeys(b.Key, r.Key) == 0 })
		if i < 0 {
			rep.Pairs = append(rep.Pairs, PairDiff{Key: r.Key, Pair: PairRunOnly, Added: []Item{}, Removed: []Item{}, Changed: []Change{}})

			continue
		}
		baseAt[i] = true
		rep.Compared++
		if d := diffEntry(base[i], r); !d.Empty() {
			rep.Pairs = append(rep.Pairs, d)
		}
	}
	for i, b := range base {
		if !baseAt[i] {
			rep.Pairs = append(rep.Pairs, PairDiff{Key: b.Key, Pair: PairBaselineOnly, Added: []Item{}, Removed: []Item{}, Changed: []Change{}})
		}
	}
	slices.SortStableFunc(rep.Pairs, func(a, b PairDiff) int { return CompareKeys(a.Key, b.Key) })

	return rep
}

func diffEntry(base, run Entry) PairDiff {
	d := PairDiff{Key: run.Key, Pair: PairBoth, Added: []Item{}, Removed: []Item{}, Changed: []Change{}}

	for _, s := range base.Stages {
		if !slices.Contains(run.Stages, s) {
			d.Removed = append(d.Removed, Item{Field: FieldStages, Value: s})
		}
	}
	for _, s := range run.Stages {
		if !slices.Contains(base.Stages, s) {
			d.Added = append(d.Added, Item{Field: FieldStages, Value: s})
		}
	}
	from, to := common(base.Stages, run.Stages), common(run.Stages, base.Stages)
	if !slices.Equal(from, to) {
		d.Changed = append(d.Changed, Change{Field: FieldStages, From: strings.Join(from, ", "), To: strings.Join(to, ", ")})
	}

	for _, b := range base.Jobs {
		r, ok := findJob(run.Jobs, b.Name)
		if !ok {
			d.Removed = append(d.Removed, Item{Job: b.Name, Field: FieldJob})

			continue
		}
		diffJob(&d, b, r)
	}
	for _, r := range run.Jobs {
		if _, ok := findJob(base.Jobs, r.Name); !ok {
			d.Added = append(d.Added, Item{Job: r.Name, Field: FieldJob})
		}
	}

	slices.SortStableFunc(d.Added, compareItems)
	slices.SortStableFunc(d.Removed, compareItems)
	slices.SortStableFunc(d.Changed, compareChanges)

	return d
}

func diffJob(d *PairDiff, b, r Job) {
	changed := func(field, from, to string) {
		if from != to {
			d.Changed = append(d.Changed, Change{Job: b.Name, Field: field, From: from, To: to})
		}
	}
	changed(FieldStage, b.Stage, r.Stage)
	changed(FieldWhen, b.When, r.When)
	changed(FieldAllowFailure, strconv.FormatBool(b.AllowFailure), strconv.FormatBool(r.AllowFailure))
	changed(FieldParallel, ParallelText(b.Parallel), ParallelText(r.Parallel))
	if b.SchedulingType != "" {
		changed(FieldSchedulingType, b.SchedulingType, r.SchedulingType)
	}

	for _, bn := range b.Needs {
		i := slices.IndexFunc(r.Needs, func(n Need) bool { return n.Job == bn.Job })
		if i < 0 {
			d.Removed = append(d.Removed, Item{Job: b.Name, Field: FieldNeeds, Value: bn.Job})

			continue
		}
		rn := r.Needs[i]
		if bn.Optional != rn.Optional {
			d.Changed = append(d.Changed, Change{Job: b.Name, Field: FieldNeedsOptional, Need: bn.Job,
				From: strconv.FormatBool(bn.Optional), To: strconv.FormatBool(rn.Optional)})
		}
		if bn.Artifacts != rn.Artifacts {
			d.Changed = append(d.Changed, Change{Job: b.Name, Field: FieldNeedsArtifacts, Need: bn.Job,
				From: strconv.FormatBool(bn.Artifacts), To: strconv.FormatBool(rn.Artifacts)})
		}
	}
	for _, rn := range r.Needs {
		if !slices.ContainsFunc(b.Needs, func(n Need) bool { return n.Job == rn.Job }) {
			d.Added = append(d.Added, Item{Job: b.Name, Field: FieldNeeds, Value: rn.Job})
		}
	}
}

func ParallelText(p *Parallel) string {
	switch {
	case p == nil:
		return "none"
	case p.Kind == ParallelCount:
		return "count " + strconv.Itoa(p.Total)
	default:
		return p.Kind + " " + strings.Join(p.Instances, "; ")
	}
}

func findJob(jobs []Job, name string) (Job, bool) {
	i := slices.IndexFunc(jobs, func(j Job) bool { return j.Name == name })
	if i < 0 {
		return Job{}, false
	}

	return jobs[i], true
}

func common(order, other []string) []string {
	out := []string{}
	for _, s := range order {
		if slices.Contains(other, s) {
			out = append(out, s)
		}
	}

	return out
}

func compareItems(a, b Item) int {
	return cmp.Or(cmp.Compare(a.Job, b.Job), cmp.Compare(a.Field, b.Field), cmp.Compare(a.Value, b.Value))
}

func compareChanges(a, b Change) int {
	return cmp.Or(cmp.Compare(a.Job, b.Job), cmp.Compare(a.Field, b.Field), cmp.Compare(a.Need, b.Need))
}
