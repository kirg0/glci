package graph_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/graph"
)

func TestFirstCycle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		children [][]int
		want     []int
		why      string
	}{
		{
			name:     "three jobs in a ring are listed in the order of the stack",
			children: [][]int{{2}, {0}, {1}},
			want:     []int{0, 2, 1},
			why:      `testdata/needs/oracle/extra/t94_cycle_three_jobs: a needs c, b needs a, c needs b; the instance says ["a", "c", "b"]`,
		},
		{
			name:     "four jobs in a ring are listed in the order of the stack",
			children: [][]int{{3}, {0}, {1}, {2}},
			want:     []int{0, 3, 2, 1},
			why:      `testdata/needs/oracle/extra/t94_cycle_four_jobs: the instance says ["a", "d", "c", "b"]`,
		},
		{
			name:     "two jobs needing each other",
			children: [][]int{{1}, {0}},
			want:     []int{0, 1},
			why:      `testdata/needs/oracle/extra/t94_cycle_two_jobs: the instance says ["a", "b"]`,
		},
		{
			name:     "a job needing itself is a component of its own",
			children: [][]int{{0}},
			want:     []int{0},
			why:      "testdata/needs/oracle/extra/t94_cycle_self: the server checks the self need before it sorts",
		},
		{
			name:     "a self need wins over an earlier two-cycle",
			children: [][]int{{1}, {0}, {2}},
			want:     []int{2},
			why:      "dag.rb raises self-dependency before TSort runs",
		},
		{
			name:     "the first of two self needs wins",
			children: [][]int{{1}, {1}, {2}},
			want:     []int{1},
			why:      "the self need is looked for in the order of the jobs",
		},
		{
			name:     "an inner component is complete before the outer one",
			children: [][]int{{1}, {0, 2}, {3}, {2}},
			want:     []int{2, 3},
			why:      "Tarjan emits a component when its root is done: c and d close while a and b are still open",
		},
		{
			name:     "a component holding two cycles lists every member in the order of the stack",
			children: [][]int{{1, 2}, {0}, {0}},
			want:     []int{0, 1, 2},
			why:      "a needs b and c, b and c need a: one component, a, b, c",
		},
		{
			name:     "children are visited in the order of the needs",
			children: [][]int{{2, 1}, {0}, {0}},
			want:     []int{0, 2, 1},
			why:      "the stack holds the nodes in the order they were first reached",
		},
		{
			name:     "roots are tried in the order of the jobs",
			children: [][]int{{}, {2}, {1}, {4}, {3}},
			want:     []int{1, 2},
			why:      "the first job with a component decides, not the last",
		},
		{
			name:     "a job outside the cycle is not part of it",
			children: [][]int{{1}, {2}, {1}},
			want:     []int{1, 2},
			why:      "a reaches the cycle b, c and is no member of it",
		},
		{
			name:     "no cycle",
			children: [][]int{{1}, {2}, {3}, {}},
			want:     nil,
			why:      "a chain",
		},
		{
			name:     "a diamond is no cycle",
			children: [][]int{{1, 2}, {3}, {3}, {}},
			want:     nil,
			why:      "two paths to one job",
		},
		{
			name:     "no jobs",
			children: nil,
			want:     nil,
			why:      "nothing to walk",
		},
		{
			name:     "children outside the list are skipped",
			children: [][]int{{7, -1, 1}, {0, 9}},
			want:     []int{0, 1},
			why:      "an index with no node is not an edge",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			before := make([][]int, len(tc.children))
			for i, c := range tc.children {
				before[i] = slices.Clone(c)
			}

			got := graph.FirstCycle(tc.children)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("FirstCycle (-want +got): %s\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(before, tc.children, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("FirstCycle changed its input (-before +after):\n%s", diff)
			}
			if again := graph.FirstCycle(tc.children); cmp.Diff(got, again) != "" {
				t.Errorf("a second call says %v, the first said %v", again, got)
			}
		})
	}
}
