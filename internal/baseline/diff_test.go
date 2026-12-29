package baseline_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/baseline"
	"github.com/kirg0/glci/internal/yamlutil"
)

const diffCasesFile = "../../testdata/baseline/diff.yaml"

type diffCase struct {
	Name     string     `yaml:"name"`
	Why      string     `yaml:"why"`
	Base     []entryRow `yaml:"base"`
	Run      []entryRow `yaml:"run"`
	Pairs    []pairRow  `yaml:"pairs"`
	Compared *int64     `yaml:"compared"`
	Drift    *bool      `yaml:"drift"`
}

type entryRow struct {
	Fixture *string  `yaml:"fixture"`
	Profile string   `yaml:"profile"`
	Stages  []string `yaml:"stages"`
	Jobs    []jobRow `yaml:"jobs"`
}

type jobRow struct {
	Name         string       `yaml:"name"`
	Stage        string       `yaml:"stage"`
	When         string       `yaml:"when"`
	AllowFailure bool         `yaml:"allow_failure"`
	Needs        []needRow    `yaml:"needs"`
	Parallel     *parallelRow `yaml:"parallel"`

	SchedulingType string `yaml:"scheduling_type"`
}

type needRow struct {
	Job       string `yaml:"job"`
	Optional  bool   `yaml:"optional"`
	Artifacts bool   `yaml:"artifacts"`
}

type parallelRow struct {
	Kind      string   `yaml:"kind"`
	Total     int64    `yaml:"total"`
	Instances []string `yaml:"instances"`
}

type pairRow struct {
	Fixture *string     `yaml:"fixture"`
	Profile string      `yaml:"profile"`
	Pair    string      `yaml:"pair"`
	Added   []itemRow   `yaml:"added"`
	Removed []itemRow   `yaml:"removed"`
	Changed []changeRow `yaml:"changed"`
}

type itemRow struct {
	Job   string `yaml:"job"`
	Field string `yaml:"field"`
	Value string `yaml:"value"`
}

type changeRow struct {
	Job   string `yaml:"job"`
	Field string `yaml:"field"`
	Need  string `yaml:"need"`
	From  string `yaml:"from"`
	To    string `yaml:"to"`
}

func loadDiffCases(t *testing.T) []diffCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(diffCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []diffCase
	dec, err := yamlutil.Decode(diffCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", diffCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", diffCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", diffCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "":
			t.Fatalf("row %d lacks a name or a why", i+1)
		case row.Base == nil || row.Run == nil || row.Pairs == nil || row.Compared == nil || row.Drift == nil:
			t.Fatalf("row %q leaves out one of base, run, pairs, compared, drift; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; subtests are addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func entriesOf(rows []entryRow) []baseline.Entry {
	out := []baseline.Entry{}
	for _, r := range rows {
		e := baseline.Entry{Key: baseline.Key{Fixture: r.Fixture, Profile: r.Profile}, Stages: r.Stages, Jobs: []baseline.Job{}}
		if e.Stages == nil {
			e.Stages = []string{}
		}
		for _, j := range r.Jobs {
			job := baseline.Job{Name: j.Name, Stage: j.Stage, When: j.When, AllowFailure: j.AllowFailure, Needs: []baseline.Need{}, SchedulingType: j.SchedulingType}
			for _, n := range j.Needs {
				job.Needs = append(job.Needs, baseline.Need{Job: n.Job, Optional: n.Optional, Artifacts: n.Artifacts})
			}
			if p := j.Parallel; p != nil {
				job.Parallel = &baseline.Parallel{Kind: p.Kind, Total: int(p.Total), Instances: p.Instances}
			}
			e.Jobs = append(e.Jobs, job)
		}
		out = append(out, e)
	}

	return out
}

func normalisePairs(rows []pairRow) []pairRow {
	out := []pairRow{}
	for _, r := range rows {
		if r.Added == nil {
			r.Added = []itemRow{}
		}
		if r.Removed == nil {
			r.Removed = []itemRow{}
		}
		if r.Changed == nil {
			r.Changed = []changeRow{}
		}
		out = append(out, r)
	}

	return out
}

func pairsOf(rep baseline.Report) []pairRow {
	out := []pairRow{}
	for _, p := range rep.Pairs {
		row := pairRow{Fixture: p.Fixture, Profile: p.Profile, Pair: string(p.Pair), Added: []itemRow{}, Removed: []itemRow{}, Changed: []changeRow{}}
		for _, it := range p.Added {
			row.Added = append(row.Added, itemRow{Job: it.Job, Field: it.Field, Value: it.Value})
		}
		for _, it := range p.Removed {
			row.Removed = append(row.Removed, itemRow{Job: it.Job, Field: it.Field, Value: it.Value})
		}
		for _, c := range p.Changed {
			row.Changed = append(row.Changed, changeRow{Job: c.Job, Field: c.Field, Need: c.Need, From: c.From, To: c.To})
		}
		out = append(out, row)
	}

	return out
}

func TestDiffComparesTheIntersectionOfPairs(t *testing.T) {
	t.Parallel()

	for _, row := range loadDiffCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			for run := range 2 {
				rep := baseline.Diff(entriesOf(row.Base), entriesOf(row.Run))
				if diff := cmp.Diff(normalisePairs(row.Pairs), pairsOf(rep)); diff != "" {
					t.Errorf("why: %s\nrun %d: pairs (-want +got):\n%s", row.Why, run+1, diff)
				}
				if int64(rep.Compared) != *row.Compared {
					t.Errorf("why: %s\nrun %d: compared = %d, want %d", row.Why, run+1, rep.Compared, *row.Compared)
				}
				if rep.Run != len(row.Run) {
					t.Errorf("why: %s\nrun %d: run = %d, want the %d entries of the run", row.Why, run+1, rep.Run, len(row.Run))
				}
				if rep.Drift() != *row.Drift {
					t.Errorf("why: %s\nrun %d: drift = %t, want %t", row.Why, run+1, rep.Drift(), *row.Drift)
				}
			}
		})
	}
}

func TestDiffAgainstItselfIsEmpty(t *testing.T) {
	t.Parallel()

	for _, row := range loadDiffCases(t) {
		for side, entries := range map[string][]entryRow{"base": row.Base, "run": row.Run} {
			rep := baseline.Diff(entriesOf(entries), entriesOf(entries))
			if len(rep.Pairs) != 0 || rep.Compared != len(entries) || rep.Drift() {
				t.Errorf("row %q, %s against itself: pairs %v, compared %d of %d, drift %t; want no pair, every entry compared, no drift",
					row.Name, side, pairsOf(rep), rep.Compared, len(entries), rep.Drift())
			}
		}
	}
}
