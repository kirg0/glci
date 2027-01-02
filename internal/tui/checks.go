package tui

import (
	"bytes"
	"fmt"
	"maps"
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
	style    report.Style
	depth    report.ColorDepth
	buf      *bytes.Buffer
	render   *report.Plain
	lines    []checksLine
	groups   int
	kept     []events.Event
	started  []string
	diags    map[string]map[diagKey]int
	active   string
	spin     spinner.Model
	running  bool
	section  string
	current  events.CheckStarted
	width    int
	height   int
	cursor   checksPlace
	offset   int
	follow   bool
	problems bool
	opened   map[checkKey]bool
	recheck  bool
	end      runEnd
	asked    bool

	up, down, details, onlyProblems, showAll, again key.Binding
}

func newChecksScreen(style report.Style, depth report.ColorDepth, recheck bool) checksScreen {
	buf := &bytes.Buffer{}

	return checksScreen{
		style:        style,
		depth:        depth,
		buf:          buf,
		render:       report.NewPretty(buf, buf, style, depth),
		diags:        map[string]map[diagKey]int{},
		spin:         spinner.New(spinner.WithSpinner(spinner.Dot)),
		follow:       true,
		recheck:      recheck,
		up:           bind("up", chordUp),
		down:         bind("down", chordDown),
		details:      bind("details", chordEnter),
		onlyProblems: bind("problems only", chordFilter),
		showAll:      bind("show all", chordFilter),
		again:        bind("rerun checks", chordRecheck),
	}
}

func (checksScreen) Title() string { return "Checks" }

func (c checksScreen) Keys() []key.Binding {
	up, down, details, filter := c.up, c.down, c.details, c.onlyProblems
	rows := c.rows(c.width)
	up.SetEnabled(len(rows) > 1)
	down.SetEnabled(len(rows) > 1)
	details.SetEnabled(len(rows) > 0 && rows[c.at(rows)].check != nil)
	if c.problems {
		filter = c.showAll
	}
	keys := []key.Binding{up, down, details, filter}
	if c.recheck {
		again := c.again
		again.SetEnabled(c.canRecheck())
		keys = append(keys, again)
	}

	return keys
}

func (c checksScreen) canRecheck() bool {
	return c.recheck && !c.end.open() && !c.asked
}

func (c checksScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		c.width, c.height = msg.Width, bodyHeight(msg.Height)
		c.settle()
	case eventMsg:
		return c.event(msg.Event)
	case rerunMsg:
		fresh := newChecksScreen(c.style, c.depth, c.recheck)
		fresh.width, fresh.height = c.width, c.height
		fresh.problems, fresh.opened = c.problems, c.opened

		return fresh, nil
	case streamDoneMsg:
		c.running, c.end = false, c.end.closed()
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
		return c.key(msg)
	}

	return c, nil
}

func (c checksScreen) key(msg tea.KeyPressMsg) (screen, tea.Cmd) {
	c.settle()
	switch {
	case key.Matches(msg, c.up):
		c.move(-1)
	case key.Matches(msg, c.down):
		c.move(1)
	case key.Matches(msg, c.details):
		c.toggleDetails()
	case key.Matches(msg, c.onlyProblems):
		c.problems = !c.problems
		c.settle()
	case key.Matches(msg, c.again) && c.canRecheck():
		c.asked = true

		return c, func() tea.Msg { return recheckMsg{} }
	}

	return c, nil
}

func (c checksScreen) event(ev events.Event) (screen, tea.Cmd) {
	var cmd tea.Cmd
	c.end = c.end.after(ev)
	switch data := ev.Data.(type) {
	case events.PipelineResolved, JobDetails, events.JobShown, events.JobStarted, events.JobLog, events.JobFinished:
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
		c.running, c.section, c.current = true, data.Profile, events.CheckStarted{}
	case events.CheckStarted:
		c.current = data
	case events.CheckResult:
		c.current = events.CheckStarted{}
	case events.ChecksFinished, events.PipelineFinished:
		c.running = false
	}
	c.kept = append(c.kept, ev)
	c.draw(ev)

	return c, cmd
}

func (c *checksScreen) activate(profile string) {
	c.active = profile
	c.offset, c.follow = 0, true
	c.lines, c.groups = nil, 0
	c.buf = &bytes.Buffer{}
	c.render = report.NewPretty(c.buf, c.buf, c.style, c.depth)
	for _, ev := range c.kept {
		c.draw(ev)
	}
}

func (c *checksScreen) draw(ev events.Event) {
	if !c.shows(profileOf(ev)) {
		return
	}
	c.render.Emit(ev)
	if p, ok := ev.Data.(events.ProfileStarted); ok && p.Resolve == events.ResolveFork {
		_, _ = fmt.Fprintln(c.buf, "shares phases 1-8 with profile "+strconv.Quote(c.started[0])+": their diagnostics and checks are shown there")
	}
	c.take(ev)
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

func (c *checksScreen) move(delta int) {
	rows := c.rows(c.width)
	if len(rows) == 0 {
		return
	}
	to := min(max(c.at(rows)+delta, 0), len(rows)-1)
	c.cursor, c.follow = rows[to].place, false
	c.settle()
}

func (c *checksScreen) toggleDetails() {
	rows := c.rows(c.width)
	if len(rows) == 0 {
		return
	}
	row := rows[c.at(rows)]
	if row.check == nil {
		return
	}
	opened := maps.Clone(c.opened)
	if opened == nil {
		opened = map[checkKey]bool{}
	}
	k := keyOf(row.check)
	opened[k] = !opened[k]
	c.opened = opened
	c.cursor, c.follow = checksPlace{line: row.place.line}, false
	c.settle()
	c.revealDetails()
}

func (c *checksScreen) revealDetails() {
	rows := c.rows(c.width)
	at := c.at(rows)
	end := at
	for end+1 < len(rows) && rows[end+1].place.line == rows[at].place.line {
		end++
	}
	c.offset = min(max(c.offset, end-c.room(c.height)+1), at)
}

func (c *checksScreen) settle() {
	rows := c.rows(c.width)
	at := c.at(rows)
	c.follow = at >= len(rows)-1
	c.offset = c.top(len(rows), at, c.room(c.height))
}

func (c checksScreen) at(rows []checksRow) int {
	if c.follow {
		return max(len(rows)-1, 0)
	}
	at := 0
	for i, r := range rows {
		if r.place.after(c.cursor) {
			break
		}
		at = i
	}

	return at
}

func (c checksScreen) top(rows, at, room int) int {
	top := min(c.offset, max(rows-room, 0), at)
	if room > 0 {
		top = max(top, at-room+1)
	}

	return top
}

func (c checksScreen) room(height int) int {
	if c.spinning() {
		height--
	}
	if c.problems {
		height--
	}
	if c.end.noVerdict() != "" {
		height--
	}

	return max(height, 0)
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

// Not in lines: the events still to come would stand after these lines, and the numbers would be stale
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
	rows := c.rows(width)
	at := c.at(rows)
	room := c.room(height)
	lines := make([]string, 0, len(rows))
	for i, r := range rows {
		mark := noCursorMark
		if i == at {
			mark = cursorMark
		}
		lines = append(lines, mark+r.text)
	}
	shown := visible(lines, c.top(len(rows), at, room), room)
	if c.problems {
		shown = append(shown, c.filterLine())
	}
	if c.spinning() {
		shown = append(shown, c.spinnerLine())
	}
	if text := c.end.noVerdict(); text != "" {
		shown = append(shown, text)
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
	if c.current.ID == "" {
		return frame
	}

	return frame + " " + report.GroupTitle(c.current.Group) + ": " + c.current.ID
}
