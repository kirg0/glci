package graph

import "container/heap"

func kahn(nodes []Node, preds [][]int) ([]int, bool) {
	indegree := make([]int, len(nodes))
	succ := make([][]int, len(nodes))
	for i, ps := range preds {
		indegree[i] = len(ps)
		for _, p := range ps {
			succ[p] = append(succ[p], i)
		}
	}

	ready := &readyQueue{nodes: nodes}
	for i := range nodes {
		if indegree[i] == 0 {
			heap.Push(ready, i)
		}
	}

	order := make([]int, 0, len(nodes))
	for ready.Len() > 0 {
		i, _ := heap.Pop(ready).(int)
		order = append(order, i)
		for _, s := range succ[i] {
			indegree[s]--
			if indegree[s] == 0 {
				heap.Push(ready, s)
			}
		}
	}

	return order, len(order) == len(nodes)
}

type readyQueue struct {
	nodes []Node
	items []int
}

func (q *readyQueue) Len() int { return len(q.items) }

func (q *readyQueue) Less(a, b int) bool {
	x, y := q.items[a], q.items[b]
	if sx, sy := q.nodes[x].Stage, q.nodes[y].Stage; sx != sy {
		return sx < sy
	}

	return x < y
}

func (q *readyQueue) Swap(a, b int) { q.items[a], q.items[b] = q.items[b], q.items[a] }

func (q *readyQueue) Push(x any) {
	if i, ok := x.(int); ok {
		q.items = append(q.items, i)
	}
}

func (q *readyQueue) Pop() any {
	last := q.items[len(q.items)-1]
	q.items = q.items[:len(q.items)-1]

	return last
}

const (
	unvisited = iota
	onPath
	finished
)

// Own stack, not recursion: needs chains come from untrusted YAML, SPEC §24
func FindCycle(preds [][]int) []int {
	type frame struct {
		node int
		next int
	}

	colour := make([]uint8, len(preds))
	var stack []frame
	for root := range preds {
		if colour[root] != unvisited {
			continue
		}
		colour[root] = onPath
		stack = append(stack[:0], frame{node: root})
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.next >= len(preds[top.node]) {
				colour[top.node] = finished
				stack = stack[:len(stack)-1]

				continue
			}
			p := preds[top.node][top.next]
			top.next++
			if p < 0 || p >= len(preds) {
				continue
			}
			switch colour[p] {
			case onPath:
				k := len(stack) - 1
				for stack[k].node != p {
					k--
				}
				cycle := make([]int, 0, len(stack)-k)
				for _, f := range stack[k:] {
					cycle = append(cycle, f.node)
				}

				return cycle
			case unvisited:
				colour[p] = onPath
				stack = append(stack, frame{node: p})
			}
		}
	}

	return nil
}
