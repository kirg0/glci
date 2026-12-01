package graph

import "slices"

func Reduce(g *Graph) [][]int {
	if g == nil || len(g.Cycle) > 0 {
		return nil
	}

	preds := make([][]int, len(g.Nodes))
	for i := range g.Nodes {
		preds[i] = g.Nodes[i].Needs
	}
	order, done := kahn(g.Nodes, preds)
	if !done {
		return nil
	}

	words := (len(g.Nodes) + 63) / 64
	ancestors := make([][]uint64, len(g.Nodes))
	covered := make([]uint64, words)
	out := make([][]int, len(g.Nodes))
	for _, i := range order {
		anc := make([]uint64, words)
		clear(covered)
		for _, p := range preds[i] {
			anc[p/64] |= 1 << (p % 64)
			for w, bits := range ancestors[p] {
				anc[w] |= bits
				covered[w] |= bits
			}
		}
		ancestors[i] = anc

		var direct []int
		for _, p := range preds[i] {
			if covered[p/64]&(1<<(p%64)) == 0 {
				direct = append(direct, p)
			}
		}
		slices.Sort(direct)
		out[i] = slices.Compact(direct)
	}

	return out
}
