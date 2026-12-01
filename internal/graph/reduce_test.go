package graph_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
)

type reduceNode struct {
	name  string
	stage int
	dag   bool
	needs []int
}

func literalGraph(stages []string, nodes []reduceNode) *graph.Graph {
	g := &graph.Graph{Stages: stages}
	preds := make([][]int, 0, len(nodes))
	for i, n := range nodes {
		g.Nodes = append(g.Nodes, graph.Node{Job: i, Name: n.name, Stage: n.stage, DAG: n.dag, Needs: n.needs})
		preds = append(preds, n.needs)
	}
	g.Cycle = graph.FindCycle(preds)

	return g
}

func TestReduce(t *testing.T) {
	t.Parallel()

	stages := []string{"build", "test", "deploy"}
	for _, tc := range []struct {
		name  string
		why   string
		graph *graph.Graph
		want  [][]int
	}{
		{
			name: "chain_drops_the_shortcut",
			why:  "a->b->c with an explicit a->c: c reaches a through b, so the edge a->c goes",
			graph: literalGraph(stages, []reduceNode{
				{name: "a", stage: 0, dag: true, needs: []int{}},
				{name: "b", stage: 1, dag: true, needs: []int{0}},
				{name: "c", stage: 2, dag: true, needs: []int{0, 1}},
			}),
			want: [][]int{{}, {0}, {1}},
		},
		{
			name: "diamond_keeps_both_sides",
			why:  "a->b, a->c, b->d, c->d and d->a explicit: neither side covers the other, the shortcut d->a goes",
			graph: literalGraph(stages, []reduceNode{
				{name: "a", stage: 0, dag: true, needs: []int{}},
				{name: "b", stage: 1, dag: true, needs: []int{0}},
				{name: "c", stage: 1, dag: true, needs: []int{0}},
				{name: "d", stage: 2, dag: true, needs: []int{0, 1, 2}},
			}),
			want: [][]int{{}, {0}, {0}, {1, 2}},
		},
		{
			name: "stage_mode_two_by_two",
			why:  "non-DAG nodes carry every earlier stage; the reduction leaves the complete bipartite graph between neighbouring stages and nothing across a stage",
			graph: literalGraph(stages, []reduceNode{
				{name: "a", stage: 0},
				{name: "b", stage: 0},
				{name: "c", stage: 1, needs: []int{0, 1}},
				{name: "d", stage: 1, needs: []int{0, 1}},
				{name: "e", stage: 2, needs: []int{0, 1, 2, 3}},
				{name: "f", stage: 2, needs: []int{0, 1, 2, 3}},
			}),
			want: [][]int{{}, {}, {0, 1}, {0, 1}, {2, 3}, {2, 3}},
		},
		{
			name: "empty_needs_is_isolated",
			why:  "needs: [] is a DAG node with no predecessor, and the stage node after it still waits for it",
			graph: literalGraph(stages, []reduceNode{
				{name: "a", stage: 0},
				{name: "t", stage: 1, dag: true, needs: []int{}},
				{name: "d", stage: 2, needs: []int{0, 1}},
			}),
			want: [][]int{{}, {}, {0, 1}},
		},
		{
			name: "unstaged_node",
			why:  "a node of stage -1 is a barrier in neither direction; its own needs are reduced like any other",
			graph: literalGraph(stages, []reduceNode{
				{name: "a", stage: 0},
				{name: "b", stage: 1, needs: []int{0}},
				{name: "x", stage: -1, dag: true, needs: []int{0, 1}},
			}),
			want: [][]int{{}, {0}, {1}},
		},
		{
			name:  "no_nodes",
			why:   "a graph without jobs has no edges, and is not nil",
			graph: literalGraph(stages, nil),
			want:  [][]int{},
		},
		{
			name: "cycle",
			why:  "a cycle has no transitive reduction to draw",
			graph: literalGraph(stages, []reduceNode{
				{name: "a", stage: 0, dag: true, needs: []int{1}},
				{name: "b", stage: 0, dag: true, needs: []int{0}},
			}),
			want: nil,
		},
		{name: "nil", why: "no graph, no edges", graph: nil, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var before []graph.Node
			if tc.graph != nil {
				before = cloneNodes(tc.graph.Nodes)
			}

			got := graph.Reduce(tc.graph)
			if (got == nil) != (tc.want == nil) {
				t.Fatalf("Reduce = %v, want %v\nthe row is for: %s", got, tc.want, tc.why)
			}
			if diff := cmp.Diff(tc.want, normaliseEmpty(got)); diff != "" {
				t.Errorf("Reduce (-want +got):\n%s\nthe row is for: %s", diff, tc.why)
			}
			if tc.graph != nil {
				if diff := cmp.Diff(before, tc.graph.Nodes); diff != "" {
					t.Errorf("Reduce wrote to the graph (-before +after):\n%s", diff)
				}
			}
			if diff := cmp.Diff(got, graph.Reduce(tc.graph)); diff != "" {
				t.Errorf("two reductions of the same graph differ (-first +second):\n%s", diff)
			}
		})
	}
}

func TestReduceOfABuiltStageGraph(t *testing.T) {
	t.Parallel()

	stages := []string{".pre", "build", "test", "deploy", ".post"}
	var jobs []model.ResolvedJob
	for _, j := range []struct{ name, stage string }{
		{"a", "build"}, {"b", "build"}, {"c", "test"}, {"d", "test"}, {"e", "deploy"}, {"f", "deploy"},
	} {
		jobs = append(jobs, model.ResolvedJob{
			Job:           &model.Job{Name: j.name, Stage: j.stage},
			Name:          j.name,
			Included:      true,
			EffectiveWhen: model.WhenOnSuccess,
		})
	}

	g := graph.Build(stages, jobs)
	got := map[string][]string{}
	for i, preds := range graph.Reduce(g) {
		got[g.Nodes[i].Name] = namesOf(g, preds)
	}
	want := map[string][]string{
		"a": nil, "b": nil,
		"c": {"a", "b"}, "d": {"a", "b"},
		"e": {"c", "d"}, "f": {"c", "d"},
	}
	if diff := cmp.Diff(want, normaliseNames(got)); diff != "" {
		t.Errorf("reduced predecessors of graph.Build over three stages of two jobs (-want +got):\n%s", diff)
	}
}

func cloneNodes(nodes []graph.Node) []graph.Node {
	if nodes == nil {
		return nil
	}
	out := make([]graph.Node, 0, len(nodes))
	for _, n := range nodes {
		c := n
		if n.Needs != nil {
			c.Needs = append([]int{}, n.Needs...)
		}
		out = append(out, c)
	}

	return out
}

func normaliseEmpty(rows [][]int) [][]int {
	if rows == nil {
		return nil
	}
	out := make([][]int, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			r = []int{}
		}
		out = append(out, r)
	}

	return out
}

func normaliseNames(m map[string][]string) map[string][]string {
	out := make(map[string][]string, len(m))
	for k, v := range m {
		if len(v) == 0 {
			v = nil
		}
		out[k] = v
	}

	return out
}
