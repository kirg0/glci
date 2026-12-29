package graph_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/graph"
)

var update = flag.Bool("update", false, "rewrite the goldens of testdata/graph/render from this run")

const (
	renderDir    = "../../testdata/graph/render"
	renderCases  = renderDir + "/cases.json"
	renderReadme = renderDir + "/README.md"
)

type renderForm struct {
	name  string
	ext   string
	write func(io.Writer, *graph.Graph) error
	read  func(t *testing.T, out string) parsedGraph
}

func renderForms() []renderForm {
	return []renderForm{
		{name: "dot", ext: ".dot", write: graph.WriteDOT, read: readDOT},
		{name: "mermaid", ext: ".mmd", write: graph.WriteMermaid, read: readMermaid},
		{name: "ascii", ext: ".txt", write: graph.WriteASCII},
	}
}

type renderCase struct {
	Name   string       `json:"name"`
	Why    string       `json:"why"`
	Nil    bool         `json:"nil"`
	Stages []string     `json:"stages"`
	Nodes  []renderNode `json:"nodes"`
}

type renderNode struct {
	Name  string `json:"name"`
	Stage int    `json:"stage"`
	DAG   bool   `json:"dag"`
	Needs []int  `json:"needs"`
}

func (c renderCase) graph() *graph.Graph {
	if c.Nil {
		return nil
	}
	nodes := make([]reduceNode, 0, len(c.Nodes))
	for _, n := range c.Nodes {
		nodes = append(nodes, reduceNode{name: n.Name, stage: n.Stage, dag: n.DAG, needs: slices.Clone(n.Needs)})
	}

	return literalGraph(slices.Clone(c.Stages), nodes)
}

func loadRenderCases(t *testing.T) []renderCase {
	t.Helper()

	raw, err := os.ReadFile(filepath.FromSlash(renderCases))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var rows []renderCase
	if err := dec.Decode(&rows); err != nil {
		t.Fatalf("decode %s: %v", renderCases, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		t.Fatalf("%s holds data after the table", renderCases)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", renderCases)
	}

	seen := map[string]bool{}
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "":
			t.Fatalf("row %d lacks a name or a why", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; the golden is addressed by name", i+1, row.Name)
		case row.Nil && (row.Stages != nil || row.Nodes != nil):
			t.Fatalf("row %s is the nil graph and states stages or nodes", row.Name)
		case !row.Nil && (row.Stages == nil || row.Nodes == nil):
			t.Fatalf("row %s states no stages or no nodes ([] for none)", row.Name)
		}
		seen[row.Name] = true
		for j, n := range row.Nodes {
			if n.Stage < -1 || n.Stage >= len(row.Stages) {
				t.Fatalf("row %s node %d: stage %d is outside the %d stages; Build gives an index or -1", row.Name, j, n.Stage, len(row.Stages))
			}
			for _, p := range n.Needs {
				if p < 0 || p >= len(row.Nodes) || p == j {
					t.Fatalf("row %s node %d: need %d is no other node", row.Name, j, p)
				}
			}
		}
		if g := row.graph(); g != nil && g.Cycle != nil {
			t.Fatalf("row %s holds a cycle; a graph with a cycle is never printed", row.Name)
		}
	}

	return rows
}

func render(t *testing.T, form renderForm, g *graph.Graph) string {
	t.Helper()

	var b strings.Builder
	if err := form.write(&b, g); err != nil {
		t.Fatalf("%s: %v", form.name, err)
	}

	return b.String()
}

func TestRenderMatchesTheGolden(t *testing.T) {
	t.Parallel()

	for _, row := range loadRenderCases(t) {
		for _, form := range renderForms() {
			t.Run(row.Name+"/"+form.name, func(t *testing.T) {
				t.Parallel()

				first := render(t, form, row.graph())
				second := render(t, form, row.graph())
				if diff := cmp.Diff(first, second); diff != "" {
					t.Errorf("two renders of the same graph differ (-first +second):\n%s", diff)
				}

				golden := filepath.Join(filepath.FromSlash(renderDir), row.Name+form.ext)
				if *update {
					if err := os.WriteFile(golden, []byte(first), 0o644); err != nil {
						t.Fatalf("writing the golden: %v", err)
					}

					return
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("reading the golden: %v; it is written by `go test ./internal/graph -run TestRenderMatchesTheGolden -update`", err)
				}
				if diff := cmp.Diff(string(want), first); diff != "" {
					t.Errorf("render (-golden +got):\n%s\nthe row is for: %s", diff, row.Why)
				}
			})
		}
	}
}

type parsedCluster struct {
	Stage int
	Label string
	Nodes []int
}

type parsedGraph struct {
	Clusters []parsedCluster
	Unstaged []int
	Labels   map[int]string
	Edges    [][2]int
}

func expectedGraph(g *graph.Graph) parsedGraph {
	want := parsedGraph{Labels: map[int]string{}}
	if g == nil {
		return want
	}
	for s, label := range g.Stages {
		c := parsedCluster{Stage: s, Label: label}
		for i, n := range g.Nodes {
			if n.Stage == s {
				c.Nodes = append(c.Nodes, i)
			}
		}
		if c.Nodes != nil {
			want.Clusters = append(want.Clusters, c)
		}
	}
	for i, n := range g.Nodes {
		want.Labels[i] = n.Name
		if n.Stage == -1 {
			want.Unstaged = append(want.Unstaged, i)
		}
	}
	for to, preds := range graph.Reduce(g) {
		for _, from := range preds {
			want.Edges = append(want.Edges, [2]int{from, to})
		}
	}

	return want
}

func TestRenderKeepsTheGraph(t *testing.T) {
	t.Parallel()

	for _, row := range loadRenderCases(t) {
		for _, form := range renderForms() {
			if form.read == nil {
				continue
			}
			t.Run(row.Name+"/"+form.name, func(t *testing.T) {
				t.Parallel()

				out := render(t, form, row.graph())
				checkRenderText(t, out)
				got := form.read(t, out)
				if diff := cmp.Diff(quotedLabels(expectedGraph(row.graph())), got); diff != "" {
					t.Errorf("the graph read back from the render (-input +render):\n%s\nthe row is for: %s\nrender:\n%s", diff, row.Why, out)
				}
				for k := 1; k < len(got.Edges); k++ {
					a, b := got.Edges[k-1], got.Edges[k]
					if a[1] > b[1] || (a[1] == b[1] && a[0] >= b[0]) {
						t.Errorf("edge %v comes before %v; edges are sorted by target, then source", a, b)
					}
				}
			})
		}
	}
}

// ADR-0462 D1
func shownLabel(name string) string {
	if strings.HasPrefix(name, `"`) || strings.ContainsFunc(name, func(r rune) bool { return !strconv.IsPrint(r) }) {
		return strconv.Quote(name)
	}

	return name
}

func quotedLabels(g parsedGraph) parsedGraph {
	for i := range g.Clusters {
		g.Clusters[i].Label = shownLabel(g.Clusters[i].Label)
	}
	for i, name := range g.Labels {
		g.Labels[i] = shownLabel(name)
	}

	return g
}

func checkRenderText(t *testing.T, out string) {
	t.Helper()

	switch {
	case !strings.HasSuffix(out, "\n") || strings.HasSuffix(out, "\n\n"):
		t.Errorf("render must end with exactly one line break: %q", out[max(0, len(out)-8):])
	case strings.ContainsAny(out, "\r\t"):
		t.Errorf("render holds a carriage return or a tab; lines are LF, indents two spaces: %q", out)
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if strings.TrimRight(line, " ") != line {
			t.Errorf("line %q ends in padding", line)
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent%2 != 0 {
			t.Errorf("line %q is indented by %d spaces, not a multiple of two", line, indent)
		}
	}
}

var (
	dotOpen        = regexp.MustCompile(`^  subgraph "cluster_([0-9]+)" \{$`)
	dotLabel       = regexp.MustCompile(`^    label=(".*");$`)
	dotInnerNode   = regexp.MustCompile(`^    n([0-9]+) \[label=(".*")\];$`)
	dotOuterNode   = regexp.MustCompile(`^  n([0-9]+) \[label=(".*")\];$`)
	dotEdge        = regexp.MustCompile(`^  n([0-9]+) -> n([0-9]+);$`)
	mmdOpen        = regexp.MustCompile(`^  subgraph s([0-9]+)\[(".*")\]$`)
	mmdInnerNode   = regexp.MustCompile(`^    j([0-9]+)\[(".*")\]$`)
	mmdOuterNode   = regexp.MustCompile(`^  j([0-9]+)\[(".*")\]$`)
	mmdEdge        = regexp.MustCompile(`^  j([0-9]+) --> j([0-9]+)$`)
	renderSections = []string{"clusters", "unstaged nodes", "edges"}
)

var mermaidEntities = regexp.MustCompile(`#35;|#quot;`)

type graphReader struct {
	t       *testing.T
	got     parsedGraph
	section int
	open    *parsedCluster
}

func (r *graphReader) enter(section int, line string) {
	if section < r.section {
		r.t.Errorf("line %q: %s come after %s", line, renderSections[section], renderSections[r.section])
	}
	r.section = section
}

func (r *graphReader) node(id, label, line string, decode func(string) (string, bool)) int {
	i := atoi(r.t, id)
	text, ok := decode(label)
	if !ok {
		r.t.Errorf("line %q: label %s is not a well-formed string", line, label)
	}
	if _, dup := r.got.Labels[i]; dup {
		r.t.Errorf("line %q declares node %d a second time", line, i)
	}
	r.got.Labels[i] = text

	return i
}

func readDOT(t *testing.T, out string) parsedGraph {
	t.Helper()

	r := &graphReader{t: t, got: parsedGraph{Labels: map[int]string{}}}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) < 3 || lines[0] != "digraph pipeline {" || lines[1] != "  rankdir=LR;" || lines[len(lines)-1] != "}" {
		t.Fatalf("DOT does not open with `digraph pipeline {` and `rankdir=LR;` and close with `}`:\n%s", out)
	}
	for _, line := range lines[2 : len(lines)-1] {
		if r.open != nil {
			if m := dotLabel.FindStringSubmatch(line); m != nil && r.open.Label == "" && r.open.Nodes == nil {
				label, ok := decodeDOT(m[1])
				if !ok {
					t.Errorf("line %q: label %s is not a well-formed string", line, m[1])
				}
				r.open.Label = label

				continue
			}
			if m := dotInnerNode.FindStringSubmatch(line); m != nil {
				r.open.Nodes = append(r.open.Nodes, r.node(m[1], m[2], line, decodeDOT))

				continue
			}
			if line == "  }" {
				r.got.Clusters = append(r.got.Clusters, *r.open)
				r.open = nil

				continue
			}
			t.Fatalf("line %q inside a cluster is neither its label, a node, nor its end", line)
		}
		switch m1, m2, m3 := dotOpen.FindStringSubmatch(line), dotOuterNode.FindStringSubmatch(line), dotEdge.FindStringSubmatch(line); {
		case m1 != nil:
			r.enter(0, line)
			r.open = &parsedCluster{Stage: atoi(t, m1[1])}
		case m2 != nil:
			r.enter(1, line)
			r.got.Unstaged = append(r.got.Unstaged, r.node(m2[1], m2[2], line, decodeDOT))
		case m3 != nil:
			r.enter(2, line)
			r.got.Edges = append(r.got.Edges, [2]int{atoi(t, m3[1]), atoi(t, m3[2])})
		default:
			t.Fatalf("line %q is no cluster, node or edge of the DOT form", line)
		}
	}
	if r.open != nil {
		t.Fatalf("cluster_%d is never closed", r.open.Stage)
	}

	return r.got
}

func readMermaid(t *testing.T, out string) parsedGraph {
	t.Helper()

	r := &graphReader{t: t, got: parsedGraph{Labels: map[int]string{}}}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if lines[0] != "flowchart LR" {
		t.Fatalf("Mermaid does not open with `flowchart LR`:\n%s", out)
	}
	for _, line := range lines[1:] {
		if r.open != nil {
			if m := mmdInnerNode.FindStringSubmatch(line); m != nil {
				r.open.Nodes = append(r.open.Nodes, r.node(m[1], m[2], line, decodeMermaid))

				continue
			}
			if line == "  end" {
				r.got.Clusters = append(r.got.Clusters, *r.open)
				r.open = nil

				continue
			}
			t.Fatalf("line %q inside a subgraph is neither a node nor its end", line)
		}
		switch m1, m2, m3 := mmdOpen.FindStringSubmatch(line), mmdOuterNode.FindStringSubmatch(line), mmdEdge.FindStringSubmatch(line); {
		case m1 != nil:
			r.enter(0, line)
			label, ok := decodeMermaid(m1[2])
			if !ok {
				t.Errorf("line %q: label %s is not a well-formed string", line, m1[2])
			}
			r.open = &parsedCluster{Stage: atoi(t, m1[1]), Label: label}
		case m2 != nil:
			r.enter(1, line)
			r.got.Unstaged = append(r.got.Unstaged, r.node(m2[1], m2[2], line, decodeMermaid))
		case m3 != nil:
			r.enter(2, line)
			r.got.Edges = append(r.got.Edges, [2]int{atoi(t, m3[1]), atoi(t, m3[2])})
		default:
			t.Fatalf("line %q is no subgraph, node or edge of the Mermaid form", line)
		}
	}
	if r.open != nil {
		t.Fatalf("subgraph s%d is never closed", r.open.Stage)
	}

	return r.got
}

func decodeDOT(quoted string) (string, bool) {
	body, ok := strings.CutPrefix(quoted, `"`)
	if !ok {
		return "", false
	}
	body, ok = strings.CutSuffix(body, `"`)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '"':
			return "", false
		case '\\':
			if i+1 == len(body) || (body[i+1] != '\\' && body[i+1] != '"') {
				return "", false
			}
			i++
			b.WriteByte(body[i])
		default:
			b.WriteByte(body[i])
		}
	}

	return b.String(), true
}

func decodeMermaid(quoted string) (string, bool) {
	body, ok := strings.CutPrefix(quoted, `"`)
	if !ok {
		return "", false
	}
	body, ok = strings.CutSuffix(body, `"`)
	if !ok || strings.Contains(body, `"`) || strings.Contains(mermaidEntities.ReplaceAllString(body, ""), "#") {
		return "", false
	}

	return strings.NewReplacer("#35;", "#", "#quot;", `"`).Replace(body), true
}

func atoi(t *testing.T, s string) int {
	t.Helper()

	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("%q is not a number: %v", s, err)
	}

	return n
}

func TestRenderOfNoGraphIsTheEmptyGraph(t *testing.T) {
	t.Parallel()

	for _, form := range renderForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			empty := render(t, form, nil)
			for name, g := range map[string]*graph.Graph{
				"zero graph":        {},
				"stages, no nodes":  {Stages: []string{".pre", "build", ".post"}},
				"default, no nodes": {Stages: graph.ComposeStages(nil)},
			} {
				if diff := cmp.Diff(empty, render(t, form, g)); diff != "" {
					t.Errorf("render of %s against render of nil (-nil +%s):\n%s", name, name, diff)
				}
			}
			if form.read == nil {
				return
			}
			if got := form.read(t, empty); len(got.Clusters)+len(got.Unstaged)+len(got.Edges)+len(got.Labels) != 0 {
				t.Errorf("render of nil holds a cluster, a node or an edge: %+v\n%s", got, empty)
			}
		})
	}
}

func TestRenderedLabelsArePrintableAndDistinct(t *testing.T) {
	t.Parallel()

	pieces := []string{`"`, `\`, "#", "quot;", "35;", "x1b", "\x1b", "\n", "\r", "\t", "\u202e", " ", "a"}
	names := []string{""}
	for range 3 {
		for _, head := range slices.Clone(names) {
			for _, p := range pieces {
				names = append(names, head+p)
			}
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)

	for _, form := range renderForms() {
		if form.read == nil {
			continue
		}
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			for _, place := range []string{"job", "stage"} {
				seen := map[string]string{}
				var lines int
				for _, name := range names {
					g := literalGraph([]string{"build"}, []reduceNode{{name: name, stage: 0}})
					if place == "stage" {
						g = literalGraph([]string{name}, []reduceNode{{name: "a", stage: 0}})
					}
					out := render(t, form, g)
					if i := strings.IndexFunc(out, func(r rune) bool { return r != '\n' && !strconv.IsPrint(r) }); i >= 0 {
						t.Fatalf("%s name %q leaves an unprintable rune at byte %d of %q", place, name, i, out)
					}
					if n := strings.Count(out, "\n"); lines == 0 {
						lines = n
					} else if n != lines {
						t.Fatalf("%s name %q renders in %d lines, the others in %d: %q", place, name, n, lines, out)
					}
					if other, dup := seen[out]; dup {
						t.Fatalf("%s names %q and %q render alike: %q", place, other, name, out)
					}
					seen[out] = name
				}
			}
		})
	}
}

type failingWriter struct{}

var errWriterClosed = errors.New("writer closed")

func (failingWriter) Write([]byte) (int, error) { return 0, errWriterClosed }

func TestRenderReportsAFailedWrite(t *testing.T) {
	t.Parallel()

	g := literalGraph([]string{"build"}, []reduceNode{{name: "a", stage: 0}})
	for _, form := range renderForms() {
		if err := form.write(failingWriter{}, g); !errors.Is(err, errWriterClosed) {
			t.Errorf("%s over a writer that fails = %v, want the writer's error", form.name, err)
		}
	}
}

func TestEveryRenderCaseIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table, files []string
	for _, row := range loadRenderCases(t) {
		table = append(table, row.Name)
		for _, form := range renderForms() {
			files = append(files, row.Name+form.ext)
		}
	}
	slices.Sort(table)
	slices.Sort(files)

	entries, err := os.ReadDir(filepath.FromSlash(renderDir))
	if err != nil {
		t.Fatalf("reading %s: %v", renderDir, err)
	}
	var disk []string
	for _, e := range entries {
		if e.Name() == "cases.json" || e.Name() == "README.md" {
			continue
		}
		disk = append(disk, e.Name())
	}
	slices.Sort(disk)

	src, err := os.ReadFile(filepath.FromSlash(renderReadme))
	if err != nil {
		t.Fatalf("reading %s: %v", renderReadme, err)
	}
	listed := regexp.MustCompile("^\\| `([a-z0-9_]+)` \\|")
	var readme []string
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := listed.FindStringSubmatch(line); m != nil {
			readme = append(readme, m[1])
		}
	}
	slices.Sort(readme)

	if diff := cmp.Diff(files, disk); diff != "" {
		t.Errorf("goldens the table asks for against %s (-table +disk):\n%s", renderDir, diff)
	}
	if diff := cmp.Diff(table, readme); diff != "" {
		t.Errorf("rows of %s against the rows of %s (-table +readme):\n%s", renderCases, renderReadme, diff)
	}
	fmt.Printf("graph render: %d cases, %d goldens, %d README rows\n", len(table), len(disk), len(readme))
}
