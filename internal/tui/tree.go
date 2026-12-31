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

type treeScreen struct {
	pipeline  *events.PipelineResolved
	byProfile map[string]*events.PipelineResolved
	selected  *profileSelectedMsg
	skipped   []string
	hidden    []string
	end       runEnd
	graph     bool
	letters   bool
	depth     report.ColorDepth
	width     int
	height    int
	offset    int

	view, up, down key.Binding
}

func newTreeScreen(graph bool, style report.Style, depth report.ColorDepth) treeScreen {
	return treeScreen{
		graph:   graph,
		letters: style == report.Letters,
		depth:   depth,
		view:    bind("toggle view", chordView),
		up:      bind("scroll up", chordUp),
		down:    bind("scroll down", chordDown),
	}
}

func (treeScreen) Title() string { return "Tree" }

func (t treeScreen) Keys() []key.Binding {
	return []key.Binding{t.view, t.up, t.down}
}

func (t treeScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		was := t.graphShown(t.width)
		t.width, t.height = msg.Width, bodyHeight(msg.Height)
		if t.graphShown(t.width) != was {
			t.offset = 0
		}
		t.offset = min(t.offset, t.lastTop(t.height))
	case eventMsg:
		t.end = t.end.after(msg.Event)
		switch msg.Type {
		case events.TypeRunStarted:
			t.skipped = nil
		case events.TypeError:
			if e, ok := msg.Data.(events.Error); ok && e.Code == check.IncSkipped.String() {
				t.skipped = append(t.skipped, e.Message)
			}
		case events.TypeHiddenJobListed:
			if h, ok := msg.Data.(events.HiddenJobListed); ok {
				t.hidden = append(t.hidden, h.Name)
			}
		}
		if msg.Type != events.TypePipelineResolved {
			break
		}
		switch data := msg.Data.(type) {
		case events.PipelineResolved:
			t.resolved(data)
		case *events.PipelineResolved:
			if data != nil {
				t.resolved(*data)
			}
		}
	case profileSelectedMsg:
		t.selected, t.offset = &msg, 0
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, t.view):
			t.graph, t.offset = !t.graph, 0
		case key.Matches(msg, t.up):
			t.scroll(-1)
		case key.Matches(msg, t.down):
			t.scroll(1)
		}
	}

	return t, nil
}

func (t *treeScreen) resolved(p events.PipelineResolved) {
	t.pipeline, t.hidden = &p, nil
	if p.Profile != "" {
		if t.byProfile == nil {
			t.byProfile = map[string]*events.PipelineResolved{}
		}
		t.byProfile[p.Profile] = &p
	}
	if t.selected == nil || t.selected.name == p.Profile {
		t.offset = 0
	}
}

func (t treeScreen) current() *events.PipelineResolved {
	if t.selected == nil {
		return t.pipeline
	}

	return t.byProfile[t.selected.name]
}

func (t *treeScreen) scroll(delta int) {
	t.offset = min(max(t.offset+delta, 0), t.lastTop(t.height))
}

func (t treeScreen) lastTop(height int) int {
	return max(len(t.lines(t.width))-max(height, 0), 0)
}

func (t treeScreen) lines(width int) []string {
	p := t.current()
	switch {
	case p == nil && t.selected != nil && t.selected.failed:
		return []string{"profile " + strconv.Quote(t.selected.name) + " failed to resolve"}
	case p == nil:
		return []string{t.absent()}
	case !p.Created:
		return []string{"the pipeline was not created"}
	}
	text := strings.TrimSuffix(tree.RenderWithHidden(*p, t.hidden, t.graphShown(width), width, t.letters, t.depth), "\n")
	if block := tree.RenderDownstream(*p, t.letters, t.depth); block != "" {
		text = strings.TrimPrefix(text+"\n"+block, "\n")
	}
	if note := tree.RenderSkipped(t.skipped); note != "" {
		text = strings.TrimPrefix(text+"\n"+note, "\n")
	}
	if text == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

func (t treeScreen) absent() string {
	switch t.end {
	case runFailed:
		return nothingToShow
	case runSucceeded:
		return "this command resolves no pipeline"
	default:
		return "waiting for the pipeline"
	}
}

func (t treeScreen) graphShown(width int) bool {
	return t.graph && width >= tree.NarrowWidth
}

func (t treeScreen) View(width, height int) string {
	lines := t.lines(width)
	room := max(height, 0)
	shown := visible(lines, min(t.offset, max(len(lines)-room, 0)), room)
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range shown {
			shown[i] = fit.Render(l)
		}
	}

	return strings.Join(shown, "\n")
}
