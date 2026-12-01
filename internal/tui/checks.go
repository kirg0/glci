package tui

import (
	"bytes"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type checksScreen struct {
	style   report.Style
	depth   report.ColorDepth
	buf     *bytes.Buffer
	render  *report.Plain
	spin    spinner.Model
	running bool
	group   string
	height  int
	offset  int
	follow  bool

	up, down key.Binding
}

func newChecksScreen(style report.Style, depth report.ColorDepth) checksScreen {
	buf := &bytes.Buffer{}

	return checksScreen{
		style:  style,
		depth:  depth,
		buf:    buf,
		render: report.NewPretty(buf, buf, style, depth),
		spin:   spinner.New(spinner.WithSpinner(spinner.Dot)),
		follow: true,
		up:     bind("scroll up", chordUp),
		down:   bind("scroll down", chordDown),
	}
}

func (checksScreen) Title() string { return "Checks" }

func (c checksScreen) Keys() []key.Binding {
	up, down := c.up, c.down
	scrolls := len(c.lines()) > c.room(c.height)
	up.SetEnabled(scrolls)
	down.SetEnabled(scrolls)

	return []key.Binding{up, down}
}

func (c checksScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		c.height = bodyHeight(msg.Height)
	case eventMsg:
		return c.event(msg.Event)
	case rerunMsg:
		fresh := newChecksScreen(c.style, c.depth)
		fresh.height = c.height

		return fresh, nil
	case spinner.TickMsg:
		if !c.running {
			return c, nil
		}
		var cmd tea.Cmd
		c.spin, cmd = c.spin.Update(msg)

		return c, cmd
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, c.up):
			c.scroll(-1)
		case key.Matches(msg, c.down):
			c.scroll(1)
		}
	}

	return c, nil
}

func (c checksScreen) event(ev events.Event) (screen, tea.Cmd) {
	var cmd tea.Cmd
	switch data := ev.Data.(type) {
	case events.PipelineResolved, events.JobShown:
		return c, nil
	case events.ChecksPlanned:
		if !c.running {
			cmd = c.spin.Tick
		}
		c.running, c.group = true, ""
	case events.CheckResult:
		c.group = data.Group
	case events.ChecksFinished:
		c.running = false
	}
	c.render.Emit(ev)

	return c, cmd
}

func (c *checksScreen) scroll(delta int) {
	last := c.lastTop(len(c.lines()), c.room(c.height))
	c.offset = min(max(c.top(last)+delta, 0), last)
	c.follow = c.offset == last
}

func (c checksScreen) room(height int) int {
	if c.running {
		height--
	}

	return max(height, 0)
}

func (checksScreen) lastTop(lines, room int) int {
	return max(lines-room, 0)
}

func (c checksScreen) top(last int) int {
	if c.follow {
		return last
	}

	return min(c.offset, last)
}

func (c checksScreen) lines() []string {
	text := strings.TrimSuffix(c.buf.String(), "\n")
	if text == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

func (c checksScreen) View(width, height int) string {
	lines := c.lines()
	room := c.room(height)
	top := c.top(c.lastTop(len(lines), room))
	shown := visible(lines, top, room)
	if c.running {
		shown = append(shown, c.spinnerLine())
	}
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range shown {
			shown[i] = fit.Render(l)
		}
	}

	return strings.Join(shown, "\n")
}

func visible(lines []string, top, room int) []string {
	end := min(top+room, len(lines))
	out := make([]string, 0, end-top+1)

	return append(out, lines[top:end]...)
}

func (c checksScreen) spinnerLine() string {
	frame := strings.TrimSpace(c.spin.View())
	if c.group == "" {
		return frame
	}

	return frame + " " + report.GroupTitle(c.group)
}
