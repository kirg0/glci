package tree

import (
	"cmp"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const (
	linkUp uint8 = 1 << iota
	linkDown
	linkLeft
	linkRight
)

func boxJoints() [16]string {
	return [16]string{
		0:      " ",
		linkUp: "│", linkDown: "│", linkUp | linkDown: "│",
		linkLeft: "─", linkRight: "─", linkLeft | linkRight: "─",
		linkDown | linkRight: "┌", linkDown | linkLeft: "┐",
		linkUp | linkRight: "└", linkUp | linkLeft: "┘",
		linkUp | linkDown | linkRight: "├", linkUp | linkDown | linkLeft: "┤",
		linkLeft | linkRight | linkDown: "┬", linkLeft | linkRight | linkUp: "┴",
		linkUp | linkDown | linkLeft | linkRight: "┼",
	}
}

func letterJoints() [16]string {
	var j [16]string
	for links := range j {
		j[links] = "+"
	}
	j[0] = " "
	j[linkUp], j[linkDown], j[linkUp|linkDown] = "|", "|", "|"
	j[linkLeft], j[linkRight], j[linkLeft|linkRight] = "-", "-", "-"

	return j
}

type track struct {
	target      int
	sources     []int
	x           int
	top, bottom int
}

type graph struct {
	nodes     []row
	col       []int
	sources   [][]int
	consumers [][]int
	line      []int
	lines     int
	chain     []int
	tracks    [][]track
	colStart  []int
	width     int
}

func RenderGraph(r events.PipelineResolved, letters bool) string {
	return RenderGraphColored(r, letters, report.NoColor)
}

func RenderGraphColored(r events.PipelineResolved, letters bool, depth report.ColorDepth) string {
	return drawGraph(r, 0, letters, depth, nil).Text
}

func drawGraph(r events.PipelineResolved, width int, letters bool, depth report.ColorDepth, cursor *Cursor) Diagram {
	d := Diagram{At: -1}
	if !r.Created || len(r.Jobs) == 0 {
		return d
	}
	f := frameFor(letters)
	g := newGraph(r, f)
	g.place()
	g.route()
	g.measure()

	b := brush{depth: depth}
	if cursor != nil {
		d.Jobs = g.jobs()
		if d.At, b = cursor.find(d.Jobs, b); d.At >= 0 {
			d.Left = g.shift(cursor.Left, width, d.Jobs[d.At].Name)
		}
	}
	d.Text = g.draw(f, b, d.Left)

	return d
}

func (g *graph) jobs() []Job {
	jobs := make([]Job, 0, len(g.nodes))
	for i, n := range g.nodes {
		jobs = append(jobs, Job{Name: n.job, Column: g.col[i], Line: g.line[i]})
	}
	slices.SortFunc(jobs, func(a, b Job) int {
		return cmp.Or(cmp.Compare(a.Column, b.Column), cmp.Compare(a.Line, b.Line))
	})

	return jobs
}

func (g *graph) shift(left, width int, job string) int {
	i := slices.IndexFunc(g.nodes, func(n row) bool { return n.job == job })
	from := g.colStart[g.col[i]]
	left = min(left, max(g.width-width, 0))
	left = max(left, from+textWidth(g.nodes[i].text())-width)

	return min(left, from)
}

func newGraph(r events.PipelineResolved, f frame) *graph {
	n := len(r.Jobs)
	g := &graph{
		nodes:     make([]row, n),
		sources:   make([][]int, n),
		consumers: make([][]int, n),
	}
	for i, j := range r.Jobs {
		g.nodes[i] = row{mark: mark(j, f), name: report.EscapeControl(j.Name), job: j.Name}
	}
	needs := jobNeeds(r.Jobs)
	g.col = needColumns(stageColumns(r), needs)
	for dst, srcs := range needs {
		for _, src := range srcs {
			if g.col[src] < g.col[dst] {
				g.sources[dst] = append(g.sources[dst], src)
				g.consumers[src] = append(g.consumers[src], dst)
			}
		}
	}

	return g
}

func jobNeeds(jobs []events.ResolvedJob) [][]int {
	index := make(map[string]int, len(jobs))
	for i, j := range jobs {
		if _, ok := index[j.Name]; !ok {
			index[j.Name] = i
		}
	}
	needs := make([][]int, len(jobs))
	for i, j := range jobs {
		for _, name := range j.Needs {
			src, ok := index[name]
			if ok && src != i && !slices.Contains(needs[i], src) {
				needs[i] = append(needs[i], src)
			}
		}
	}

	return needs
}

func stageColumns(r events.PipelineResolved) []int {
	order := make(map[string]int)
	for _, stage := range r.Stages {
		if _, ok := order[stage]; ok {
			continue
		}
		if slices.ContainsFunc(r.Jobs, func(j events.ResolvedJob) bool { return j.Stage == stage }) {
			order[stage] = len(order)
		}
	}
	cols := make([]int, len(r.Jobs))
	for i, j := range r.Jobs {
		c, ok := order[j.Stage]
		if !ok {
			c = len(order)
			order[j.Stage] = c
		}
		cols[i] = c
	}

	return cols
}

func needColumns(stageCol []int, needs [][]int) []int {
	pending := make([]int, len(needs))
	consumers := make([][]int, len(needs))
	for dst, srcs := range needs {
		pending[dst] = len(srcs)
		for _, src := range srcs {
			consumers[src] = append(consumers[src], dst)
		}
	}
	var queue []int
	for i, p := range pending {
		if p == 0 {
			queue = append(queue, i)
		}
	}
	cols := slices.Clone(stageCol)
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, src := range needs[u] {
			cols[u] = max(cols[u], cols[src]+1)
		}
		for _, dst := range consumers[u] {
			pending[dst]--
			if pending[dst] == 0 {
				queue = append(queue, dst)
			}
		}
	}

	return cols
}

func (g *graph) place() {
	n := len(g.nodes)
	g.line = make([]int, n)
	g.chain = slices.Repeat([]int{-1}, n)
	placed := make([]bool, n)
	type step struct {
		node, next int
		first      bool
	}
	visit := func(root int) {
		stack := []step{{node: root, first: true}}
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.next == len(g.consumers[top.node]) {
				stack = stack[:len(stack)-1]
				continue
			}
			u, c := top.node, g.consumers[top.node][top.next]
			top.next++
			if placed[c] {
				continue
			}
			placed[c] = true
			if top.first && len(g.sources[c]) == 1 {
				g.line[c] = g.line[u]
				g.chain[u] = c
			} else {
				g.line[c] = g.lines
				g.lines++
			}
			top.first = false
			stack = append(stack, step{node: c, first: true})
		}
	}

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(g.col[a], g.col[b]) })
	for _, u := range order {
		if placed[u] {
			continue
		}
		placed[u] = true
		g.line[u] = g.lines
		g.lines++
		visit(u)
	}
}

func (g *graph) chained(t int) bool {
	return len(g.sources[t]) == 1 && g.chain[g.sources[t][0]] == t
}

func (g *graph) route() {
	g.tracks = make([][]track, slices.Max(g.col)+1)
	for t := range g.nodes {
		if g.chained(t) {
			continue
		}
		for _, s := range g.sources[t] {
			gap := g.col[s]
			k := slices.IndexFunc(g.tracks[gap], func(tr track) bool { return tr.target == t })
			if k < 0 {
				g.tracks[gap] = append(g.tracks[gap], track{target: t, top: g.line[t], bottom: g.line[t]})
				k = len(g.tracks[gap]) - 1
			}
			tr := &g.tracks[gap][k]
			tr.sources = append(tr.sources, s)
			tr.top = min(tr.top, g.line[s])
			tr.bottom = max(tr.bottom, g.line[s])
		}
	}
	for _, gap := range g.tracks {
		slices.SortStableFunc(gap, func(a, b track) int {
			return cmp.Or(cmp.Compare(g.line[a.target], g.line[b.target]), cmp.Compare(a.target, b.target))
		})
	}
}

func (g *graph) measure() {
	widths := make([]int, len(g.tracks))
	for i, n := range g.nodes {
		widths[g.col[i]] = max(widths[g.col[i]], textWidth(n.text()))
	}
	g.colStart = make([]int, len(widths))
	x := 0
	for c, w := range widths {
		g.colStart[c] = x
		x += w
		for k := range g.tracks[c] {
			g.tracks[c][k].x = x + 2 + 2*k
		}
		if c < len(widths)-1 {
			x += 4 + 2*len(g.tracks[c])
		}
	}
	g.width = x
}

func (g *graph) draw(f frame, paint brush, left int) string {
	cells := make([][]string, g.lines)
	covered := make([][]bool, g.lines)
	for y := range cells {
		cells[y] = slices.Repeat([]string{" "}, g.width+1)
		covered[y] = make([]bool, g.width+1)
	}
	fill := func(y, from, to int) {
		for x := from; x <= to; x++ {
			covered[y][x] = true
		}
	}

	for i, n := range g.nodes {
		y, x, w := g.line[i], g.colStart[g.col[i]], textWidth(n.text())
		if x < left && left < x+w {
			for k := range w {
				cells[y][x+k] = " "
			}
		} else {
			cells[y][x] = paint.paint(n)
			for k := 1; k < w; k++ {
				cells[y][x+k] = ""
			}
		}
		end := -1
		for _, tr := range g.tracks[g.col[i]] {
			if slices.Contains(tr.sources, i) {
				end = max(end, tr.x)
			}
		}
		if c := g.chain[i]; c >= 0 {
			end = g.colStart[g.col[c]] - 3
			cells[y][end+1] = f.head
		}
		if end >= 0 {
			fill(y, x+w+1, end)
		}
		if !g.chained(i) && len(g.sources[i]) > 0 {
			start := g.width
			for _, gap := range g.tracks {
				for _, tr := range gap {
					if tr.target == i {
						start = min(start, tr.x)
					}
				}
			}
			fill(y, start, x-3)
			cells[y][x-2] = f.head
		}
	}

	for y := range cells {
		for x, on := range covered[y] {
			if on {
				cells[y][x] = f.horizontal
			}
		}
	}
	for _, gap := range g.tracks {
		for _, tr := range gap {
			for y := tr.top; y <= tr.bottom; y++ {
				cells[y][tr.x] = f.joints[g.links(tr, y, covered[y])]
			}
		}
	}

	var b strings.Builder
	for _, line := range cells {
		b.WriteString(strings.TrimRight(strings.Join(line[left:], ""), " "))
		b.WriteString("\n")
	}

	return b.String()
}

func (g *graph) links(tr track, y int, covered []bool) uint8 {
	var links uint8
	if y > tr.top {
		links |= linkUp
	}
	if y < tr.bottom {
		links |= linkDown
	}
	connected := g.line[tr.target] == y ||
		slices.ContainsFunc(tr.sources, func(s int) bool { return g.line[s] == y })
	if connected {
		if covered[tr.x-1] {
			links |= linkLeft
		}
		if covered[tr.x+1] {
			links |= linkRight
		}
	}

	return links
}
