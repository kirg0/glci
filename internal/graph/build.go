package graph

import (
	"slices"

	"github.com/kirg0/glci/internal/model"
)

const (
	stagePre  = ".pre"
	stagePost = ".post"
)

func defaultStages() []string {
	return []string{stagePre, "build", "test", "deploy", stagePost}
}

func ComposeStages(declared []string) []string {
	switch {
	case declared == nil:
		return defaultStages()
	case len(declared) == 0:
		return []string{}
	}

	out := make([]string, 0, len(declared)+2)
	out = append(out, stagePre)
	seen := map[string]bool{stagePre: true, stagePost: true}
	for _, s := range declared {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	return append(out, stagePost)
}

type Graph struct {
	Stages []string
	Nodes  []Node
	Order  []int
	Cycle  []int
}

type Node struct {
	Job   int
	Name  string
	Stage int
	DAG   bool
	Needs []int
}

func Build(stages []string, jobs []model.ResolvedJob) *Graph {
	g := &Graph{Stages: stages}

	stageIndex := make(map[string]int, len(stages))
	for i, s := range stages {
		if _, seen := stageIndex[s]; !seen {
			stageIndex[s] = i
		}
	}

	byName := make(map[string]int, len(jobs))
	for i := range jobs {
		rj := &jobs[i]
		if rj.Job == nil || !rj.Included {
			continue
		}
		stage, known := stageIndex[rj.Stage]
		if !known {
			stage = -1
		}
		if _, dup := byName[rj.Name]; !dup {
			byName[rj.Name] = len(g.Nodes)
		}
		g.Nodes = append(g.Nodes, Node{
			Job:   i,
			Name:  rj.Name,
			Stage: stage,
			DAG:   rj.DAG(),
		})
	}

	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.DAG {
			n.Needs = needEdges(n, g.Nodes, byName, jobs[n.Job].EffectiveNeeds)

			continue
		}
		n.Needs = stageEdges(n, g.Nodes)
	}

	preds := make([][]int, len(g.Nodes))
	for i := range g.Nodes {
		preds[i] = g.Nodes[i].Needs
	}
	if order, done := kahn(g.Nodes, preds); done {
		g.Order = order
	} else {
		g.Cycle = FindCycle(preds)
	}

	return g
}

func needEdges(n *Node, nodes []Node, byName map[string]int, needs []model.Need) []int {
	var out []int
	for _, need := range needs {
		if need.Project != "" || need.Pipeline != "" {
			continue
		}
		t, found := byName[need.Job]
		if !found {
			continue
		}
		if n.Stage >= 0 && nodes[t].Stage > n.Stage {
			continue
		}
		out = append(out, t)
	}
	if out == nil {
		return nil
	}
	slices.Sort(out)

	return slices.Clip(slices.Compact(out))
}

func stageEdges(n *Node, nodes []Node) []int {
	if n.Stage <= 0 {
		return nil
	}
	var out []int
	for t := range nodes {
		if s := nodes[t].Stage; s >= 0 && s < n.Stage {
			out = append(out, t)
		}
	}

	return out
}
