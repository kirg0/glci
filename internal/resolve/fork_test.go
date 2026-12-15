package resolve_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

func forkFixture(t *testing.T) *resolve.State {
	t.Helper()

	parsed, diags := resolve.Parse(rootFile, []byte("build:\n  script: [make]\n"))
	if !diags.IsEmpty() {
		t.Fatalf("Parse: %v", diags)
	}
	st := stateOver(rootFile, parsed.Body, provenance.NewBuilder())
	st.Specs = parsed.Specs
	st.Source = []byte("build:\n  script: [make]\n")
	st.Target, _ = gitlabver.Resolve(gitlabver.Sources{})
	st.Spec = &model.Spec{Order: []string{"name"}, Inputs: map[string]*model.Input{"name": {}}}
	st.IncludeReads = resolve.IncludeReads{Variables: []string{"A"}, Commit: true}

	when := model.WhenManual
	shared := &model.Job{
		Name:      "build",
		Script:    []string{"make"},
		Variables: model.Variables{Values: map[string]model.Variable{"A": {Value: "a"}}, Order: []string{"A"}},
		Rules:     []model.Rule{{If: `$A == "a"`, When: &when}},
		Run:       []model.Opaque{map[string]any{"step": "one"}},
	}
	st.Typed = &model.Pipeline{
		Spec:   st.Spec,
		Stages: []string{"build"},
		Jobs:   map[string]*model.Job{"build": shared, "alias": shared},
		Order:  []string{"build", "alias"},
	}
	st.Workflow = &model.WorkflowResult{Evaluated: true, Created: true}
	st.Jobs = []model.ResolvedJob{{}}
	st.Graph = &graph.Graph{Stages: []string{"build"}}
	st.Diag = errs.List{Errs: append(make([]errs.Error, 0, 4), errs.Error{Code: "zzz.diag"})}
	st.Warnings = errs.List{Errs: append(make([]errs.Error, 0, 4), errs.Error{Code: "zzz.warn"})}
	st.Halt()

	return st
}

func TestForkCopiesTypedDeeply(t *testing.T) {
	t.Parallel()

	st := forkFixture(t)
	cp := st.Fork()

	if cp == st {
		t.Fatalf("Fork returned the state itself")
	}
	if diff := cmp.Diff(st.Typed, cp.Typed); diff != "" {
		t.Errorf("the copy of Typed differs from the original (-original +copy):\n%s", diff)
	}
	if cp.Typed == st.Typed {
		t.Fatalf("Typed is shared with the original")
	}

	orig, job := st.Typed.Jobs["build"], cp.Typed.Jobs["build"]
	if job == orig {
		t.Fatalf("the job build is shared with the original")
	}
	if cp.Typed.Jobs["alias"] != job {
		t.Errorf("build and alias share one job in the original and two in the copy; a pointer is copied once")
	}

	cp.Typed.Jobs["zzz-new"] = &model.Job{}
	cp.Typed.Order[0] = "zzz-mutated"
	cp.Typed.Stages[0] = "zzz-mutated"
	job.Script[0] = "zzz-mutated"
	job.Variables.Values["A"] = model.Variable{Value: "zzz-mutated"}
	*job.Rules[0].When = model.WhenNever
	job.Run[0].(map[string]any)["step"] = "zzz-mutated"

	want := forkFixture(t).Typed
	if diff := cmp.Diff(want, st.Typed); diff != "" {
		t.Errorf("the original changed under a mutation of the copy (-before +after):\n%s", diff)
	}
	if cmp.Equal(want, cp.Typed) {
		t.Fatalf("the mutation of the copy did not take; the control proves nothing")
	}
}

func TestForkKeepsAnEmptyStagesListApartFromAbsent(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		stages []string
	}{
		{name: "empty", stages: []string{}},
		{name: "absent", stages: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			st := forkFixture(t)
			st.Typed.Stages = tc.stages
			cp := st.Fork()

			if (cp.Typed.Stages == nil) != (tc.stages == nil) {
				t.Errorf("copy Stages nil = %t, original nil = %t; the two answers differ for the graph",
					cp.Typed.Stages == nil, tc.stages == nil)
			}
			if len(cp.Typed.Stages) != 0 {
				t.Errorf("copy Stages = %q, want none", cp.Typed.Stages)
			}
		})
	}
}

func TestForkKeepsTheRestOfTheState(t *testing.T) {
	t.Parallel()

	st := forkFixture(t)
	cp := st.Fork()

	if cp.Tree != st.Tree || cp.Prov != st.Prov || cp.Spec != st.Spec || cp.Specs != st.Specs || cp.Files != st.Files {
		t.Errorf("Tree, Prov, Spec, Specs and Files are meant to stay shared: no phase after 8 writes them")
	}
	if string(cp.Source) != string(st.Source) || cp.File != st.File {
		t.Errorf("File %q and Source %q, want %q and %q", cp.File, cp.Source, st.File, st.Source)
	}
	if diff := cmp.Diff(st.Target, cp.Target); diff != "" {
		t.Errorf("Target (-original +copy):\n%s", diff)
	}
	if diff := cmp.Diff(st.IncludeReads, cp.IncludeReads); diff != "" {
		t.Errorf("IncludeReads (-original +copy):\n%s", diff)
	}
	if !cp.Halted() {
		t.Errorf("the copy of a halted state is not halted")
	}

	if cp.Workflow != nil || cp.Jobs != nil || cp.Graph != nil {
		t.Errorf("Workflow, Jobs and Graph of the copy = %v, %v, %v; want nil: phases 9-12 run on it afresh",
			cp.Workflow, cp.Jobs, cp.Graph)
	}
	if st.Workflow == nil || st.Jobs == nil || st.Graph == nil {
		t.Errorf("Fork cleared Workflow, Jobs or Graph of the original")
	}

	if diff := cmp.Diff(st.Diag, cp.Diag); diff != "" {
		t.Errorf("Diag (-original +copy):\n%s", diff)
	}
	if diff := cmp.Diff(st.Warnings, cp.Warnings); diff != "" {
		t.Errorf("Warnings (-original +copy):\n%s", diff)
	}
	cp.Diag.Add(errs.Error{Code: "zzz.copy"})
	cp.Warnings.Add(errs.Error{Code: "zzz.copy"})
	st.Diag.Add(errs.Error{Code: "zzz.original"})
	st.Warnings.Add(errs.Error{Code: "zzz.original"})
	for _, l := range []struct {
		name string
		got  errs.List
	}{{"Diag", cp.Diag}, {"Warnings", cp.Warnings}} {
		if got := codesOf(l.got); got[len(got)-1] != "zzz.copy" {
			t.Errorf("%s of the copy = %v; an append to the original wrote into it", l.name, got)
		}
	}
	if got := codesOf(st.Diag); len(got) != 2 || got[1] != "zzz.original" {
		t.Errorf("Diag of the original = %v, want [zzz.diag zzz.original]", got)
	}
}

func TestForkOfAStateWithoutTyped(t *testing.T) {
	t.Parallel()

	st := stateOver(rootFile, yamlutil.Node(nil), nil)
	if cp := st.Fork(); cp.Typed != nil {
		t.Errorf("Typed of the copy = %+v, want nil", cp.Typed)
	}
}

func TestForksDoNotShareWithEachOther(t *testing.T) {
	t.Parallel()

	st := forkFixture(t)
	a, b := st.Fork(), st.Fork()
	if a.Typed == b.Typed || a.Typed.Jobs["build"] == b.Typed.Jobs["build"] {
		t.Fatalf("two forks of one state share Typed or a job")
	}
	a.Typed.Jobs["build"].Script[0] = "zzz-mutated"
	if got := b.Typed.Jobs["build"].Script[0]; got != "make" {
		t.Errorf("script of the second fork = %q after a mutation of the first, want %q", got, "make")
	}
}

func TestForkKeepsTypedSpecTheSpecOfTheState(t *testing.T) {
	t.Parallel()

	st := forkFixture(t)
	if st.Typed.Spec != st.Spec {
		t.Fatalf("the fixture is meant to hold Typed.Spec == Spec")
	}
	cp := st.Fork()
	if cp.Typed.Spec != cp.Spec {
		t.Errorf("Typed.Spec of the copy is not its Spec; the original holds them as one pointer")
	}

	apart := forkFixture(t)
	apart.Typed.Spec = &model.Spec{Order: []string{"name"}, Inputs: map[string]*model.Input{"name": {}}}
	own := apart.Fork()
	if own.Typed.Spec == apart.Typed.Spec || own.Typed.Spec == apart.Spec {
		t.Errorf("a Typed.Spec apart from Spec is shared by the copy; only the pointer Spec stays shared")
	}
	if diff := cmp.Diff(apart.Typed.Spec, own.Typed.Spec); diff != "" {
		t.Errorf("Typed.Spec of the copy (-original +copy):\n%s", diff)
	}
}

const forkPipelineConfig = `spec:
  inputs:
    name:
      default: x
---
workflow:
  rules:
    - if: $MODE == "full"
      variables:
        DEPLOY: "on"
    - when: always
variables:
  GLOBAL: one
stages: [build, test]
.base:
  script:
    - make $[[ inputs.name ]]
build:
  extends: .base
  rules:
    - if: $MODE == "full"
      variables:
        LEVEL: high
      when: manual
    - when: on_success
test:
  stage: test
  script: [make test]
  parallel:
    matrix:
      - OS: [linux, windows]
  needs: [build]
`

func forkTypedState(t *testing.T) *resolve.State {
	t.Helper()

	st := typedState(t, forkPipelineConfig)
	if st.Typed == nil || st.Spec == nil || st.Tree == nil {
		t.Fatalf("phases 1-8 left Typed, Spec or Tree nil")
	}

	return st
}

func runProfilePhases(t *testing.T, st *resolve.State, mode string) {
	t.Helper()

	coll := vars.NewCollection([]vars.Var{{Name: "MODE", Value: mode, Level: vars.LevelProfile}})
	env := resolve.ConfigVariables(func() vars.Collection { return coll })
	for _, ph := range []resolve.Phase{
		resolve.NewWorkflowPhase(resolve.WorkflowOptions{Variables: env}),
		resolve.NewMatrixPhase(),
		resolve.NewJobRulesPhase(resolve.JobRulesOptions{Variables: env}),
		resolve.NewGraphPhase(),
	} {
		if diags := runPhase(t, ph, st); !diags.IsEmpty() {
			t.Fatalf("%s under MODE=%s: %v", ph.ID(), mode, diagMessages(diags))
		}
	}
	if st.Jobs == nil || st.Graph == nil {
		t.Fatalf("phases 9-12 under MODE=%s left Jobs or Graph nil", mode)
	}
}

type sharedSnapshot struct {
	tree    []byte
	origins []provenance.EntryWithKey
}

func snapshotShared(t *testing.T, st *resolve.State) sharedSnapshot {
	t.Helper()

	doc, err := yamlutil.Render(st.Body())
	if err != nil {
		t.Fatalf("rendering the tree: %v", err)
	}

	return sharedSnapshot{tree: doc, origins: st.Prov.Entries()}
}

// Fork shares Tree, Prov and Spec on the assumption that phases 9-12 do not write them
func TestPhases9To12OnAForkLeaveTheOriginalAlone(t *testing.T) {
	t.Parallel()

	ref := forkTypedState(t)

	control := forkTypedState(t)
	runProfilePhases(t, control, "full")
	if cmp.Equal(ref.Typed, control.Typed) {
		t.Fatalf("phases 9-12 did not change Typed of the state they ran on; the guard proves nothing")
	}

	st := forkTypedState(t)
	tree, root := st.Tree, st.Body()
	before := snapshotShared(t, st)
	for _, mode := range []string{"full", "lite"} {
		runProfilePhases(t, st.Fork(), mode)
	}

	if st.Tree != tree || st.Body() != root {
		t.Errorf("the tree of the original was replaced")
	}
	after := snapshotShared(t, st)
	if diff := cmp.Diff(string(before.tree), string(after.tree)); diff != "" {
		t.Errorf("the tree of the original changed (-before +after):\n%s", diff)
	}
	if diff := cmp.Diff(before.origins, after.origins); diff != "" {
		t.Errorf("the origins of the original changed (-before +after):\n%s", diff)
	}
	if diff := cmp.Diff(ref.Spec, st.Spec); diff != "" {
		t.Errorf("Spec of the original changed (-reference +after):\n%s", diff)
	}
	if diff := cmp.Diff(ref.Typed, st.Typed); diff != "" {
		t.Errorf("Typed of the original changed (-reference +after):\n%s", diff)
	}
	if st.Workflow != nil || st.Jobs != nil || st.Graph != nil {
		t.Errorf("phases 9-12 on a fork wrote Workflow, Jobs or Graph of the original")
	}
}
