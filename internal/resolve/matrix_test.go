package resolve_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const matrixCasesFile = "../../testdata/matrix/cases.yaml"

type matrixCase struct {
	Name        string           `yaml:"name"`
	Src         string           `yaml:"src"`
	TypedDiags  []matrixDiagWant `yaml:"typed_diags"`
	TypedCounts map[string]int   `yaml:"typed_counts"`
	Want        matrixWant       `yaml:"want"`
	Source      string           `yaml:"source"`
	OracleOpen  string           `yaml:"oracle_open"`
	Probe       string           `yaml:"probe"`
	Server      any              `yaml:"server"`
	ServerJobs  []string         `yaml:"server_jobs"`
	ServerCount int              `yaml:"server_count"`
	Simulated   string           `yaml:"simulated"`
	Pending     string           `yaml:"pending"`
}

type matrixWant struct {
	Count        *int                        `yaml:"count"`
	Jobs         []instanceWant              `yaml:"jobs"`
	Sample       []instanceWant              `yaml:"sample"`
	Needs        map[string][]matrixNeedWant `yaml:"needs"`
	Dependencies map[string][]string         `yaml:"dependencies"`
	NeedsLen     map[string]int              `yaml:"needs_len"`
	DepsLen      map[string]int              `yaml:"dependencies_len"`
	Diags        []matrixDiagWant            `yaml:"diags"`
	Warnings     []matrixDiagWant            `yaml:"warnings"`
}

type instanceWant struct {
	At       *int     `yaml:"at"`
	Name     string   `yaml:"name"`
	Job      string   `yaml:"job"`
	Instance int      `yaml:"instance"`
	Total    int      `yaml:"total"`
	Matrix   []string `yaml:"matrix"`
}

type matrixNeedWant struct {
	Job       string `yaml:"job"`
	Project   string `yaml:"project"`
	Pipeline  string `yaml:"pipeline"`
	Ref       string `yaml:"ref"`
	Optional  bool   `yaml:"optional"`
	Artifacts *bool  `yaml:"artifacts"`
	Parallel  bool   `yaml:"parallel"`
}

type matrixDiagWant struct {
	Code string `yaml:"code"`
	Line int    `yaml:"line"`
	Msg  string `yaml:"msg"`
}

func loadMatrixCases(t *testing.T) []matrixCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(matrixCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []matrixCase
	dec, err := yamlutil.Decode(matrixCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", matrixCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", matrixCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", matrixCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" || row.Src == "" {
			t.Fatalf("row %d: name and src are required", i+1)
		}
		if seen[row.Name] {
			t.Fatalf("duplicate name %q", row.Name)
		}
		seen[row.Name] = true
		if row.Source == "" {
			t.Fatalf("row %q names no source; an expectation nobody can trace back is a guess", row.Name)
		}
		if row.Want.Count == nil {
			t.Fatalf("row %q: want.count is required", row.Name)
		}
		if row.Want.Jobs != nil && len(row.Want.Jobs) != *row.Want.Count {
			t.Fatalf("row %q: want.jobs lists %d entries and want.count says %d", row.Name, len(row.Want.Jobs), *row.Want.Count)
		}
		for _, j := range row.Want.Jobs {
			if j.At != nil {
				t.Fatalf("row %q: an entry of want.jobs states at; only sample does", row.Name)
			}
		}
		for _, j := range row.Want.Sample {
			if j.At == nil || *j.At < 0 || *j.At >= *row.Want.Count {
				t.Fatalf("row %q: a sample states no at inside want.count", row.Name)
			}
		}
		for _, list := range [][]matrixDiagWant{row.TypedDiags, row.Want.Diags, row.Want.Warnings} {
			for _, d := range list {
				if d.Code == "" || d.Line == 0 || d.Msg == "" {
					t.Fatalf("row %q: a diagnostic states code, line and msg", row.Name)
				}
			}
		}
	}

	return rows
}

func TestMatrixPhase(t *testing.T) {
	t.Parallel()

	rows := loadMatrixCases(t)
	open, pending := 0, 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
		if row.Pending != "" {
			pending++
		}
	}
	t.Logf("matrix table: %d rows, %d oracle open, %d pending", len(rows), open, pending)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.Pending != "" {
				t.Skip(row.Pending)
			}
			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}

			st := matrixTypedState(t, row)
			reference := matrixTypedState(t, row)
			before := st.Diag.Len()
			warnedBefore := st.Warnings.Len()

			diags := runPhase(t, resolve.NewMatrixPhase(), st)
			warnings := st.Warnings
			if st.Diag.Len() != before {
				t.Errorf("State.Diag grew from %d to %d over phase 10; its diagnostics are returned", before, st.Diag.Len())
			}
			if st.Halted() {
				t.Error("phase 10 halted the run")
			}

			checkMatrixDiags(t, "returned", row.Want.Diags, diags, check.SeverityBlock)
			checkMatrixDiags(t, "State.Warnings", row.Want.Warnings, warnings, check.SeverityWarn)
			checkInstances(t, st)
			checkMatrixRow(t, row.Want, st.Jobs)
			if diff := cmp.Diff(reference.Typed, st.Typed); diff != "" {
				t.Errorf("phase 10 changed State.Typed (-before +after):\n%s", diff)
			}

			first := summarizeInstances(st.Jobs)
			again := runPhase(t, resolve.NewMatrixPhase(), st)
			if diff := cmp.Diff(diagMessages(diags), diagMessages(again)); diff != "" {
				t.Errorf("a second run returned other diagnostics (-first +second):\n%s", diff)
			}
			if got, want := st.Warnings.Len(), warnedBefore+2*(warnings.Len()-warnedBefore); got != want {
				t.Errorf("State.Warnings holds %d after a second run, want %d: the run reports again", got, want)
			}
			if diff := cmp.Diff(first, summarizeInstances(st.Jobs)); diff != "" {
				t.Errorf("a second run over the same state expanded differently (-first +second):\n%s", diff)
			}
		})
	}
}

func matrixTypedState(t *testing.T, row matrixCase) *resolve.State {
	t.Helper()

	if len(row.TypedDiags) == 0 && len(row.TypedCounts) == 0 {
		return typedState(t, row.Src)
	}
	if len(row.TypedDiags) != 0 && len(row.TypedCounts) != 0 {
		t.Fatalf("row %q states both typed_diags and typed_counts; one or the other", row.Name)
	}

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: []byte(row.Src),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	mark := &typedMark{}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases(), Hooks: []resolve.Hook{mark}}).
		Run(context.Background(), st)
	if mark.calls != 1 {
		t.Fatalf("phase 8 ran %d times, want once; the run stopped before it: %v", mark.calls, diagMessages(st.Diag))
	}
	if st.Halted() {
		t.Fatalf("phases 1 to 8 halted the run:\n%s", renderTypedDiags(st.Diag))
	}
	if st.Typed == nil {
		t.Fatal("State.Typed is nil after phase 8")
	}
	if len(row.TypedCounts) != 0 {
		got := map[string]int{}
		for _, e := range st.Diag.Errs {
			got[e.Code]++
		}
		if diff := cmp.Diff(row.TypedCounts, got); diff != "" {
			t.Fatalf("phases 1 to 8 reported other counts of diagnostics (-want +got):\n%s", diff)
		}

		return st
	}
	checkMatrixDiags(t, "phases 1 to 8", row.TypedDiags, st.Diag, check.SeverityBlock)

	return st
}

func checkMatrixDiags(t *testing.T, where string, want []matrixDiagWant, got errs.List, severity check.Severity) {
	t.Helper()

	gotRows := make([]matrixDiagWant, 0, got.Len())
	for _, e := range got.Errs {
		gotRows = append(gotRows, matrixDiagWant{Code: e.Code, Line: e.Pos.Line, Msg: e.Msg})
		if e.Pos.File != rootFile {
			t.Errorf("%s: %q is reported in file %q, want %q", where, e.Msg, e.Pos.File, rootFile)
		}
		spec, ok := check.Find(check.ID(e.Code))
		if !ok {
			t.Errorf("%s: %q carries %q, which is no check of the catalog", where, e.Msg, e.Code)

			continue
		}
		if spec.Severity != severity {
			t.Errorf("%s: %s is %v in the catalog, and this list holds %v", where, e.Code, spec.Severity, severity)
		}
	}
	if diff := cmp.Diff(want, gotRows, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("%s diagnostics (-want +got):\n%s", where, diff)
	}
}

func combinationsOf(matrix []model.MatrixEntry) int {
	total, keyed := 0, 0
	for _, entry := range matrix {
		if len(entry.Values) == 0 {
			continue
		}
		keyed++
		product := 1
		for _, values := range entry.Values {
			product *= len(values)
		}
		total += product
	}
	if keyed < len(matrix) {
		return 1
	}

	return total
}

func checkInstances(t *testing.T, st *resolve.State) {
	t.Helper()

	if st.Jobs == nil {
		t.Fatal("State.Jobs is nil after phase 10 over a typed pipeline; empty is not nil")
	}
	expected := []string{}
	for _, name := range visibleOrder(st.Typed) {
		if par := st.Typed.Jobs[name].Parallel; par != nil && par.Matrix != nil && combinationsOf(par.Matrix) == 0 {
			continue
		}
		expected = append(expected, name)
	}
	if diff := cmp.Diff(expected, typedNamesOf(st.Jobs)); diff != "" {
		t.Errorf("the jobs of State.Jobs do not follow Typed.Order, or the instances of one job do not stand together (-typed +jobs):\n%s", diff)
	}

	for start := 0; start < len(st.Jobs); {
		job := st.Jobs[start].Job
		end := start
		for end < len(st.Jobs) && st.Jobs[end].Job == job {
			end++
		}
		checkGroup(t, st, st.Jobs[start:end])
		start = end
	}

	owners := sliceOwners{needs: map[*model.Need]sliceOwner{}, deps: map[*string]sliceOwner{}}
	for _, rj := range st.Jobs {
		checkOwnSlices(t, rj, owners)
	}
}

func checkGroup(t *testing.T, st *resolve.State, group []model.ResolvedJob) {
	t.Helper()

	job := group[0].Job
	if job == nil {
		t.Fatal("a ResolvedJob without its typed job")
	}
	if st.Typed.Jobs[job.Name] != job {
		t.Errorf("%s: the ResolvedJob does not point at the typed job", job.Name)
	}

	if len(group) == 1 && group[0].Instance == 0 {
		rj := group[0]
		if rj.Total != 0 || rj.Name != job.Name || len(rj.Matrix.Order) != 0 || len(rj.Matrix.Values) != 0 {
			t.Errorf("%s: an entry that is not expanded is {Name %q, Total %d, Matrix %+v}, want its own name, 0 and none",
				job.Name, rj.Name, rj.Total, rj.Matrix)
		}
		checkPhase11Untouched(t, rj)

		return
	}

	total := group[0].Total
	seenInstance := make(map[int]bool, len(group))
	seenName := make(map[string]bool, len(group))
	for k, rj := range group {
		checkPhase11Untouched(t, rj)
		if rj.Total != total {
			t.Errorf("%s: Total %d beside %d in one job", rj.Name, rj.Total, total)
		}
		if rj.Instance < 1 || rj.Instance > total || seenInstance[rj.Instance] {
			t.Errorf("%s: Instance %d is outside 1..%d or repeated", rj.Name, rj.Instance, total)
		}
		seenInstance[rj.Instance] = true
		if seenName[rj.Name] {
			t.Errorf("%s: two instances of %s share the name", rj.Name, job.Name)
		}
		seenName[rj.Name] = true

		if job.Parallel == nil {
			t.Errorf("%s: expanded from a job without parallel:", rj.Name)

			continue
		}
		if len(job.Parallel.Matrix) == 0 {
			want := job.Name + " " + strconv.Itoa(k+1) + "/" + strconv.Itoa(total)
			if rj.Name != want || rj.Instance != k+1 || len(group) != total {
				t.Errorf("%s: instance %d of %d entries is {Name %q, Instance %d, Total %d}, want {%q, %d, %d}",
					job.Name, k+1, len(group), rj.Name, rj.Instance, rj.Total, want, k+1, len(group))
			}
			if len(rj.Matrix.Order) != 0 {
				t.Errorf("%s: parallel: N instance with Matrix %+v", rj.Name, rj.Matrix)
			}

			continue
		}
		values := valuesOf(t, rj.Name+" Matrix", rj.Matrix)
		texts := make([]string, 0, len(rj.Matrix.Order))
		for _, name := range rj.Matrix.Order {
			texts = append(texts, values[name])
		}
		if want := job.Name + ": [" + strings.Join(texts, ", ") + "]"; rj.Name != want {
			t.Errorf("%s: the name does not spell the Matrix %v of the instance, want %q", rj.Name, rj.Matrix.Order, want)
		}
	}
}

func checkPhase11Untouched(t *testing.T, rj model.ResolvedJob) {
	t.Helper()

	if rj.Included || rj.EffectiveWhen != "" || rj.Policy != nil || rj.Err != nil ||
		rj.EffectiveStartIn != 0 || rj.EffectiveInterruptible != nil ||
		rj.Env.Values != nil || rj.Env.Order != nil ||
		!cmp.Equal(model.RuleDecision{}, rj.Decision) || !cmp.Equal(model.AllowFailure{}, rj.EffectiveAllowFailure) {
		t.Errorf("%s: phase 10 set a field of phase 11: Included %v, EffectiveWhen %q, Decision %+v, Policy %v, Env %+v",
			rj.Name, rj.Included, rj.EffectiveWhen, rj.Decision, rj.Policy, rj.Env)
	}
}

func checkOwnSlices(t *testing.T, rj model.ResolvedJob, owners sliceOwners) {
	t.Helper()

	if (rj.Needs == nil) != (rj.EffectiveNeeds == nil) {
		t.Errorf("%s: EffectiveNeeds nil = %v, the job's needs nil = %v", rj.Name, rj.EffectiveNeeds == nil, rj.Needs == nil)
	}
	if (rj.Dependencies == nil) != (rj.EffectiveDependencies == nil) {
		t.Errorf("%s: EffectiveDependencies nil = %v, the job's dependencies nil = %v", rj.Name, rj.EffectiveDependencies == nil, rj.Dependencies == nil)
	}

	if len(rj.EffectiveNeeds) > 0 {
		first := &rj.EffectiveNeeds[0]
		owner, seen := owners.needs[first]
		switch {
		case seen && owner.job != rj.Job:
			t.Errorf("%s and %s, instances of two jobs, share one EffectiveNeeds slice", rj.Name, owner.name)
		case !seen:
			owners.needs[first] = sliceOwner{job: rj.Job, name: rj.Name}
			typed := make(map[*model.Need]bool, len(rj.Needs))
			for k := range rj.Needs {
				typed[&rj.Needs[k]] = true
			}
			for k := range rj.EffectiveNeeds {
				if typed[&rj.EffectiveNeeds[k]] {
					t.Errorf("%s: EffectiveNeeds[%d] lies in the typed job's needs: slice", rj.Name, k)

					break
				}
			}
		}
	}
	if len(rj.EffectiveDependencies) > 0 {
		first := &rj.EffectiveDependencies[0]
		owner, seen := owners.deps[first]
		switch {
		case seen && owner.job != rj.Job:
			t.Errorf("%s and %s, instances of two jobs, share one EffectiveDependencies slice", rj.Name, owner.name)
		case !seen:
			owners.deps[first] = sliceOwner{job: rj.Job, name: rj.Name}
			typed := map[*string]bool{}
			if rj.Dependencies != nil {
				for k := range *rj.Dependencies {
					typed[&(*rj.Dependencies)[k]] = true
				}
			}
			for k := range rj.EffectiveDependencies {
				if typed[&rj.EffectiveDependencies[k]] {
					t.Errorf("%s: EffectiveDependencies[%d] lies in the typed job's dependencies: slice", rj.Name, k)

					break
				}
			}
		}
	}
}

type sliceOwners struct {
	needs map[*model.Need]sliceOwner
	deps  map[*string]sliceOwner
}

type sliceOwner struct {
	job  *model.Job
	name string
}

func checkMatrixRow(t *testing.T, want matrixWant, jobs []model.ResolvedJob) {
	t.Helper()

	if len(jobs) != *want.Count {
		t.Fatalf("State.Jobs holds %d entries, want %d", len(jobs), *want.Count)
	}
	if want.Jobs != nil {
		got := make([]instanceWant, 0, len(jobs))
		for _, rj := range jobs {
			got = append(got, instanceOf(rj))
		}
		if diff := cmp.Diff(want.Jobs, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("State.Jobs (-want +got):\n%s", diff)
		}
	}
	for _, s := range want.Sample {
		got := instanceOf(jobs[*s.At])
		at := *s.At
		got.At = &at
		if diff := cmp.Diff(s, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("State.Jobs[%d] (-want +got):\n%s", at, diff)
		}
	}

	byName := make(map[string]model.ResolvedJob, len(jobs))
	for _, rj := range jobs {
		byName[rj.Name] = rj
	}
	for name, needs := range want.Needs {
		rj, ok := byName[name]
		if !ok {
			t.Errorf("want.needs names %q, which State.Jobs does not hold", name)

			continue
		}
		got := make([]matrixNeedWant, 0, len(rj.EffectiveNeeds))
		for k, n := range rj.EffectiveNeeds {
			g := matrixNeedWant{Job: n.Job, Project: n.Project, Pipeline: n.Pipeline, Ref: n.Ref, Optional: n.Optional, Parallel: n.Parallel != nil}
			if k < len(needs) && needs[k].Artifacts != nil {
				g.Artifacts = n.Artifacts
			}
			got = append(got, g)
		}
		if diff := cmp.Diff(needs, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s: EffectiveNeeds (-want +got):\n%s", name, diff)
		}
	}
	for name, deps := range want.Dependencies {
		rj, ok := byName[name]
		if !ok {
			t.Errorf("want.dependencies names %q, which State.Jobs does not hold", name)

			continue
		}
		if diff := cmp.Diff(deps, rj.EffectiveDependencies, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s: EffectiveDependencies (-want +got):\n%s", name, diff)
		}
	}
	for name, n := range want.NeedsLen {
		rj, ok := byName[name]
		if !ok {
			t.Errorf("want.needs_len names %q, which State.Jobs does not hold", name)

			continue
		}
		if len(rj.EffectiveNeeds) != n {
			t.Errorf("%s: len(EffectiveNeeds) = %d, want %d", name, len(rj.EffectiveNeeds), n)
		}
	}
	for name, n := range want.DepsLen {
		rj, ok := byName[name]
		if !ok {
			t.Errorf("want.dependencies_len names %q, which State.Jobs does not hold", name)

			continue
		}
		if len(rj.EffectiveDependencies) != n {
			t.Errorf("%s: len(EffectiveDependencies) = %d, want %d", name, len(rj.EffectiveDependencies), n)
		}
	}
}

func instanceOf(rj model.ResolvedJob) instanceWant {
	w := instanceWant{Name: rj.Name, Instance: rj.Instance, Total: rj.Total}
	if rj.Job != nil {
		w.Job = rj.Job.Name
	}
	for _, name := range rj.Matrix.Order {
		w.Matrix = append(w.Matrix, name+"="+rj.Matrix.Values[name].Value)
	}

	return w
}

type instanceSummary struct {
	Job                   string
	Name                  string
	Instance              int
	Total                 int
	Matrix                model.Variables
	EffectiveNeeds        []model.Need
	EffectiveDependencies []string
}

func summarizeInstances(jobs []model.ResolvedJob) []instanceSummary {
	out := make([]instanceSummary, 0, len(jobs))
	for _, rj := range jobs {
		out = append(out, instanceSummary{
			Job:                   rj.Job.Name,
			Name:                  rj.Name,
			Instance:              rj.Instance,
			Total:                 rj.Total,
			Matrix:                rj.Matrix,
			EffectiveNeeds:        rj.EffectiveNeeds,
			EffectiveDependencies: rj.EffectiveDependencies,
		})
	}

	return out
}

func TestMatrixPhaseWithoutTypedPipeline(t *testing.T) {
	t.Parallel()

	bare := &resolve.State{File: rootFile, Jobs: []model.ResolvedJob{{Name: "stale", Instance: 1, Total: 1}}}
	if diags := runPhase(t, resolve.NewMatrixPhase(), bare); !diags.IsEmpty() {
		t.Errorf("phase 10 reported over a state without a model: %v", diagMessages(diags))
	}
	if !bare.Warnings.IsEmpty() {
		t.Errorf("phase 10 warned over a state without a model: %v", diagMessages(bare.Warnings))
	}
	if bare.Jobs != nil {
		t.Errorf("State.Jobs = %+v, want nil: there were no jobs to expand", bare.Jobs)
	}
}

func TestMatrixPhaseNeedsDoNotReachTheTypedJob(t *testing.T) {
	t.Parallel()

	letters := "[a, b, c, d, e, f, g, h, i, j, k, l, m, n, o, p, q, r, s, t, u, v, w, x, y, z]"
	half := "[a, b, c, d, e, f, g, h, i, j, k, l, m]"
	cases := []struct {
		name     string
		src      string
		warn     int
		upstream []string
	}{
		{
			name: "expanded",
			src: "" +
				"build:\n  stage: build\n  script: [make]\n  parallel: 2\n" +
				"lint:\n  stage: build\n  script: [make]\n" +
				"test:\n" +
				"  stage: test\n" +
				"  script: [make]\n" +
				"  parallel: 2\n" +
				"  needs:\n" +
				"    - build\n" +
				"    - lint\n" +
				"    - project: group/other\n      job: up\n      ref: main\n" +
				"  dependencies: [build, lint]\n" +
				"pack:\n" +
				"  stage: test\n" +
				"  script: [make]\n" +
				"  needs: [lint]\n" +
				"  dependencies: [lint]\n",
		},
		{
			name:     "needs kept as written",
			upstream: []string{"cfg.needs"},
			src: "" +
				"build:\n  stage: build\n  script: [make]\n  parallel: 2\n" +
				"lint:\n  stage: build\n  script: [make]\n  needs: [build]\n" +
				"test:\n" +
				"  stage: test\n" +
				"  script: [make]\n" +
				"  parallel: 2\n" +
				"  needs:\n" +
				"    - job: build\n      parallel:\n        matrix:\n          - {A: " + letters + ", B: " + letters + ", C: " + half + "}\n" +
				"    - job: build\n      parallel:\n        matrix:\n          - {A: " + letters + ", B: " + letters + ", C: " + half + "}\n",
			warn: 1,
		},
		{
			name: "dependencies kept as written",
			src: "" +
				"build:\n  stage: build\n  script: [make]\n  parallel: 200\n" +
				"lint:\n  stage: build\n  script: [make]\n  dependencies: [build]\n" +
				"test:\n" +
				"  stage: test\n" +
				"  script: [make]\n" +
				"  parallel: 2\n" +
				"  dependencies: [build" + strings.Repeat(", build", 81) + "]\n",
			warn: 1,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			st := typedStateReporting(t, c.src, c.upstream)
			reference := typedStateReporting(t, c.src, c.upstream)
			seedInstances(t, st)
			if got := st.Warnings.Len(); got != c.warn {
				t.Fatalf("phase 10 warned %d times, want %d: %v", got, c.warn, diagMessages(st.Warnings))
			}
			before := summarizeInstances(st.Jobs)

			for i := range st.Jobs {
				rj := &st.Jobs[i]
				if rj.Job.Name != "test" {
					continue
				}
				for k := range rj.EffectiveNeeds {
					rj.EffectiveNeeds[k].Job = "rewritten"
					rj.EffectiveNeeds[k].Optional = true
					rj.EffectiveNeeds[k].Project = "rewritten"
					rj.EffectiveNeeds[k].Parallel = nil
				}
				for k := range rj.EffectiveDependencies {
					rj.EffectiveDependencies[k] = "rewritten"
				}
			}

			if diff := cmp.Diff(reference.Typed, st.Typed); diff != "" {
				t.Errorf("writing into the instances of test reached State.Typed (-before +after):\n%s", diff)
			}
			after := summarizeInstances(st.Jobs)
			if len(after) != len(before) {
				t.Fatalf("the writes changed the number of entries from %d to %d", len(before), len(after))
			}
			for i := range after {
				if after[i].Job == "test" {
					continue
				}
				if diff := cmp.Diff(before[i], after[i]); diff != "" {
					t.Errorf("%s changed when the instances of test were written (-before +after):\n%s", after[i].Name, diff)
				}
			}
		})
	}
}

func TestMatrixPhaseRunsBeforeTheRules(t *testing.T) {
	t.Parallel()

	const src = "" +
		"build:\n" +
		"  script: [make]\n" +
		"  parallel: 200\n" +
		"  rules:\n" +
		"    - when: never\n"

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{File: rootFile, Source: []byte(src), Prov: provenance.NewBuilder(), Target: target}
	phases := append(realPhases(), resolve.NewMatrixPhase(), resolve.NewJobRulesPhase(resolve.JobRulesOptions{}))
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	if !st.Diag.IsEmpty() {
		t.Fatalf("the run reported:\n%s", renderTypedDiags(st.Diag))
	}
	if !st.Warnings.IsEmpty() {
		t.Errorf("State.Warnings = %v, want none", diagMessages(st.Warnings))
	}
	if len(st.Jobs) != 200 {
		t.Fatalf("State.Jobs holds %d entries, want the 200 instances of an excluded job", len(st.Jobs))
	}
	for _, rj := range st.Jobs {
		if rj.Included || rj.EffectiveWhen != model.WhenNever || rj.Total != 200 {
			t.Errorf("%s: Included %v, EffectiveWhen %q, Total %d; want false, never, 200", rj.Name, rj.Included, rj.EffectiveWhen, rj.Total)
		}
	}
}

func TestMatrixPhaseExpandsAnUncreatedPipeline(t *testing.T) {
	t.Parallel()

	const src = "" +
		"workflow:\n" +
		"  rules:\n" +
		"    - when: never\n" +
		"build:\n" +
		"  script: [make]\n" +
		"  parallel:\n" +
		"    matrix:\n" +
		"      - A: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19]\n" +
		"        B: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]\n"

	st := typedState(t, src)
	if diags := runPhase(t, resolve.NewWorkflowPhase(resolve.WorkflowOptions{}), st); !diags.IsEmpty() {
		t.Fatalf("phase 9 reported: %v", diagMessages(diags))
	}
	if st.Workflow == nil || st.Workflow.Created {
		t.Fatalf("phase 9 created the pipeline: %+v", st.Workflow)
	}

	if diags := runPhase(t, resolve.NewMatrixPhase(), st); !diags.IsEmpty() {
		t.Errorf("phase 10 returned: %v", diagMessages(diags))
	}
	if !st.Warnings.IsEmpty() {
		t.Errorf("State.Warnings after phase 10 = %v, want none", diagMessages(st.Warnings))
	}
	if len(st.Jobs) != 200 {
		t.Errorf("State.Jobs holds %d entries after phase 10, want the 200 instances", len(st.Jobs))
	}

	if diags := runPhase(t, resolve.NewJobRulesPhase(resolve.JobRulesOptions{}), st); !diags.IsEmpty() {
		t.Errorf("phase 11 returned: %v", diagMessages(diags))
	}
	if st.Jobs == nil || len(st.Jobs) != 0 {
		t.Errorf("State.Jobs = %d entries (nil %v) after phase 11, want empty and not nil", len(st.Jobs), st.Jobs == nil)
	}
	if got := st.Warnings.Len(); got != 0 {
		t.Errorf("State.Warnings holds %d after phase 11, want none", got)
	}
}
