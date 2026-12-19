package graph

import (
	"container/heap"
	"slices"
)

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

// GitLab prints this cycle, so the order is Ruby TSort's: a node needing itself, else its first strongly connected component
func FirstCycle(children [][]int) []int {
	for v, cs := range children {
		if slices.Contains(cs, v) {
			return []int{v}
		}
	}

	const (
		unseen = -1
		closed = -2
	)
	type frame struct {
		node, next, low, base int
	}

	id := make([]int, len(children))
	for i := range id {
		id[i] = unseen
	}
	visited := 0
	var stack []int
	var calls []frame
	enter := func(v int) {
		id[v] = visited
		visited++
		stack = append(stack, v)
		calls = append(calls, frame{node: v, low: id[v], base: len(stack) - 1})
	}

	for root := range children {
		if id[root] != unseen {
			continue
		}
		enter(root)
		for len(calls) > 0 {
			top := &calls[len(calls)-1]
			if top.next < len(children[top.node]) {
				c := children[top.node][top.next]
				top.next++
				switch {
				case c < 0 || c >= len(children) || id[c] == closed:
				case id[c] == unseen:
					enter(c)
				default:
					top.low = min(top.low, id[c])
				}

				continue
			}

			done := *top
			calls = calls[:len(calls)-1]
			if done.low == id[done.node] {
				component := stack[done.base:]
				if len(component) > 1 {
					return slices.Clone(component)
				}
				for _, v := range component {
					id[v] = closed
				}
				stack = stack[:done.base]
			}
			if len(calls) > 0 {
				parent := &calls[len(calls)-1]
				parent.low = min(parent.low, done.low)
			}
		}
	}

	return nil
}
