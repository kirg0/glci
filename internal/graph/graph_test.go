package graph_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const buildCasesFile = "../../testdata/graph/build.yaml"

var defaultStages = []string{".pre", "build", "test", "deploy", ".post"}

func TestComposeStages(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		declared []string
		want     []string
	}{
		{name: "nil_is_the_default_list", declared: nil, want: defaultStages},
		{name: "empty_stays_empty_without_edges", declared: []string{}, want: []string{}},
		{name: "declared_gets_the_edges", declared: []string{"build", "deploy"}, want: []string{".pre", "build", "deploy", ".post"}},
		{
			name:     "edges_in_the_middle_move_to_the_ends",
			declared: []string{"build", ".post", "test", ".pre", "deploy"},
			want:     []string{".pre", "build", "test", "deploy", ".post"},
		},
		{name: "already_wrapped_stays_as_is", declared: []string{".pre", "lint", ".post"}, want: []string{".pre", "lint", ".post"}},
		{name: "only_the_edges", declared: []string{".post", ".pre"}, want: []string{".pre", ".post"}},
		{name: "a_repeat_stands_once_at_its_first_place", declared: []string{"a", "a", "b", "a"}, want: []string{".pre", "a", "b", ".post"}},
		{name: "a_repeated_edge_stands_once", declared: []string{".pre", "a", ".pre", ".post", ".post"}, want: []string{".pre", "a", ".post"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			before := slices.Clone(tc.declared)

			got := graph.ComposeStages(tc.declared)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("ComposeStages(%q) (-want +got):\n%s", tc.declared, diff)
			}
			if diff := cmp.Diff(before, tc.declared); diff != "" {
				t.Errorf("ComposeStages wrote to its argument (-before +after):\n%s", diff)
			}
			if diff := cmp.Diff(got, graph.ComposeStages(got)); diff != "" {
				t.Errorf("ComposeStages is not idempotent (-once +twice):\n%s", diff)
			}
		})
	}
}

func TestFindCycle(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		preds [][]int
		want  []int
	}{
		{name: "empty", preds: nil, want: nil},
		{name: "acyclic_chain", preds: [][]int{{}, {0}, {1}}, want: nil},
		{name: "acyclic_diamond", preds: [][]int{{}, {0}, {0}, {1, 2}}, want: nil},
		{name: "self", preds: [][]int{{}, {1}}, want: []int{1}},
		{name: "two_nodes", preds: [][]int{{1}, {0}}, want: []int{0, 1}},
		{name: "three_nodes", preds: [][]int{{2}, {0}, {1}}, want: []int{0, 1, 2}},
		{name: "unreachable_from_the_first_node", preds: [][]int{{}, {0, 3}, {1}, {2}}, want: []int{1, 2, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := graph.FindCycle(tc.preds)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("FindCycle(%v) = %v, want no cycle", tc.preds, got)
				}

				return
			}
			checkCycle(t, tc.preds, got)
			if diff := cmp.Diff(tc.want, sortedCopy(got)); diff != "" {
				t.Errorf("FindCycle(%v) = %v: the nodes on it (-want +got):\n%s", tc.preds, got, diff)
			}
		})
	}
}

func checkCycle(t *testing.T, preds [][]int, cycle []int) {
	t.Helper()

	if len(cycle) == 0 {
		t.Fatal("no cycle was returned on a graph that has one")
	}
	seen := map[int]bool{}
	for _, n := range cycle {
		if n < 0 || n >= len(preds) {
			t.Fatalf("cycle %v holds %d, outside the %d nodes", cycle, n, len(preds))
		}
		if seen[n] {
			t.Fatalf("cycle %v passes %d twice", cycle, n)
		}
		seen[n] = true
	}
	edge := func(from, to int) bool { return slices.Contains(preds[from], to) }
	forward, backward := true, true
	for i, n := range cycle {
		next := cycle[(i+1)%len(cycle)]
		forward = forward && edge(n, next)
		backward = backward && edge(next, n)
	}
	if !forward && !backward {
		t.Errorf("cycle %v is not closed by the edges of %v in either direction", cycle, preds)
	}
}

func sortedCopy(s []int) []int {
	out := slices.Clone(s)
	slices.Sort(out)

	return out
}

type buildCase struct {
	Name   string    `yaml:"name"`
	Stages []string  `yaml:"stages"`
	Jobs   []jobRow  `yaml:"jobs"`
	Want   buildWant `yaml:"want"`
	Source string    `yaml:"source"`
}

type jobRow struct {
	Name     string     `yaml:"name"`
	Stage    string     `yaml:"stage"`
	Excluded bool       `yaml:"excluded"`
	Needs    *[]needRow `yaml:"needs"`
}

type needRow struct {
	Job      string `yaml:"job"`
	Project  string `yaml:"project"`
	Pipeline string `yaml:"pipeline"`
	Ref      string `yaml:"ref"`
	Optional bool   `yaml:"optional"`
}

type buildWant struct {
	Nodes *[]nodeWant `yaml:"nodes"`
	Order *[]string   `yaml:"order"`
	Cycle []string    `yaml:"cycle"`
}

type nodeWant struct {
	Name  string   `yaml:"name"`
	Job   int      `yaml:"job"`
	Stage int      `yaml:"stage"`
	DAG   bool     `yaml:"dag"`
	Needs []string `yaml:"needs"`
}

func loadBuildCases(t *testing.T) []buildCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(buildCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []buildCase
	dec, err := yamlutil.Decode(buildCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", buildCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", buildCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", buildCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" || row.Stages == nil {
			t.Fatalf("row %d: name and stages are required", i+1)
		}
		if seen[row.Name] {
			t.Fatalf("duplicate name %q", row.Name)
		}
		seen[row.Name] = true
		if row.Source == "" {
			t.Fatalf("row %q names no source; an expectation nobody can trace back is a guess", row.Name)
		}
		if row.Want.Nodes == nil {
			t.Fatalf("row %q: want.nodes is required ([] for none)", row.Name)
		}
		if row.Want.Cycle != nil && row.Want.Order != nil {
			t.Fatalf("row %q: a cycle leaves no order; state one or the other", row.Name)
		}
		names := map[string]bool{}
		for _, j := range row.Jobs {
			if j.Name == "" || j.Stage == "" {
				t.Fatalf("row %q: a job states name and stage", row.Name)
			}
			if names[j.Name] {
				t.Fatalf("row %q: job %q twice; the rows name nodes by job name", row.Name, j.Name)
			}
			names[j.Name] = true
		}
	}

	return rows
}

func jobsOf(rows []jobRow) []model.ResolvedJob {
	out := make([]model.ResolvedJob, 0, len(rows))
	for _, r := range rows {
		var needs []model.Need
		if r.Needs != nil {
			needs = make([]model.Need, 0, len(*r.Needs))
			for _, n := range *r.Needs {
				needs = append(needs, model.Need{Job: n.Job, Project: n.Project, Pipeline: n.Pipeline, Ref: n.Ref, Optional: n.Optional})
			}
		}
		out = append(out, model.ResolvedJob{
			Job:            &model.Job{Name: r.Name, Stage: r.Stage, Needs: needs},
			Name:           r.Name,
			Included:       !r.Excluded,
			EffectiveWhen:  model.WhenOnSuccess,
			EffectiveNeeds: needs,
		})
	}

	return out
}

func TestBuild(t *testing.T) {
	t.Parallel()

	rows := loadBuildCases(t)
	t.Logf("graph build table: %d rows", len(rows))

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			jobs := jobsOf(row.Jobs)
			reference := jobsOf(row.Jobs)
			stages := slices.Clone(row.Stages)

			g := graph.Build(stages, jobs)
			if g == nil {
				t.Fatal("Build returned nil")
			}
			if diff := cmp.Diff(row.Stages, stages); diff != "" {
				t.Errorf("Build wrote to the stage list (-before +after):\n%s", diff)
			}
			if diff := cmp.Diff(reference, jobs); diff != "" {
				t.Errorf("Build wrote to the jobs (-before +after):\n%s", diff)
			}
			if diff := cmp.Diff(row.Stages, g.Stages); diff != "" {
				t.Errorf("Graph.Stages (-want +got):\n%s", diff)
			}

			checkNodes(t, *row.Want.Nodes, g)
			checkOrder(t, row.Want, g)
		})
	}
}

func namesOf(g *graph.Graph, idx []int) []string {
	if idx == nil {
		return nil
	}
	out := make([]string, 0, len(idx))
	for _, i := range idx {
		if i < 0 || i >= len(g.Nodes) {
			out = append(out, "<out of range>")

			continue
		}
		out = append(out, g.Nodes[i].Name)
	}

	return out
}

func checkNodes(t *testing.T, want []nodeWant, g *graph.Graph) {
	t.Helper()

	got := make([]nodeWant, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		got = append(got, nodeWant{Name: n.Name, Job: n.Job, Stage: n.Stage, DAG: n.DAG, Needs: namesOf(g, n.Needs)})
		if !slices.IsSorted(n.Needs) {
			t.Errorf("node %q: Needs %v are not ascending", n.Name, n.Needs)
		}
		if len(slices.Compact(slices.Clone(n.Needs))) != len(n.Needs) {
			t.Errorf("node %q: Needs %v hold a duplicate", n.Name, n.Needs)
		}
	}
	if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("Graph.Nodes (-want +got):\n%s", diff)
	}
}

func checkOrder(t *testing.T, want buildWant, g *graph.Graph) {
	t.Helper()

	if want.Cycle != nil {
		if g.Order != nil {
			t.Errorf("Graph.Order = %v on a graph with a cycle, want nil", namesOf(g, g.Order))
		}
		preds := make([][]int, len(g.Nodes))
		for i, n := range g.Nodes {
			preds[i] = n.Needs
		}
		checkCycle(t, preds, g.Cycle)
		gotSet := namesOf(g, g.Cycle)
		slices.Sort(gotSet)
		wantSet := slices.Clone(want.Cycle)
		slices.Sort(wantSet)
		if diff := cmp.Diff(wantSet, gotSet); diff != "" {
			t.Errorf("the nodes on Graph.Cycle %v (-want +got):\n%s", namesOf(g, g.Cycle), diff)
		}

		return
	}

	if g.Cycle != nil {
		t.Errorf("Graph.Cycle = %v on an acyclic graph", namesOf(g, g.Cycle))
	}
	if len(g.Order) != len(g.Nodes) {
		t.Fatalf("Graph.Order holds %d of %d nodes: %v", len(g.Order), len(g.Nodes), namesOf(g, g.Order))
	}
	at := make(map[int]int, len(g.Order))
	for pos, i := range g.Order {
		if _, dup := at[i]; dup {
			t.Fatalf("Graph.Order %v takes a node twice", namesOf(g, g.Order))
		}
		at[i] = pos
	}
	for i, n := range g.Nodes {
		for _, p := range n.Needs {
			if at[p] >= at[i] {
				t.Errorf("Graph.Order puts %q before its predecessor %q: %v", n.Name, g.Nodes[p].Name, namesOf(g, g.Order))
			}
		}
	}
	if want.Order != nil {
		if diff := cmp.Diff(*want.Order, namesOf(g, g.Order), cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("Graph.Order (-want +got):\n%s", diff)
		}
	}
}
