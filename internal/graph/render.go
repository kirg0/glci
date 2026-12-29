package graph

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

func WriteDOT(w io.Writer, g *Graph) error {
	var b strings.Builder
	b.WriteString("digraph pipeline {\n  rankdir=LR;\n")
	forEachCluster(g, func(stage int, nodes []int) {
		fmt.Fprintf(&b, "  subgraph %s {\n    label=%s;\n", dotString(fmt.Sprintf("cluster_%d", stage)), dotString(g.Stages[stage]))
		for _, i := range nodes {
			fmt.Fprintf(&b, "    n%d [label=%s];\n", i, dotString(g.Nodes[i].Name))
		}
		b.WriteString("  }\n")
	})
	for _, i := range unstaged(g) {
		fmt.Fprintf(&b, "  n%d [label=%s];\n", i, dotString(g.Nodes[i].Name))
	}
	forEachEdge(g, func(from, to int) {
		fmt.Fprintf(&b, "  n%d -> n%d;\n", from, to)
	})
	b.WriteString("}\n")

	_, err := io.WriteString(w, b.String())

	return err
}

func WriteMermaid(w io.Writer, g *Graph) error {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	forEachCluster(g, func(stage int, nodes []int) {
		fmt.Fprintf(&b, "  subgraph s%d[%s]\n", stage, mermaidString(g.Stages[stage]))
		for _, i := range nodes {
			fmt.Fprintf(&b, "    j%d[%s]\n", i, mermaidString(g.Nodes[i].Name))
		}
		b.WriteString("  end\n")
	})
	for _, i := range unstaged(g) {
		fmt.Fprintf(&b, "  j%d[%s]\n", i, mermaidString(g.Nodes[i].Name))
	}
	forEachEdge(g, func(from, to int) {
		fmt.Fprintf(&b, "  j%d --> j%d\n", from, to)
	})

	_, err := io.WriteString(w, b.String())

	return err
}

func WriteASCII(w io.Writer, g *Graph) error {
	var b strings.Builder
	if g == nil || len(g.Nodes) == 0 {
		b.WriteString("(no jobs)\n")
	} else {
		preds := make([][]string, len(g.Nodes))
		forEachEdge(g, func(from, to int) {
			preds[to] = append(preds[to], asciiString(g.Nodes[from].Name))
		})
		list := func(title string, nodes []int) {
			b.WriteString(title + "\n")
			for _, i := range nodes {
				b.WriteString("  " + asciiString(g.Nodes[i].Name))
				if len(preds[i]) > 0 {
					b.WriteString(" <- " + strings.Join(preds[i], ", "))
				}
				b.WriteString("\n")
			}
		}
		forEachCluster(g, func(stage int, nodes []int) {
			list(asciiString(g.Stages[stage]), nodes)
		})
		if nodes := unstaged(g); len(nodes) > 0 {
			list("(no stage)", nodes)
		}
	}

	_, err := io.WriteString(w, b.String())

	return err
}

func forEachCluster(g *Graph, visit func(stage int, nodes []int)) {
	if g == nil {
		return
	}
	members := make([][]int, len(g.Stages))
	for i, n := range g.Nodes {
		if n.Stage >= 0 && n.Stage < len(g.Stages) {
			members[n.Stage] = append(members[n.Stage], i)
		}
	}
	for stage, nodes := range members {
		if len(nodes) > 0 {
			visit(stage, nodes)
		}
	}
}

func unstaged(g *Graph) []int {
	if g == nil {
		return nil
	}
	var out []int
	for i, n := range g.Nodes {
		if n.Stage < 0 || n.Stage >= len(g.Stages) {
			out = append(out, i)
		}
	}

	return out
}

func forEachEdge(g *Graph, visit func(from, to int)) {
	if g != nil && len(g.Cycle) > 0 {
		for to, n := range g.Nodes {
			for _, from := range n.Needs {
				visit(from, to)
			}
		}

		return
	}
	for to, preds := range Reduce(g) {
		for _, from := range preds {
			visit(from, to)
		}
	}
}

func dotString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(printable(s)) + `"`
}

func mermaidString(s string) string {
	return `"` + strings.NewReplacer(`"`, "#quot;", "#", "#35;").Replace(printable(s)) + `"`
}

func printable(s string) string {
	if strings.HasPrefix(s, `"`) || unprintable(s) {
		return strconv.Quote(s)
	}

	return s
}

func unprintable(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return !strconv.IsPrint(r) })
}

func asciiString(s string) string {
	bare := s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, `",`) && !strings.Contains(s, "<-") && !unprintable(s)
	if bare {
		return s
	}

	return strconv.Quote(s)
}
