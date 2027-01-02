package tui

import (
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

type openJobMsg struct{ name string }

type treeScreen struct {
	sections sections
	job      string
	skipped  []string
	hidden   []string
	end      runEnd
	graph    bool
	letters  bool
	depth    report.ColorDepth
	width    int
	height   int
	offset   int
	left     int
	follow   bool

	up, down, prev, next, details, view key.Binding

	theme theme
}

func newTreeScreen(graph bool, style report.Style, depth report.ColorDepth) treeScreen {
	return treeScreen{
		graph:   graph,
		letters: style == report.Letters,
		depth:   depth,
		follow:  true,
		up:      bind("up", chordUp),
		down:    bind("down", chordDown),
		prev:    bind("previous column", chordLeft),
		next:    bind("next column", chordRight),
		details: bind("job details", chordEnter),
		view:    bind("toggle view", chordView),
		theme:   newTheme(),
	}
}

func (treeScreen) Title() string { return "Tree" }

func (t treeScreen) Keys() []key.Binding {
	prev, next, details := t.prev, t.next, t.details
	p := t.sections.current()
	jobs := p != nil && p.pipeline.Created && len(p.pipeline.Jobs) > 0
	prev.SetEnabled(jobs)
	next.SetEnabled(jobs)
	details.SetEnabled(jobs)

	return []key.Binding{t.up, t.down, details, t.view, prev, next}
}

func (t treeScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		was := t.graphShown(t.width)
		t.width, t.height = msg.Width, bodyHeight(msg.Height)
		if t.graphShown(t.width) != was {
			t.rewind()
		}
		t.settle()
	case eventMsg:
		t.event(msg.Event)
	case rerunMsg:
		t.sections, t.skipped, t.hidden, t.end = sections{}, nil, nil, runOpen
		t.rewind()
	case streamDoneMsg:
		t.end = t.end.closed()
	case profileSelectedMsg:
		if t.sections.choose(msg) {
			t.rewind()
		}
	case tea.KeyPressMsg:
		return t.key(msg)
	}

	return t, nil
}

func (t *treeScreen) event(ev events.Event) {
	t.end = t.end.after(ev)
	switch ev.Type {
	case events.TypeRunStarted:
		t.skipped = nil
	case events.TypeError:
		if e, ok := ev.Data.(events.Error); ok && e.Code == check.IncSkipped.String() {
			t.skipped = append(t.skipped, e.Message)
		}
	case events.TypeHiddenJobListed:
		if h, ok := ev.Data.(events.HiddenJobListed); ok {
			t.hidden = append(t.hidden, h.Name)
		}
	case events.TypePipelineResolved:
		arrived, shown := t.sections.take(ev)
		if arrived {
			t.hidden = nil
		}
		if shown {
			t.rewind()
		}
	}
}

func (t treeScreen) key(msg tea.KeyPressMsg) (screen, tea.Cmd) {
	d := t.settle()
	switch {
	case key.Matches(msg, t.view):
		t.graph = !t.graph
		t.rewind()
	case key.Matches(msg, t.up):
		t.step(d, -1)
	case key.Matches(msg, t.down):
		t.step(d, 1)
	case key.Matches(msg, t.prev):
		t.sideways(d, -1)
	case key.Matches(msg, t.next):
		t.sideways(d, 1)
	case key.Matches(msg, t.details) && d.At >= 0:
		name := d.Jobs[d.At].Name

		return t, func() tea.Msg { return openJobMsg{name: name} }
	}
	t.settle()

	return t, nil
}

func (t *treeScreen) rewind() {
	t.offset, t.left, t.follow = 0, 0, true
}

// Past the first and the last job the keys scroll: the blocks below the tree hold no job to go to
func (t *treeScreen) step(d tree.Diagram, delta int) {
	if to := d.At + delta; d.At >= 0 && to >= 0 && to < len(d.Jobs) {
		t.job, t.follow = d.Jobs[to].Name, true

		return
	}
	t.offset, t.follow = max(t.offset+delta, 0), false
}

func (t *treeScreen) sideways(d tree.Diagram, delta int) {
	if d.At < 0 {
		return
	}
	from := d.Jobs[d.At]
	best, column, far := -1, 0, 0
	for i := d.At + delta; i >= 0 && i < len(d.Jobs); i += delta {
		j := d.Jobs[i]
		if j.Column == from.Column {
			continue
		}
		if best >= 0 && j.Column != column {
			break
		}
		gap := max(j.Line-from.Line, from.Line-j.Line)
		if best < 0 || gap < far || gap == far && i < best {
			best, column, far = i, j.Column, gap
		}
	}
	if best >= 0 {
		t.job, t.follow = d.Jobs[best].Name, true
	}
}

func (t *treeScreen) settle() tree.Diagram {
	lines, d := t.draw(t.width)
	t.offset, t.left = t.top(d, len(lines), t.height), d.Left

	return d
}

func (t treeScreen) top(d tree.Diagram, lines, height int) int {
	room := max(height, 0)
	top := min(t.offset, max(lines-room, 0))
	if !t.follow || d.At < 0 {
		return top
	}
	line := d.Jobs[d.At].Line
	top = min(top, line)
	if room > 0 {
		top = max(top, line-room+1)
	}

	return top
}

func (t treeScreen) draw(width int) ([]string, tree.Diagram) {
	none := tree.Diagram{At: -1}
	p := t.sections.current()
	switch {
	case t.sections.unresolved():
		return []string{failedToResolve(t.sections.profile())}, none
	case p == nil:
		return []string{t.absent()}, none
	case !p.pipeline.Created:
		return []string{notCreated}, none
	}
	cursor := tree.Cursor{Job: t.job, Style: t.theme.selected, Left: t.left}
	d := tree.Draw(p.pipeline, t.hidden, t.graphShown(width), width, t.letters, t.depth, cursor)
	text := strings.TrimSuffix(d.Text, "\n")
	if block := tree.RenderDownstream(p.pipeline, t.letters, t.depth); block != "" {
		text = strings.TrimPrefix(text+"\n"+block, "\n")
	}
	if note := tree.RenderSkipped(t.skipped); note != "" {
		text = strings.TrimPrefix(text+"\n"+note, "\n")
	}
	if text == "" {
		return nil, d
	}

	return strings.Split(text, "\n"), d
}

func failedToResolve(profile string) string {
	return "profile " + strconv.Quote(profile) + " failed to resolve"
}

func (t treeScreen) absent() string {
	switch t.end {
	case runFailed:
		return nothingToShow
	case runSucceeded:
		return resolvesNothing
	case runNotStarted, runBrokenOff:
		return t.end.noVerdict()
	default:
		return "waiting for the pipeline"
	}
}

func (t treeScreen) graphShown(width int) bool {
	return t.graph && width >= tree.NarrowWidth
}

func (t treeScreen) View(width, height int) string {
	lines, d := t.draw(width)
	shown := visible(lines, t.top(d, len(lines), height), max(height, 0))
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range shown {
			shown[i] = fit.Render(l)
		}
	}

	return strings.Join(shown, "\n")
}
