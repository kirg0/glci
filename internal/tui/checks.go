package tui

import (
	"bytes"
	"fmt"
	"strconv"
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
	kept    []events.Event
	started []string
	diags   map[string]map[diagKey]int
	active  string
	spin    spinner.Model
	running bool
	section string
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
		diags:  map[string]map[diagKey]int{},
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
	case profileSelectedMsg:
		if msg.name != c.active {
			c.activate(msg.name)
		}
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
	case events.PipelineResolved, events.JobShown, events.JobStarted, events.JobLog, events.JobFinished:
		return c, nil
	case events.ProfileStarted:
		c.started = append(c.started, data.Profile)
		if c.active == "" {
			c.active = data.Profile
		}
	case events.Error:
		c.count(data)
	case events.ChecksPlanned:
		if !c.running {
			cmd = c.spin.Tick
		}
		c.running, c.section, c.group = true, data.Profile, ""
	case events.CheckResult:
		c.group = data.Group
	case events.ChecksFinished:
		c.running = false
	}
	c.kept = append(c.kept, ev)
	c.draw(ev)

	return c, cmd
}

func (c *checksScreen) activate(profile string) {
	c.active = profile
	c.offset, c.follow = 0, true
	c.buf = &bytes.Buffer{}
	c.render = report.NewPretty(c.buf, c.buf, c.style, c.depth)
	for _, ev := range c.kept {
		c.draw(ev)
	}
}

func (c checksScreen) draw(ev events.Event) {
	if !c.shows(profileOf(ev)) {
		return
	}
	c.render.Emit(ev)
	if p, ok := ev.Data.(events.ProfileStarted); ok && p.Resolve == events.ResolveFork {
		_, _ = fmt.Fprintln(c.buf, "shares phases 1-8 with profile "+strconv.Quote(c.started[0])+": their diagnostics and checks are shown there")
	}
}

func (c checksScreen) shows(profile string) bool {
	return len(c.started) == 0 || profile == "" || profile == c.active
}

func (c checksScreen) spinning() bool {
	return c.running && c.shows(c.section)
}

// Not baseline_diff: its profile is half of the key of the pair, not the section it stands in
func profileOf(ev events.Event) string {
	switch data := ev.Data.(type) {
	case events.Error:
		return data.Profile
	case events.ProfileStarted:
		return data.Profile
	case events.ChecksPlanned:
		return data.Profile
	case events.CheckStarted:
		return data.Profile
	case events.CheckResult:
		return data.Profile
	case events.ChecksFinished:
		return data.Profile
	default:
		return ""
	}
}

func (c *checksScreen) scroll(delta int) {
	last := c.lastTop(len(c.lines()), c.room(c.height))
	c.offset = min(max(c.top(last)+delta, 0), last)
	c.follow = c.offset == last
}

func (c checksScreen) room(height int) int {
	if c.spinning() {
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
	var out []string
	if text := strings.TrimSuffix(c.buf.String(), "\n"); text != "" {
		out = strings.Split(text, "\n")
	}

	return append(out, c.elsewhere()...)
}

type diagKey struct {
	code, message string
	pos           events.Pos
}

func (c checksScreen) count(e events.Error) {
	k := diagKey{code: e.Code, message: e.Message}
	if e.Pos != nil {
		k.pos = *e.Pos
	}
	if c.diags[e.Profile] == nil {
		c.diags[e.Profile] = map[diagKey]int{}
	}
	c.diags[e.Profile][k]++
}

// Not in buf: the events still to come would stand after these lines, and the numbers would be stale
func (c checksScreen) elsewhere() []string {
	var parts []string
	for _, name := range c.started {
		if name == c.active {
			continue
		}
		n := 0
		for k, times := range c.diags[name] {
			if c.diags[c.active][k] == 0 {
				n += times
			}
		}
		if n > 0 {
			parts = append(parts, strconv.Quote(name)+" "+strconv.Itoa(n))
		}
	}
	if len(parts) == 0 {
		return nil
	}

	return []string{
		"a diagnostic shared by profiles is printed once, under the first to meet it",
		"under other profiles: " + strings.Join(parts, ", "),
	}
}

func (c checksScreen) View(width, height int) string {
	lines := c.lines()
	room := c.room(height)
	top := c.top(c.lastTop(len(lines), room))
	shown := visible(lines, top, room)
	if c.spinning() {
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
