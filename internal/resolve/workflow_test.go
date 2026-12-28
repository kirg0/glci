package resolve_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	workflowCasesFile      = "../../testdata/workflow/cases.yaml"
	typedWorkflowCasesFile = "../../testdata/typed/workflow.yaml"
)

type workflowCase struct {
	Name       string        `yaml:"name"`
	Src        string        `yaml:"src"`
	Vars       []workflowVar `yaml:"vars"`
	Changed    []string      `yaml:"changed"`
	Strict     bool          `yaml:"strict"`
	Want       workflowWant  `yaml:"want"`
	Source     string        `yaml:"source"`
	Server     string        `yaml:"server"`
	Probe      string        `yaml:"probe"`
	OracleOpen string        `yaml:"oracle_open"`
	Pending    string        `yaml:"pending"`
	Upstream   []string      `yaml:"upstream"`
}

type workflowVar struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type workflowWant struct {
	Evaluated         *bool                        `yaml:"evaluated"`
	Created           *bool                        `yaml:"created"`
	When              string                       `yaml:"when"`
	Index             *int                         `yaml:"index"`
	Evaluations       *int                         `yaml:"evaluations"`
	LastClauses       []string                     `yaml:"last_clauses"`
	Err               bool                         `yaml:"err"`
	Name              *string                      `yaml:"name"`
	RuleVariables     map[string]string            `yaml:"rule_variables"`
	PipelineVariables map[string]string            `yaml:"pipeline_variables"`
	PipelineOrder     []string                     `yaml:"pipeline_order"`
	Jobs              map[string]map[string]string `yaml:"jobs"`
	JobOrder          map[string][]string          `yaml:"job_order"`
	Diags             []policyDiagRow              `yaml:"diags"`
}

func loadWorkflowCases(t *testing.T) []workflowCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(workflowCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []workflowCase
	dec, err := yamlutil.Decode(workflowCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", workflowCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", workflowCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", workflowCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" || row.Src == "" {
			t.Fatalf("%s: row %d: name and src are required", workflowCasesFile, i+1)
		}
		if seen[row.Name] {
			t.Fatalf("%s: duplicate name %q", workflowCasesFile, row.Name)
		}
		seen[row.Name] = true
		if row.Source == "" {
			t.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", workflowCasesFile, row.Name)
		}
		w := row.Want
		if w.Evaluated == nil || w.Created == nil {
			t.Fatalf("%s: row %q: want.evaluated and want.created are required; an absent one would assert false", workflowCasesFile, row.Name)
		}
		if *w.Evaluated && (w.Index == nil || w.Evaluations == nil) {
			t.Fatalf("%s: row %q: an evaluated row states want.index and want.evaluations", workflowCasesFile, row.Name)
		}
		for _, d := range w.Diags {
			if d.Code == "" || d.Line == 0 {
				t.Fatalf("%s: row %q: a diagnostic states code and line", workflowCasesFile, row.Name)
			}
		}
	}

	return rows
}

type typedMark struct {
	calls int
	n     int
}

func (m *typedMark) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id == resolve.PhaseTyped {
		m.calls++
		m.n = st.Diag.Len()
	}
}

func runWorkflow(t *testing.T, src string, opts resolve.WorkflowOptions) (*resolve.State, errs.List) {
	t.Helper()

	st := typedState(t, src)
	diags := runPhase(t, resolve.NewWorkflowPhase(opts), st)

	return st, diags
}

func typedState(t *testing.T, src string) *resolve.State {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: []byte(src),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	mark := &typedMark{}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases(), Hooks: []resolve.Hook{mark}}).
		Run(context.Background(), st)

	if mark.calls != 1 {
		t.Fatalf("phase 8 ran %d times, want once; the run stopped before it: %v", mark.calls, diagMessages(st.Diag))
	}
	if !st.Diag.IsEmpty() {
		t.Fatalf("phases 1 to 8 reported errors on the input; the row is about phase 9:\n%s", renderTypedDiags(st.Diag))
	}
	if st.Typed == nil {
		t.Fatal("State.Typed is nil after phase 8")
	}

	return st
}

func workflowInPipeline(t *testing.T, src string, opts resolve.WorkflowOptions) (*resolve.State, errs.List) {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: []byte(src),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	mark := &typedMark{}
	phases := append(realPhases(), resolve.NewWorkflowPhase(opts))
	mustPipeline(t, resolve.PipelineOptions{Phases: phases, Hooks: []resolve.Hook{mark}}).
		Run(context.Background(), st)

	if mark.calls != 1 {
		t.Fatalf("phase 8 ran %d times, want once: %v", mark.calls, diagMessages(st.Diag))
	}
	if mark.n != 0 {
		t.Fatalf("phases 1 to 8 reported errors on the input; the row is about phase 9:\n%s", renderTypedDiags(st.Diag))
	}

	return st, errs.List{Errs: st.Diag.Errs[mark.n:]}
}

func cliVars(defs []workflowVar) resolve.ConfigVariables {
	if len(defs) == 0 {
		return nil
	}
	vs := make([]vars.Var, 0, len(defs))
	for _, d := range defs {
		vs = append(vs, vars.Var{Name: d.Name, Value: d.Value, Level: vars.LevelCLI, Origin: "--var"})
	}

	return func() vars.Collection { return vars.NewCollection(vs) }
}

func valuesOf(t *testing.T, what string, v model.Variables) map[string]string {
	t.Helper()

	out := make(map[string]string, len(v.Values))
	for name, decl := range v.Values {
		out[name] = decl.Value
	}
	if len(v.Order) != len(v.Values) {
		t.Errorf("%s: Order %v holds %d names, Values %d", what, v.Order, len(v.Order), len(v.Values))
	}
	for _, name := range v.Order {
		if _, ok := v.Values[name]; !ok {
			t.Errorf("%s: %q is in Order and not in Values", what, name)
		}
	}

	return out
}

func TestWorkflowPhase(t *testing.T) {
	t.Parallel()

	rows := loadWorkflowCases(t)
	open, pending := 0, 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
		if row.Pending != "" {
			pending++
		}
	}
	t.Logf("workflow table: %d rows, %d oracle open, %d pending", len(rows), open, pending)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.Pending != "" {
				t.Skip(row.Pending)
			}
			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}

			opts := resolve.WorkflowOptions{Variables: cliVars(row.Vars), Strict: row.Strict}
			if row.Changed != nil {
				opts.Changes = rules.NewChanges(rules.Base{Changed: row.Changed})
			}

			if len(row.Upstream) != 0 {
				st := typedStateReporting(t, row.Src, row.Upstream)
				checkWorkflowRow(t, row, st, runPhase(t, resolve.NewWorkflowPhase(opts), st))

				return
			}

			st, diags := runWorkflow(t, row.Src, opts)
			checkWorkflowRow(t, row, st, diags)

			again, againDiags := workflowInPipeline(t, row.Src, opts)
			if diff := cmp.Diff(diagMessages(diags), diagMessages(againDiags)); diff != "" {
				t.Errorf("phase 9 inside the pipeline reports differently from phase 9 alone (-alone +pipeline):\n%s", diff)
			}
			if again.Workflow == nil {
				t.Fatal("State.Workflow is nil after a pipeline that runs phase 9")
			}
			if again.Workflow.Created != st.Workflow.Created || again.Workflow.Name != st.Workflow.Name {
				t.Errorf("phase 9 inside the pipeline decided created=%v name=%q, alone created=%v name=%q",
					again.Workflow.Created, again.Workflow.Name, st.Workflow.Created, st.Workflow.Name)
			}
		})
	}
}

func checkWorkflowRow(t *testing.T, row workflowCase, st *resolve.State, diags errs.List) {
	t.Helper()

	w := row.Want
	res := st.Workflow
	if res == nil {
		t.Fatal("State.Workflow is nil after phase 9 over a typed pipeline")
	}
	if st.Halted() {
		t.Error("phase 9 halted the run; no answer of workflow:rules is a defect of the document")
	}

	if res.Evaluated != *w.Evaluated {
		t.Errorf("Evaluated = %v, want %v", res.Evaluated, *w.Evaluated)
	}
	if res.Created != *w.Created {
		t.Errorf("Created = %v, want %v (decision %+v, err %v)", res.Created, *w.Created, res.Decision, res.Err)
	}
	if res.When != model.When(w.When) {
		t.Errorf("When = %q, want %q", res.When, w.When)
	}
	if got := res.Err != nil; got != w.Err {
		t.Errorf("Err = %v, want set=%v", res.Err, w.Err)
	}

	d := res.Decision
	if *w.Evaluated {
		if d.Index != *w.Index {
			t.Errorf("Decision.Index = %d, want %d", d.Index, *w.Index)
		}
		if d.Matched != (*w.Index >= 0) {
			t.Errorf("Decision.Matched = %v with Index %d", d.Matched, d.Index)
		}
		if d.Matched && d.Rule == nil {
			t.Error("Decision.Rule is nil on a match")
		}
		if len(d.Evaluations) != *w.Evaluations {
			t.Errorf("len(Decision.Evaluations) = %d, want %d: %+v", len(d.Evaluations), *w.Evaluations, d.Evaluations)
		}
		for i, ev := range d.Evaluations {
			if ev.Index != i {
				t.Errorf("Decision.Evaluations[%d].Index = %d, want %d", i, ev.Index, i)
			}
		}
		if w.LastClauses != nil && len(d.Evaluations) > 0 {
			var kinds []string
			for _, v := range d.Evaluations[len(d.Evaluations)-1].Clauses {
				kinds = append(kinds, v.Kind.String())
			}
			if diff := cmp.Diff(w.LastClauses, kinds); diff != "" {
				t.Errorf("clause verdicts of the last evaluation (-want +got):\n%s", diff)
			}
		}
	} else if diff := cmp.Diff(model.RuleDecision{}, d); diff != "" {
		t.Errorf("Decision of a workflow that evaluated nothing is not the zero record (-want +got):\n%s", diff)
	}

	if w.Name != nil && (res.Name != *w.Name || res.HasName != (*w.Name != "")) {
		t.Errorf("Name, HasName = %q, %v; want %q, %v", res.Name, res.HasName, *w.Name, *w.Name != "")
	}

	if w.RuleVariables != nil {
		if diff := cmp.Diff(w.RuleVariables, valuesOf(t, "WorkflowResult.Variables", res.Variables)); diff != "" {
			t.Errorf("WorkflowResult.Variables (-want +got):\n%s", diff)
		}
	}
	if w.PipelineVariables != nil {
		if diff := cmp.Diff(w.PipelineVariables, valuesOf(t, "Pipeline.Variables", st.Typed.Variables)); diff != "" {
			t.Errorf("Pipeline.Variables (-want +got):\n%s", diff)
		}
	}
	if w.PipelineOrder != nil {
		if diff := cmp.Diff(w.PipelineOrder, st.Typed.Variables.Order); diff != "" {
			t.Errorf("Pipeline.Variables.Order (-want +got):\n%s", diff)
		}
	}
	for name, want := range w.Jobs {
		job := st.Typed.Jobs[name]
		if job == nil {
			t.Errorf("job %q is not in the model", name)

			continue
		}
		if diff := cmp.Diff(want, valuesOf(t, "job "+name, job.Variables)); diff != "" {
			t.Errorf("variables of job %q (-want +got):\n%s", name, diff)
		}
	}
	for name, want := range w.JobOrder {
		job := st.Typed.Jobs[name]
		if job == nil {
			t.Errorf("job %q is not in the model", name)

			continue
		}
		if diff := cmp.Diff(want, job.Variables.Order); diff != "" {
			t.Errorf("order of the variables of job %q (-want +got):\n%s", name, diff)
		}
	}

	compareWorkflowDiags(t, diags, w.Diags)
}

func compareWorkflowDiags(t *testing.T, got errs.List, want []policyDiagRow) {
	t.Helper()

	type seen struct {
		Code string
		Line int
		Msg  string
	}
	var g, w []seen
	for i, e := range got.Errs {
		s := seen{Code: e.Code, Line: e.Pos.Line}
		if i < len(want) && want[i].Msg != "" {
			s.Msg = e.Msg
		}
		g = append(g, s)
	}
	for _, d := range want {
		w = append(w, seen(d))
	}
	if diff := cmp.Diff(w, g); diff != "" {
		t.Errorf("diagnostics of phase 9 (-want +got):\n%s\nall of them:\n%s", diff, renderTypedDiags(got))
	}
	for _, e := range got.Errs {
		if e.Pos.File != rootFile {
			t.Errorf("%s %q is positioned in %q, want %s", e.Code, e.Msg, e.Pos.File, rootFile)
		}
	}
}

func TestWorkflowIfSeesNoJobContext(t *testing.T) {
	t.Parallel()

	producer := func() vars.Collection {
		res, _ := vars.ConfigPredefined(vars.Facts{Job: &vars.Job{ID: 7, Name: "build", Stage: "test"}})
		s := vars.NewStore()
		res.Put(s)
		s.Set(vars.Var{Name: "MARK", Value: "1", Level: vars.LevelCLI})

		return s.Config()
	}

	const src = "" +
		"workflow:\n" +
		"  rules:\n" +
		"    - if: $CI_JOB_NAME || $CI_JOB_ID || $CI_JOB_STAGE || $CI_BUILD_NAME || $CI_BUILD_ID\n" +
		"      when: always\n" +
		"    - if: $MARK == \"1\"\n" +
		"      when: never\n" +
		"build:\n" +
		"  script: [make]\n"

	st, diags := runWorkflow(t, src, resolve.WorkflowOptions{Variables: producer})
	if !diags.IsEmpty() {
		t.Fatalf("phase 9 reported: %v", diagMessages(diags))
	}
	res := st.Workflow
	if res.Created || res.Decision.Index != 1 {
		t.Fatalf("Created = %v, Index = %d; want the job-context rule not to match and the --var one to - created=false at index 1", res.Created, res.Decision.Index)
	}
	for _, cv := range res.Decision.Evaluations[0].Variables {
		if cv.Defined {
			t.Errorf("%s is defined in workflow:rules:if (value %q); there is no job at pipeline level", cv.Name, cv.Value)
		}
	}
	if n := len(res.Decision.Evaluations[0].Variables); n != 5 {
		t.Errorf("the first rule recorded %d variables, want the 5 it names", n)
	}
}

func TestWorkflowDecisionMasksSecrets(t *testing.T) {
	t.Parallel()

	const secret = "s3cretvalue"
	producer := func() vars.Collection {
		return vars.NewCollection([]vars.Var{{Name: "TOKEN", Value: secret, Masked: true, Level: vars.LevelCLI}})
	}

	const src = "" +
		"workflow:\n" +
		"  rules:\n" +
		"    - if: $TOKEN == \"other\"\n" +
		"    - changes: [\"**/*.go\"]\n" +
		"build:\n" +
		"  script: [make]\n"

	st, _ := runWorkflow(t, src, resolve.WorkflowOptions{
		Variables: producer,
		Changes:   rules.NewChanges(rules.Base{Changed: []string{secret + "/main.go"}}),
	})
	res := st.Workflow
	if !res.Created || res.Decision.Index != 1 {
		t.Fatalf("Created = %v, Index = %d, Err = %v; want the changes: rule to match", res.Created, res.Decision.Index, res.Err)
	}

	cvs := res.Decision.Evaluations[0].Variables
	want := []model.ConditionVariable{{Name: "TOKEN", Defined: true, Masked: true}}
	if diff := cmp.Diff(want, cvs); diff != "" {
		t.Errorf("the variable the first if: saw (-want +got):\n%s", diff)
	}

	if rendered := fmt.Sprintf("%+v", res.Decision.Evaluations); strings.Contains(rendered, secret) {
		t.Errorf("the decision holds the masked value in the clear:\n%s", rendered)
	}
	clauses := res.Decision.Evaluations[1].Clauses
	if len(clauses) != 1 || !strings.Contains(clauses[0].Path, vars.MaskText) {
		t.Errorf("the changes: verdict = %+v, want its path masked with %s", clauses, vars.MaskText)
	}
}

func TestWorkflowVariablesLeaveHiddenJobsAlone(t *testing.T) {
	t.Parallel()

	const src = "" +
		"workflow:\n" +
		"  rules:\n" +
		"    - variables:\n" +
		"        W: w\n" +
		"build:\n" +
		"  script: [make]\n"

	st := typedState(t, src)
	hidden := &model.Job{Name: ".tmpl", Variables: model.Variables{
		Values: map[string]model.Variable{"OWN": {Value: "t"}},
		Order:  []string{"OWN"},
	}}
	st.Typed.Jobs[".tmpl"] = hidden
	st.Typed.Order = append(st.Typed.Order, ".tmpl")

	if diags := runPhase(t, resolve.NewWorkflowPhase(resolve.WorkflowOptions{}), st); !diags.IsEmpty() {
		t.Fatalf("phase 9 reported: %v", diagMessages(diags))
	}

	if diff := cmp.Diff([]string{"OWN"}, hidden.Variables.Order); diff != "" {
		t.Errorf("variables of the hidden job (-want +got):\n%s", diff)
	}
	if got := valuesOf(t, "build", st.Typed.Jobs["build"].Variables); got["W"] != "w" {
		t.Errorf("build did not get the workflow variable: %v", got)
	}
}

func TestWorkflowRecordsTheNamesEachJobTook(t *testing.T) {
	t.Parallel()

	const src = `workflow:
  rules:
    - if: $NONE
      variables: {SKIPPED: s}
    - variables: {A: rule, B: rule}
variables: {A: global}
.hidden:
  script: make
all:
  script: make
own:
  variables: {A: job}
  script: make
listed:
  inherit: {variables: [A]}
  script: make
none:
  inherit: {variables: false}
  script: make
`
	st := typedState(t, src)
	origins := st.Prov.Entries()
	if diags := runPhase(t, resolve.NewWorkflowPhase(resolve.WorkflowOptions{}), st); !diags.IsEmpty() {
		t.Fatalf("phase 9 reported errors: %v", diagMessages(diags))
	}
	if diff := cmp.Diff(origins, st.Prov.Entries()); diff != "" {
		t.Errorf("phase 9 wrote into the table of origins, which the profiles of a set share (-before +after):\n%s", diff)
	}
	want := map[string][]string{"all": {"A", "B"}, "own": {"B"}, "listed": {"A"}}
	if diff := cmp.Diff(want, st.Workflow.JobVariables); diff != "" {
		t.Errorf("names taken (-want +got):\n%s", diff)
	}

	fork := st.Fork()
	if fork.Workflow != nil {
		t.Errorf("a fork carries the workflow result of another profile: %+v", fork.Workflow)
	}
}

func TestWorkflowAsksForTheCollectionOnce(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		src   string
		calls int
	}{
		{name: "no_workflow", src: "build:\n  script: [make]\n", calls: 0},
		{name: "a_name_without_references", src: "workflow:\n  name: release\nbuild:\n  script: [make]\n", calls: 0},
		{
			name: "if_and_name",
			src: "" +
				"workflow:\n" +
				"  name: run $CLI\n" +
				"  rules:\n" +
				"    - if: $CLI == \"x\"\n" +
				"    - if: $CLI\n" +
				"build:\n  script: [make]\n",
			calls: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			producer := func() vars.Collection {
				calls++

				return vars.NewCollection([]vars.Var{{Name: "CLI", Value: "y", Level: vars.LevelCLI}})
			}
			st, _ := runWorkflow(t, tc.src, resolve.WorkflowOptions{Variables: producer})
			if calls != tc.calls {
				t.Errorf("the producer was asked %d times, want %d", calls, tc.calls)
			}
			if tc.calls > 0 && st.Workflow.Name != "run y" {
				t.Errorf("Name = %q, want %q", st.Workflow.Name, "run y")
			}
		})
	}
}

func TestWorkflowWithoutTypedPipelineDecidesNothing(t *testing.T) {
	t.Parallel()

	st := &resolve.State{File: rootFile, Workflow: &model.WorkflowResult{Created: true}}
	if diags := runPhase(t, resolve.NewWorkflowPhase(resolve.WorkflowOptions{}), st); !diags.IsEmpty() {
		t.Errorf("phase 9 reported over a state without a model: %v", diagMessages(diags))
	}
	if st.Workflow != nil {
		t.Errorf("State.Workflow = %+v, want nil: there was no pipeline to decide about", st.Workflow)
	}
}

type typedWorkflowCase struct {
	Name       string          `yaml:"name"`
	Src        string          `yaml:"src"`
	Errors     []policyDiagRow `yaml:"errors"`
	Warnings   []policyDiagRow `yaml:"warnings"`
	ServerOnly []string        `yaml:"server_only"`
	Probe      string          `yaml:"probe"`
	Source     string          `yaml:"source"`
	OracleOpen string          `yaml:"oracle_open"`
}

func loadTypedWorkflowCases(t *testing.T) []typedWorkflowCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(typedWorkflowCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []typedWorkflowCase
	dec, err := yamlutil.Decode(typedWorkflowCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", typedWorkflowCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", typedWorkflowCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", typedWorkflowCasesFile)
	}
	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" || row.Src == "" || row.Source == "" {
			t.Fatalf("%s: row %d: name, src and source are required", typedWorkflowCasesFile, i+1)
		}
		if seen[row.Name] {
			t.Fatalf("%s: duplicate name %q", typedWorkflowCasesFile, row.Name)
		}
		seen[row.Name] = true
		for _, d := range slices.Concat(row.Errors, row.Warnings) {
			if d.Code == "" || d.Line == 0 {
				t.Fatalf("%s: row %q: a diagnostic states code and line", typedWorkflowCasesFile, row.Name)
			}
		}
	}

	return rows
}

func TestTypedWorkflowDiagnostics(t *testing.T) {
	t.Parallel()

	rows := loadTypedWorkflowCases(t)
	open := 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
	}
	t.Logf("typed workflow table: %d rows, %d oracle open", len(rows), open)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}
			parsed, diags := resolve.Parse("ci.yml", []byte(row.Src))
			if !diags.IsEmpty() {
				t.Fatalf("parse: %v", diags.Error())
			}
			res, diags := runTyped(t, "ci.yml", parsed.Body, typedOptions{})
			if res.Pipeline == nil {
				t.Fatal("pipeline is nil; phase 8 hands a pipeline over even when it reports errors")
			}
			compareTypedDiags(t, "errors", diags, typedDiagsOf(row.Errors))
			compareTypedDiags(t, "warnings", res.Warnings, typedDiagsOf(row.Warnings))
		})
	}
}

func TestTypedCarriesWorkflowIntoTheModel(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		src  string
		want *model.Workflow
	}{
		{
			name: "no_workflow",
			src:  "build:\n  script: [make]\n",
			want: nil,
		},
		{
			name: "rules_absent_and_name",
			src:  "workflow:\n  name: release\nbuild:\n  script: [make]\n",
			want: &model.Workflow{Name: "release"},
		},
		{
			name: "rules_null_is_a_written_key_without_rules",
			src:  "workflow:\n  rules:\nbuild:\n  script: [make]\n",
			want: &model.Workflow{HasRules: true},
		},
		{
			name: "changes_written_before_if",
			src: "" +
				"workflow:\n" +
				"  rules:\n" +
				"    - changes: [src/*]\n" +
				"      if: $A\n" +
				"      when: never\n" +
				"build:\n  script: [make]\n",
			want: &model.Workflow{HasRules: true, Rules: []model.WorkflowRule{{
				If:      "$A",
				Changes: &model.Changes{Paths: []string{"src/*"}},
				Clauses: []model.ClauseKind{model.ClauseChanges, model.ClauseIf},
				When:    model.WhenNever,
			}}},
		},
		{
			name: "changes_list_is_changes_paths",
			src: "" +
				"workflow:\n" +
				"  rules:\n" +
				"    - changes: [a]\n" +
				"    - changes:\n" +
				"        paths: [a]\n" +
				"build:\n  script: [make]\n",
			want: &model.Workflow{HasRules: true, Rules: []model.WorkflowRule{
				{Changes: &model.Changes{Paths: []string{"a"}}, Clauses: []model.ClauseKind{model.ClauseChanges}},
				{Changes: &model.Changes{Paths: []string{"a"}}, Clauses: []model.ClauseKind{model.ClauseChanges}},
			}},
		},
		{
			name: "changes_compare_to",
			src: "" +
				"workflow:\n" +
				"  rules:\n" +
				"    - changes:\n" +
				"        paths: [a]\n" +
				"        compare_to: main\n" +
				"build:\n  script: [make]\n",
			want: &model.Workflow{HasRules: true, Rules: []model.WorkflowRule{
				{Changes: &model.Changes{Paths: []string{"a"}, CompareTo: new("main")}, Clauses: []model.ClauseKind{model.ClauseChanges}},
			}},
		},
		{
			name: "exists_both_forms",
			src: "" +
				"workflow:\n" +
				"  rules:\n" +
				"    - exists: [Dockerfile]\n" +
				"    - exists:\n" +
				"        paths: [Dockerfile]\n" +
				"        project: group/other\n" +
				"        ref: main\n" +
				"build:\n  script: [make]\n",
			want: &model.Workflow{HasRules: true, Rules: []model.WorkflowRule{
				{Exists: &model.Exists{Paths: []string{"Dockerfile"}}, Clauses: []model.ClauseKind{model.ClauseExists}},
				{Exists: &model.Exists{Paths: []string{"Dockerfile"}, Project: "group/other", Ref: "main"}, Clauses: []model.ClauseKind{model.ClauseExists}},
			}},
		},
		{
			name: "null_clauses_are_left_out",
			src: "" +
				"workflow:\n" +
				"  rules:\n" +
				"    - if: null\n" +
				"      changes: null\n" +
				"      exists: [x]\n" +
				"build:\n  script: [make]\n",
			want: &model.Workflow{HasRules: true, Rules: []model.WorkflowRule{
				{Exists: &model.Exists{Paths: []string{"x"}}, Clauses: []model.ClauseKind{model.ClauseExists}},
			}},
		},
		{
			name: "accepted_keys_are_kept_as_written",
			src: "" +
				"workflow:\n" +
				"  rules:\n" +
				"    - if: $A\n" +
				"      allow_failure: true\n" +
				"      needs: [x]\n" +
				"build:\n  script: [make]\n",
			want: &model.Workflow{HasRules: true, Rules: []model.WorkflowRule{{
				If:           "$A",
				Clauses:      []model.ClauseKind{model.ClauseIf},
				AllowFailure: true,
				Needs:        []any{"x"},
			}}},
		},
		{
			name: "variables_and_auto_cancel",
			src: "" +
				"workflow:\n" +
				"  auto_cancel:\n" +
				"    on_new_commit: interruptible\n" +
				"  rules:\n" +
				"    - when: always\n" +
				"      variables:\n" +
				"        B: \"2\"\n" +
				"        A: \"1\"\n" +
				"      auto_cancel:\n" +
				"        on_job_failure: all\n" +
				"build:\n  script: [make]\n",
			want: &model.Workflow{
				AutoCancel: &model.AutoCancel{OnNewCommit: "interruptible"},
				HasRules:   true,
				Rules: []model.WorkflowRule{{
					When: model.WhenAlways,
					Variables: model.Variables{
						Values: map[string]model.Variable{"B": {Value: "2"}, "A": {Value: "1"}},
						Order:  []string{"B", "A"},
					},
					AutoCancel: &model.AutoCancel{OnJobFailure: "all"},
				}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			st := typedState(t, tc.src)
			got := st.Typed.Workflow
			ignorePos := cmp.FilterPath(func(p cmp.Path) bool {
				return strings.HasSuffix(p.Last().String(), "Pos")
			}, cmp.Ignore())
			if diff := cmp.Diff(tc.want, got, ignorePos); diff != "" {
				t.Errorf("Pipeline.Workflow (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTypedCarriesInheritIntoTheModel(t *testing.T) {
	t.Parallel()

	no, yes := false, true
	for _, tc := range []struct {
		name    string
		inherit string
		want    *model.Inherit
	}{
		{name: "absent", inherit: "", want: nil},
		{name: "booleans", inherit: "  inherit:\n    default: false\n    variables: true\n",
			want: &model.Inherit{Default: &no, Variables: &yes}},
		{name: "lists", inherit: "  inherit:\n    default: [image, retry]\n    variables: [A, B]\n",
			want: &model.Inherit{DefaultKeys: []string{"image", "retry"}, VariableNames: []string{"A", "B"}}},
		{name: "empty_lists", inherit: "  inherit:\n    default: []\n    variables: []\n",
			want: &model.Inherit{DefaultKeys: []string{}, VariableNames: []string{}}},
		{name: "variables_only", inherit: "  inherit:\n    variables: false\n",
			want: &model.Inherit{Variables: &no}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := "build:\n  script: [make]\n" + tc.inherit
			st := typedState(t, src)
			job := st.Typed.Jobs["build"]
			if job == nil {
				t.Fatal("build is not in the model")
			}
			if diff := cmp.Diff(tc.want, job.Inherit); diff != "" {
				t.Errorf("Job.Inherit (-want +got):\n%s", diff)
			}
		})
	}
}

func TestWorkflowEmptyCompareToCreatesNoPipeline(t *testing.T) {
	t.Parallel()

	for _, compareTo := range []string{"''", "$EMPTY"} {
		src := "variables: {EMPTY: ''}\nworkflow:\n  rules:\n    - changes:\n        paths: [a]\n        compare_to: " + compareTo +
			"\n    - when: always\nj:\n  script: [make]\n"
		changes := rules.NewChanges(rules.Base{
			Source: "push",
			Git: gitctx.Context{
				HeadSHA: gitctx.Present("0123456789abcdef0123456789abcdef01234567"),
				Shallow: gitctx.Shallow{Incomplete: gitctx.FlagNo},
			},
			Repo: absentRepo{},
		})
		st, diags := runWorkflow(t, src, resolve.WorkflowOptions{Changes: changes})
		if !diags.IsEmpty() {
			t.Errorf("compare_to %s: %v, want no diagnostics", compareTo, diags)
		}
		if st.Workflow.Created || st.Workflow.Err != nil {
			t.Errorf("compare_to %s: Created %v, Err %v, want false, nil", compareTo, st.Workflow.Created, st.Workflow.Err)
		}
		const want = "compare_to is empty, so it names no commit; GitLab creates no pipeline"
		evaluations := st.Workflow.Decision.Evaluations
		if len(evaluations) != 1 || len(evaluations[0].Clauses) != 1 || evaluations[0].Clauses[0].Reason != want {
			t.Errorf("compare_to %s: evaluations %+v, want one changes clause with the reason %q", compareTo, evaluations, want)
		}
	}
}
