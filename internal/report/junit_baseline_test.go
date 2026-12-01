package report_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/yamlutil"
)

const junitBaselineFile = "../../testdata/junit/baseline.yaml"

type junitBaselineRow struct {
	Name   string               `yaml:"name"`
	Why    string               `yaml:"why"`
	Events []junitBaselineEvent `yaml:"events"`
	Want   []junitSuiteWant     `yaml:"want"`
}

type junitBaselineEvent struct {
	Fixture *string             `yaml:"fixture"`
	Check   *junitBaselineCheck `yaml:"check"`
	Diff    *junitBaselineDiff  `yaml:"diff"`
}

type junitBaselineCheck struct {
	ID     string `yaml:"id"`
	Group  string `yaml:"group"`
	Status string `yaml:"status"`
}

type junitBaselineDiff struct {
	Fixture string              `yaml:"fixture"`
	Profile string              `yaml:"profile"`
	Pair    string              `yaml:"pair"`
	Drifts  *bool               `yaml:"drifts"`
	Added   []junitBaselineItem `yaml:"added"`
	Removed []junitBaselineItem `yaml:"removed"`
	Changed []junitBaselineChg  `yaml:"changed"`
}

type junitBaselineItem struct {
	Job   string `yaml:"job"`
	Field string `yaml:"field"`
	Value string `yaml:"value"`
}

type junitBaselineChg struct {
	Job   string `yaml:"job"`
	Field string `yaml:"field"`
	Need  string `yaml:"need"`
	From  string `yaml:"from"`
	To    string `yaml:"to"`
}

type junitSuiteWant struct {
	Name     string          `yaml:"name"`
	Tests    int64           `yaml:"tests"`
	Failures int64           `yaml:"failures"`
	Skipped  int64           `yaml:"skipped"`
	Cases    []junitCaseWant `yaml:"cases"`
}

type junitCaseWant struct {
	Classname string        `yaml:"classname"`
	Name      string        `yaml:"name"`
	Time      string        `yaml:"time"`
	Failure   *junitWantMsg `yaml:"failure"`
	Skipped   *junitWantMsg `yaml:"skipped"`
	SystemOut *string       `yaml:"system_out"`
}

func (d junitBaselineDiff) event() events.BaselineDiff {
	ev := events.BaselineDiff{Baseline: "baseline.json", Fixture: d.Fixture, Profile: d.Profile, Pair: d.Pair,
		Added: []events.BaselineItem{}, Removed: []events.BaselineItem{}, Changed: []events.BaselineChange{}}
	for _, it := range d.Added {
		ev.Added = append(ev.Added, events.BaselineItem{Job: it.Job, Field: it.Field, Value: it.Value})
	}
	for _, it := range d.Removed {
		ev.Removed = append(ev.Removed, events.BaselineItem{Job: it.Job, Field: it.Field, Value: it.Value})
	}
	for _, c := range d.Changed {
		ev.Changed = append(ev.Changed, events.BaselineChange{Job: c.Job, Field: c.Field, Need: c.Need, From: c.From, To: c.To})
	}

	return ev
}

func diffKey(d events.BaselineDiff) string {
	return d.Fixture + "\x00" + d.Profile + "\x00" + d.Pair
}

func TestJUnitWritesATestcasePerBaselinePair(t *testing.T) {
	t.Parallel()

	for _, row := range loadJUnitBaselineRows(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			j := report.NewJUnit("check")
			drifts := map[string]bool{}
			for _, ev := range row.Events {
				switch {
				case ev.Fixture != nil:
					emit(j, events.TypeFixtureStarted, events.FixtureStarted{Path: *ev.Fixture, Profile: "default"})
				case ev.Check != nil:
					emit(j, events.TypeCheckResult, events.CheckResult{ID: ev.Check.ID, Group: ev.Check.Group, Severity: "block", Status: ev.Check.Status})
				default:
					d := ev.Diff.event()
					drifts[diffKey(d)] = *ev.Diff.Drifts
					emit(j, events.TypeBaselineDiff, d)
				}
			}

			asked := map[string]int{}
			drifting := func(d events.BaselineDiff) bool {
				asked[diffKey(d)]++

				return drifts[diffKey(d)]
			}
			failing := func(r events.CheckResult) bool { return r.Status == "fail" }
			write := func() []byte {
				var buf bytes.Buffer
				if err := j.Write(&buf, failing, drifting, maskSecret); err != nil {
					t.Fatalf("Write: %v", err)
				}

				return buf.Bytes()
			}
			doc := write()
			for key, n := range asked {
				if n != 1 {
					t.Errorf("why: %s\nthe drifting predicate was asked %d times about %q, want once per baseline_diff", row.Why, n, key)
				}
			}
			if len(asked) != len(drifts) {
				t.Errorf("why: %s\nthe drifting predicate was asked about %d pairs, want every one of the %d emitted", row.Why, len(asked), len(drifts))
			}
			if again := write(); !bytes.Equal(doc, again) {
				t.Errorf("why: %s\ntwo writes of the same report differ:\n%s\n---\n%s", row.Why, doc, again)
			}

			got := parseJUnit(t, doc)
			var have []junitSuiteWant
			var tests, failures, skipped int64
			for _, s := range got.Suites {
				h := junitSuiteWant{Name: s.Name, Tests: atoi(t, s.Tests), Failures: atoi(t, s.Failures), Skipped: atoi(t, s.Skipped), Cases: []junitCaseWant{}}
				if s.Errors != "0" {
					t.Errorf("why: %s\ntestsuite %s errors=%q, want 0", row.Why, s.Name, s.Errors)
				}
				for _, c := range s.Cases {
					w := caseWant(t, c)
					h.Cases = append(h.Cases, junitCaseWant{Classname: c.Classname, Name: c.Name, Time: w.Time, Failure: w.Failure, Skipped: w.Skipped, SystemOut: w.SystemOut})
				}
				have = append(have, h)
			}
			for i := range row.Want {
				if row.Want[i].Cases == nil {
					row.Want[i].Cases = []junitCaseWant{}
				}
				tests += row.Want[i].Tests
				failures += row.Want[i].Failures
				skipped += row.Want[i].Skipped
			}
			if diff := cmp.Diff(row.Want, have); diff != "" {
				t.Errorf("why: %s\ntestsuites (-want +got):\n%s\n%s", row.Why, diff, doc)
			}
			wantTotals := []int64{tests, failures, skipped}
			gotTotals := []int64{atoi(t, got.Tests), atoi(t, got.Failures), atoi(t, got.Skipped)}
			if got.Name != "glci" || !cmp.Equal(wantTotals, gotTotals) {
				t.Errorf("why: %s\ntestsuites name=%q [tests failures skipped]=%v, want glci %v: the totals are the sum of the testsuites", row.Why, got.Name, gotTotals, wantTotals)
			}
		})
	}
}

func atoi(t *testing.T, s string) int64 {
	t.Helper()

	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Errorf("counter %q is not a number: %v", s, err)
	}

	return n
}

func loadJUnitBaselineRows(t *testing.T) []junitBaselineRow {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(junitBaselineFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []junitBaselineRow
	dec, err := yamlutil.Decode(junitBaselineFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", junitBaselineFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", junitBaselineFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", junitBaselineFile)
	}
	names := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "" || len(row.Events) == 0 || len(row.Want) == 0:
			t.Fatalf("row %d lacks a name, a why, events or want", i+1)
		case names[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		names[row.Name] = true
		keys := map[string]bool{}
		for k, ev := range row.Events {
			set := 0
			for _, p := range []bool{ev.Fixture != nil, ev.Check != nil, ev.Diff != nil} {
				if p {
					set++
				}
			}
			if set != 1 {
				t.Fatalf("row %q, event %d: names %d of fixture, check, diff; want exactly one", row.Name, k+1, set)
			}
			if d := ev.Diff; d != nil {
				key := diffKey(d.event())
				switch {
				case d.Profile == "" || d.Pair == "" || d.Drifts == nil:
					t.Fatalf("row %q, event %d: a diff states profile, pair and drifts", row.Name, k+1)
				case keys[key]:
					t.Fatalf("row %q, event %d: a second diff of the same fixture, profile and pair", row.Name, k+1)
				}
				keys[key] = true
			}
		}
	}

	return rows
}
