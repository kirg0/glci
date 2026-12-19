package resolve_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const graphCasesFile = "../../testdata/graph/phase.yaml"

type graphCase struct {
	Name       string           `yaml:"name"`
	Src        string           `yaml:"src"`
	Vars       []workflowVar    `yaml:"vars"`
	Phase9     bool             `yaml:"phase9"`
	Limit      int              `yaml:"limit"`
	Upstream   *[]graphDiagWant `yaml:"upstream"`
	Rules      []graphDiagWant  `yaml:"rules"`
	Want       graphWant        `yaml:"want"`
	Source     string           `yaml:"source"`
	OracleOpen string           `yaml:"oracle_open"`
	Probe      string           `yaml:"probe"`
	Server     any              `yaml:"server"`
	ServerJobs []string         `yaml:"server_jobs"`
	Pending    string           `yaml:"pending"`
}

type graphWant struct {
	GraphNil bool                `yaml:"graph_nil"`
	Stages   []string            `yaml:"stages"`
	Nodes    *[]string           `yaml:"nodes"`
	Preds    map[string][]string `yaml:"preds"`
	Order    []string            `yaml:"order"`
	Cycle    bool                `yaml:"cycle"`
	Diags    *[]graphDiagWant    `yaml:"diags"`
}

type graphDiagWant struct {
	Code string `yaml:"code"`
	Msg  string `yaml:"msg"`
}

func loadGraphCases(t *testing.T) []graphCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(graphCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []graphCase
	dec, err := yamlutil.Decode(graphCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", graphCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", graphCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", graphCasesFile)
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
		if row.Want.Diags == nil {
			t.Fatalf("row %q: want.diags is required ([] for none)", row.Name)
		}
		for _, d := range append(slices.Clone(*row.Want.Diags), upstreamOf(row)...) {
			if d.Code == "" || d.Msg == "" {
				t.Fatalf("row %q: a diagnostic states code and msg", row.Name)
			}
		}
		w := row.Want
		if w.GraphNil && (w.Stages != nil || w.Nodes != nil || w.Preds != nil || w.Order != nil || w.Cycle) {
			t.Fatalf("row %q: graph_nil states nothing else about the graph", row.Name)
		}
		if w.Cycle && w.Order != nil {
			t.Fatalf("row %q: a cycle leaves no order; state one or the other", row.Name)
		}
	}

	return rows
}

func graphTarget(row graphCase) gitlabver.Target {
	target, _ := gitlabver.Resolve(gitlabver.Sources{Limits: gitlabver.Limits{CINeedsSizeLimit: row.Limit}})

	return target
}

func upstreamOf(row graphCase) []graphDiagWant {
	if row.Upstream == nil {
		return nil
	}

	return *row.Upstream
}

func checkUpstream(t *testing.T, row graphCase, got []errs.Error) {
	t.Helper()

	have := make([]graphDiagWant, 0, len(got))
	for _, e := range got {
		have = append(have, graphDiagWant{Code: e.Code, Msg: e.Msg})
	}
	if diff := cmp.Diff(upstreamOf(row), have, cmpopts.EquateEmpty()); diff != "" {
		t.Fatalf("phases 1 to 8 reported other than the row's upstream (-upstream +got):\n%s", diff)
	}
}

func graphState(t *testing.T, row graphCase) *resolve.State {
	t.Helper()

	var st *resolve.State
	if row.Upstream == nil {
		st = typedState(t, row.Src)
	} else {
		codes := make([]string, 0, len(*row.Upstream))
		for _, d := range *row.Upstream {
			codes = append(codes, d.Code)
		}
		st = typedStateReporting(t, row.Src, codes)
		checkUpstream(t, row, st.Diag.Errs)
	}
	st.Target = graphTarget(row)
	if row.Phase9 {
		opts := resolve.WorkflowOptions{Variables: cliVars(row.Vars)}
		if diags := runPhase(t, resolve.NewWorkflowPhase(opts), st); !diags.IsEmpty() {
			t.Fatalf("phase 9 reported on the input; the row is about phase 12:\n%s", renderTypedDiags(diags))
		}
	}
	seedInstances(t, st)
	opts := resolve.JobRulesOptions{Variables: cliVars(row.Vars)}
	diags := runPhase(t, resolve.NewJobRulesPhase(opts), st)
	have := make([]graphDiagWant, 0, len(diags.Errs))
	for _, e := range diags.Errs {
		have = append(have, graphDiagWant{Code: e.Code, Msg: e.Msg})
	}
	if diff := cmp.Diff(row.Rules, have, cmpopts.EquateEmpty()); diff != "" {
		t.Fatalf("phase 11 reported other than the row's rules (-rules +got):\n%s", diff)
	}
	if st.Diag.Len() != len(upstreamOf(row)) {
		t.Fatalf("phases 1 to 11 reported on the input:\n%s", renderTypedDiags(st.Diag))
	}

	return st
}

type jobrulesMark struct {
	calls int
	n     int
}

func (m *jobrulesMark) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id == resolve.PhaseJobrules {
		m.calls++
		m.n = st.Diag.Len()
	}
}

func graphInPipeline(t *testing.T, row graphCase) (*resolve.State, errs.List) {
	t.Helper()

	st := &resolve.State{
		File:   rootFile,
		Source: []byte(row.Src),
		Prov:   provenance.NewBuilder(),
		Target: graphTarget(row),
	}
	phases := realPhases()
	if row.Phase9 {
		phases = append(phases, resolve.NewWorkflowPhase(resolve.WorkflowOptions{Variables: cliVars(row.Vars)}))
	}
	phases = append(phases,
		resolve.NewMatrixPhase(),
		resolve.NewJobRulesPhase(resolve.JobRulesOptions{Variables: cliVars(row.Vars)}),
		resolve.NewGraphPhase(),
	)
	mark := &jobrulesMark{}
	mustPipeline(t, resolve.PipelineOptions{Phases: phases, Hooks: []resolve.Hook{mark}}).Run(context.Background(), st)
	if mark.calls != 1 {
		t.Fatalf("phase 11 ran %d times in the pipeline, want once: %v", mark.calls, diagMessages(st.Diag))
	}
	if mark.n != len(upstreamOf(row))+len(row.Rules) {
		t.Fatalf("phases 1 to 11 reported in the pipeline:\n%s", renderTypedDiags(st.Diag))
	}
	checkUpstream(t, row, st.Diag.Errs[:len(upstreamOf(row))])

	return st, errs.List{Errs: st.Diag.Errs[mark.n:]}
}

func TestGraphPhase(t *testing.T) {
	t.Parallel()

	rows := loadGraphCases(t)
	open, pending := 0, 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
		if row.Pending != "" {
			pending++
		}
	}
	t.Logf("graph table: %d rows, %d oracle open, %d pending", len(rows), open, pending)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.Pending != "" {
				t.Skip(row.Pending)
			}
			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}

			st := graphState(t, row)
			jobsBefore := summarizeJobs(st.Jobs)
			before := st.Diag.Len()

			phase := resolve.NewGraphPhase()
			if phase.ID() != resolve.PhaseGraph {
				t.Fatalf("NewGraphPhase().ID() = %q, want %q", phase.ID(), resolve.PhaseGraph)
			}
			diags := runPhase(t, phase, st)
			if st.Diag.Len() != before {
				t.Errorf("State.Diag grew from %d to %d over phase 12; its diagnostics are returned", before, st.Diag.Len())
			}
			if st.Halted() {
				t.Error("phase 12 halted the run")
			}
			if diff := cmp.Diff(jobsBefore, summarizeJobs(st.Jobs)); diff != "" {
				t.Errorf("phase 12 changed State.Jobs (-before +after):\n%s", diff)
			}

			checkGraphDiags(t, *row.Want.Diags, diags)
			checkGraph(t, row.Want, st.Graph)

			first := st.Graph
			again := runPhase(t, phase, st)
			if diff := cmp.Diff(diagMessages(diags), diagMessages(again)); diff != "" {
				t.Errorf("a second run returned other diagnostics (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(first, st.Graph); diff != "" {
				t.Errorf("a second run over the same state built another graph (-first +second):\n%s", diff)
			}

			inPipeline, pipeDiags := graphInPipeline(t, row)
			if diff := cmp.Diff(diagMessages(diags), diagMessages(pipeDiags)); diff != "" {
				t.Errorf("phase 12 inside the pipeline reported differently from phase 12 alone (-alone +pipeline):\n%s", diff)
			}
			if diff := cmp.Diff(first, inPipeline.Graph); diff != "" {
				t.Errorf("phase 12 inside the pipeline built another graph (-alone +pipeline):\n%s", diff)
			}
		})
	}
}

func checkGraphDiags(t *testing.T, want []graphDiagWant, got errs.List) {
	t.Helper()

	gotRows := make([]graphDiagWant, 0, got.Len())
	for _, e := range got.Errs {
		gotRows = append(gotRows, graphDiagWant{Code: e.Code, Msg: e.Msg})
		if e.Pos.File != rootFile {
			t.Errorf("%q is reported in file %q, want %q", e.Msg, e.Pos.File, rootFile)
		}
		spec, ok := check.Find(check.ID(e.Code))
		if !ok {
			t.Errorf("%q carries %q, which is no check of the catalog", e.Msg, e.Code)

			continue
		}
		if spec.Severity != check.SeverityBlock {
			t.Errorf("%s is %v in the catalog, and phase 12 returns it as an error", e.Code, spec.Severity)
		}
	}
	less := func(a, b graphDiagWant) bool { return a.Code+"\x00"+a.Msg < b.Code+"\x00"+b.Msg }
	if diff := cmp.Diff(want, gotRows, cmpopts.EquateEmpty(), cmpopts.SortSlices(less)); diff != "" {
		t.Errorf("phase 12 diagnostics (-want +got):\n%s", diff)
	}
}

func checkGraph(t *testing.T, want graphWant, g *graph.Graph) {
	t.Helper()

	if want.GraphNil {
		if g != nil {
			t.Errorf("State.Graph is set, want nil: %d nodes", len(g.Nodes))
		}

		return
	}
	if g == nil {
		t.Fatal("State.Graph is nil after phase 12 over a created pipeline")
	}

	nameOf := func(i int) string {
		if i < 0 || i >= len(g.Nodes) {
			return "<out of range>"
		}

		return g.Nodes[i].Name
	}
	namesOf := func(idx []int) []string {
		out := make([]string, 0, len(idx))
		for _, i := range idx {
			out = append(out, nameOf(i))
		}

		return out
	}

	if want.Stages != nil {
		if diff := cmp.Diff(want.Stages, g.Stages); diff != "" {
			t.Errorf("Graph.Stages (-want +got):\n%s", diff)
		}
	}
	nodes := make([]string, 0, len(g.Nodes))
	byName := make(map[string]int, len(g.Nodes))
	for i, n := range g.Nodes {
		nodes = append(nodes, n.Name)
		byName[n.Name] = i
	}
	if want.Nodes != nil {
		if diff := cmp.Diff(*want.Nodes, nodes, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("Graph.Nodes (-want +got):\n%s", diff)
		}
	}
	for name, preds := range want.Preds {
		i, ok := byName[name]
		if !ok {
			t.Errorf("no node %q in the graph: %v", name, nodes)

			continue
		}
		if diff := cmp.Diff(preds, namesOf(g.Nodes[i].Needs), cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("predecessors of %q (-want +got):\n%s", name, diff)
		}
	}

	if want.Cycle {
		if g.Order != nil {
			t.Errorf("Graph.Order = %v on a graph with a cycle, want nil", namesOf(g.Order))
		}
		if len(g.Cycle) == 0 {
			t.Error("Graph.Cycle is empty on a graph with a cycle")
		}

		return
	}
	if g.Cycle != nil {
		t.Errorf("Graph.Cycle = %v on an acyclic graph", namesOf(g.Cycle))
	}
	if len(g.Order) != len(g.Nodes) {
		t.Fatalf("Graph.Order holds %d of %d nodes: %v", len(g.Order), len(g.Nodes), namesOf(g.Order))
	}
	at := make(map[int]int, len(g.Order))
	for pos, i := range g.Order {
		at[i] = pos
	}
	for i, n := range g.Nodes {
		for _, p := range n.Needs {
			if at[p] >= at[i] {
				t.Errorf("Graph.Order puts %q before its predecessor %q: %v", n.Name, nameOf(p), namesOf(g.Order))
			}
		}
	}
	if want.Order != nil {
		if diff := cmp.Diff(want.Order, namesOf(g.Order)); diff != "" {
			t.Errorf("Graph.Order (-want +got):\n%s", diff)
		}
	}
}

func TestGraphPhaseWithoutJobs(t *testing.T) {
	t.Parallel()

	st := typedStateReporting(t, "build:\n  script: [make]\n  needs: [ghost]\n", []string{"cfg.needs"})
	if st.Jobs != nil {
		t.Fatalf("State.Jobs = %d entries before phase 10 ran, want nil", len(st.Jobs))
	}
	st.Graph = &graph.Graph{Stages: []string{"stale"}}

	if diags := runPhase(t, resolve.NewGraphPhase(), st); !diags.IsEmpty() {
		t.Errorf("phase 12 reported without jobs:\n%s", renderTypedDiags(diags))
	}
	if st.Graph != nil {
		t.Errorf("State.Graph = %+v without jobs, want nil", st.Graph)
	}

	st.Jobs = []model.ResolvedJob{}
	_ = runPhase(t, resolve.NewGraphPhase(), st)
	if st.Graph == nil {
		t.Error("State.Graph is nil over an empty, non-nil State.Jobs; empty is not nil")
	}
}
