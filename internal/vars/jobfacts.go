package vars

import (
	"slices"
	"strings"
)

type JobFactTable struct {
	names []string
	rows  map[string]Def
}

func NewJobFactTable() *JobFactTable {
	filter := NewFilter("", false, MomentRules)
	t := &JobFactTable{rows: map[string]Def{}}
	for _, d := range Table() {
		if describesJob(d.Name) && filter.Allows(d.Name, false) {
			t.names = append(t.names, d.Name)
			t.rows[d.Name] = d
		}
	}
	return t
}

func describesJob(name string) bool {
	return slices.ContainsFunc([]string{"CI_JOB_", "CI_NODE_", environmentPrefix}, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	})
}

// The environment is asked for on the first read of a CI_ENVIRONMENT_* name: its name is expanded with the other facts
// and the variables of the job. Nil is a job without environment:
func (t *JobFactTable) Of(job Job, environment func() Environment) *JobFacts {
	return &JobFacts{table: t, job: job, environment: environment}
}

type JobFacts struct {
	table       *JobFactTable
	job         Job
	environment func() Environment
	synth       *synth
}

func (f *JobFacts) holds(name string) bool {
	if f == nil {
		return false
	}
	_, ok := f.table.rows[name]
	return ok
}

func (f *JobFacts) lookup(name string) (Var, bool) {
	if !f.holds(name) {
		return Var{}, false
	}
	if f.environment != nil && strings.HasPrefix(name, environmentPrefix) {
		environment := f.environment
		f.environment = nil
		f.job.Environment = environment()
	}
	if f.synth == nil {
		f.synth = &synth{f: Facts{Job: &f.job}, moment: MomentRules, defs: f.table.rows, built: map[string]Predef{}, busy: map[string]bool{}}
	}
	p := f.synth.get(name)
	if !p.Defined {
		return Var{}, false
	}
	return p.variable(), true
}

func (f *JobFacts) defined() []Var {
	if f == nil {
		return nil
	}
	var out []Var
	for _, n := range f.table.names {
		if v, ok := f.lookup(n); ok {
			out = append(out, v)
		}
	}
	return out
}

type underlay struct {
	facts  *JobFacts
	hidden map[string]Level
	// An expanded collection keeps no definition under a winner
	flat bool
}

func (u *underlay) lookup(name string) (Var, bool) {
	if u == nil {
		return Var{}, false
	}
	if _, gone := u.hidden[name]; gone {
		return Var{}, false
	}
	return u.facts.lookup(name)
}

func (u *underlay) flattened() *underlay {
	if u == nil {
		return nil
	}
	return &underlay{facts: u.facts, hidden: u.hidden, flat: true}
}

func (c Collection) settled() Collection {
	u := c.under
	if u == nil {
		return c
	}
	c.under = nil
	s := NewStore()
	s.SetCollection(c)
	for _, v := range u.facts.defined() {
		if _, gone := u.hidden[v.Name]; gone {
			continue
		}
		if _, had := c.vars[v.Name]; had && u.flat {
			continue
		}
		s.Set(v)
	}
	return s.Raw()
}
