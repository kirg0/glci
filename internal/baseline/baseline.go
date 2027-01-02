package baseline

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/model"
)

const (
	Schema = "glci.v1"
	Kind   = "baseline"
)

const (
	ParallelCount  = "count"
	ParallelMatrix = "matrix"
)

const (
	stagePre  = ".pre"
	stagePost = ".post"
)

const (
	schedulingStage = "stage"
	schedulingDAG   = "dag"
)

type File struct {
	Schema      string  `json:"schema"`
	Kind        string  `json:"kind"`
	GeneratedBy string  `json:"generated_by"`
	Entries     []Entry `json:"entries"`
}

type Key struct {
	Fixture *string `json:"fixture"`
	Profile string  `json:"profile"`
}

type Entry struct {
	Key
	Stages []string `json:"stages"`
	Jobs   []Job    `json:"jobs"`
}

type Job struct {
	Name         string    `json:"name"`
	Stage        string    `json:"stage"`
	When         string    `json:"when"`
	AllowFailure bool      `json:"allow_failure"`
	Needs        []Need    `json:"needs"`
	Parallel     *Parallel `json:"parallel"`

	SchedulingType string `json:"scheduling_type"`
}

type Need struct {
	Job       string `json:"job"`
	Optional  bool   `json:"optional"`
	Artifacts bool   `json:"artifacts"`
}

type Parallel struct {
	Kind      string   `json:"kind"`
	Total     int      `json:"total,omitempty"`
	Instances []string `json:"instances,omitempty"`
}

func (k Key) FixtureName() string {
	if k.Fixture == nil {
		return ""
	}

	return *k.Fixture
}

func CompareKeys(a, b Key) int {
	switch {
	case a.Fixture == nil && b.Fixture != nil:
		return -1
	case a.Fixture != nil && b.Fixture == nil:
		return 1
	}
	if c := cmp.Compare(a.FixtureName(), b.FixtureName()); c != 0 {
		return c
	}

	return cmp.Compare(a.Profile, b.Profile)
}

// GitLab creates no pipeline of .pre and .post jobs alone, SPEC §4.3: such a run records no job either
func Snapshot(key Key, workflowCreated bool, stages []string, jobs []model.ResolvedJob) Entry {
	entry := Entry{Key: key, Stages: []string{}, Jobs: []Job{}}
	if !workflowCreated || !hasRegularJob(jobs) {
		return entry
	}

	index := make(map[string]int, len(stages))
	for i, s := range stages {
		index[s] = i
	}
	byName := map[string]int{}
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job == nil || !rj.Included {
			continue
		}
		at, seen := byName[rj.Job.Name]
		if !seen {
			byName[rj.Job.Name] = len(entry.Jobs)
			entry.Jobs = append(entry.Jobs, jobOf(rj))

			continue
		}
		if p := entry.Jobs[at].Parallel; p != nil && p.Kind == ParallelMatrix {
			p.Instances = append(p.Instances, instanceName(rj))
		}
	}

	used := map[string]bool{}
	for _, j := range entry.Jobs {
		used[j.Stage] = true
	}
	for _, s := range stages {
		if used[s] {
			entry.Stages = append(entry.Stages, s)
		}
	}
	stageIndex := func(name string) int {
		if i, ok := index[name]; ok {
			return i
		}

		return len(stages)
	}
	slices.SortStableFunc(entry.Jobs, func(a, b Job) int {
		if c := cmp.Compare(stageIndex(a.Stage), stageIndex(b.Stage)); c != 0 {
			return c
		}

		return cmp.Compare(a.Name, b.Name)
	})

	return entry
}

func hasRegularJob(jobs []model.ResolvedJob) bool {
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job != nil && rj.Included && rj.Stage != stagePre && rj.Stage != stagePost {
			return true
		}
	}

	return false
}

func jobOf(rj *model.ResolvedJob) Job {
	job := Job{
		Name:         rj.Job.Name,
		Stage:        rj.Stage,
		When:         string(rj.EffectiveWhen),
		AllowFailure: rj.EffectiveAllowFailure.Allowed,
		Needs:        needsOf(rj.EffectiveNeeds),

		SchedulingType: schedulingStage,
	}
	if rj.DAG() {
		job.SchedulingType = schedulingDAG
	}
	if rj.Instance > 0 && rj.Parallel != nil {
		if len(rj.Parallel.Matrix) == 0 {
			job.Parallel = &Parallel{Kind: ParallelCount, Total: rj.Total}
		} else {
			job.Parallel = &Parallel{Kind: ParallelMatrix, Instances: []string{instanceName(rj)}}
		}
	}

	return job
}

// The suffix alone, as SPEC §4.5 writes it: the job name is the entry's own
func instanceName(rj *model.ResolvedJob) string {
	if rest, ok := strings.CutPrefix(rj.Name, rj.Job.Name+": "); ok {
		return rest
	}

	return rj.Name
}

// Cross-project and pipeline needs are no edge of this pipeline, as in pipeline_resolved
func needsOf(needs []model.Need) []Need {
	out := make([]Need, 0, len(needs))
	seen := map[string]bool{}
	for _, n := range needs {
		if n.Project != "" || n.Pipeline != "" || seen[n.Job] {
			continue
		}
		seen[n.Job] = true
		out = append(out, Need{Job: n.Job, Optional: n.Optional, Artifacts: n.Artifacts == nil || *n.Artifacts})
	}
	slices.SortFunc(out, func(a, b Need) int { return cmp.Compare(a.Job, b.Job) })

	return out
}

func New(generatedBy string, entries []Entry) File {
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(a, b Entry) int { return CompareKeys(a.Key, b.Key) })
	if sorted == nil {
		sorted = []Entry{}
	}

	return File{Schema: Schema, Kind: Kind, GeneratedBy: generatedBy, Entries: sorted}
}

func Encode(f File) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

type DecodeError struct {
	Problems []string
}

func (e *DecodeError) Error() string { return strings.Join(e.Problems, "; ") }

// Every problem at once; unknown fields are allowed, glci.v1 grows by adding them, SPEC §16.1
func Decode(data []byte) (File, error) {
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, &DecodeError{Problems: []string{"not JSON: " + err.Error()}}
	}

	var problems []error
	if f.Schema != Schema {
		problems = append(problems, fmt.Errorf("schema is %q, want %q", f.Schema, Schema))
	}
	if f.Kind != Kind {
		problems = append(problems, fmt.Errorf("kind is %q, want %q", f.Kind, Kind))
	}
	if f.Entries == nil {
		f.Entries = []Entry{}
	}
	seen := map[string]bool{}
	for i := range f.Entries {
		e := &f.Entries[i]
		at := fmt.Sprintf("entries[%d]", i)
		problems = append(problems, entryProblems(at, e)...)
		id := e.FixtureName() + "\x00" + e.Profile
		if e.Fixture == nil {
			id = "\x00null\x00" + e.Profile
		}
		if seen[id] {
			problems = append(problems, fmt.Errorf("%s: fixture %s and profile %q are recorded twice", at, fixtureText(e.Key), e.Profile))
		}
		seen[id] = true
	}
	if len(problems) > 0 {
		out := &DecodeError{}
		for _, p := range problems {
			out.Problems = append(out.Problems, p.Error())
		}

		return File{}, out
	}

	return f, nil
}

func entryProblems(at string, e *Entry) []error {
	var problems []error
	if e.Profile == "" {
		problems = append(problems, fmt.Errorf("%s: profile is empty", at))
	}
	if e.Stages == nil {
		e.Stages = []string{}
	}
	stages := map[string]bool{}
	e.Stages = slices.DeleteFunc(e.Stages, func(s string) bool {
		repeated := stages[s]
		stages[s] = true

		return repeated
	})
	if e.Jobs == nil {
		e.Jobs = []Job{}
	}
	names := map[string]bool{}
	for k := range e.Jobs {
		j := &e.Jobs[k]
		jat := fmt.Sprintf("%s.jobs[%d]", at, k)
		if j.Name == "" {
			problems = append(problems, fmt.Errorf("%s: name is empty", jat))
		}
		if names[j.Name] {
			problems = append(problems, fmt.Errorf("%s: job %q is recorded twice", jat, j.Name))
		}
		names[j.Name] = true
		if j.Needs == nil {
			j.Needs = []Need{}
		}
		if p := j.Parallel; p != nil {
			switch {
			case p.Kind == ParallelCount && p.Total < 1:
				problems = append(problems, fmt.Errorf("%s: parallel of kind count has no total", jat))
			case p.Kind == ParallelMatrix && len(p.Instances) == 0:
				problems = append(problems, fmt.Errorf("%s: parallel of kind matrix has no instances", jat))
			case p.Kind != ParallelCount && p.Kind != ParallelMatrix:
				problems = append(problems, fmt.Errorf("%s: parallel kind is %q, want %q or %q", jat, p.Kind, ParallelCount, ParallelMatrix))
			}
		}
	}

	return problems
}

func fixtureText(k Key) string {
	if k.Fixture == nil {
		return "null"
	}

	return fmt.Sprintf("%q", *k.Fixture)
}
