package tui

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type jobTab int

const (
	tabConfig jobTab = iota
	tabRules
	tabLog
)

func jobTabTitles() []string { return []string{"Config", "Rules", "Log"} }

type jobScreen struct {
	shown    []events.JobShown
	current  int
	tab      jobTab
	logs     map[string][]string
	finished map[string]events.JobFinished
	ran      map[string]bool
	end      runEnd
	command  string
	profile  string
	cursor   int
	offset   int
	explain  bool
	depth    report.ColorDepth
	width    int
	height   int

	left, right, output, prevInstance, nextInstance, up, down, trace key.Binding

	theme theme
}

func newJobScreen(depth report.ColorDepth) jobScreen {
	return jobScreen{
		logs:         map[string][]string{},
		finished:     map[string]events.JobFinished{},
		ran:          map[string]bool{},
		depth:        depth,
		left:         bind("previous tab", chordLeft),
		right:        bind("next tab", chordRight),
		output:       bind("log", chordOutput),
		prevInstance: bind("previous instance", chordPrevInstance),
		nextInstance: bind("next instance", chordNextInstance),
		up:           bind("up", chordUp),
		down:         bind("down", chordDown),
		trace:        bind("explain key", chordExplain),
		theme:        newTheme(),
	}
}

func (jobScreen) Title() string { return "Job" }

func (s jobScreen) Keys() []key.Binding {
	prev, next, trace := s.prevInstance, s.nextInstance, s.trace
	prev.SetEnabled(len(s.shown) > 1)
	next.SetEnabled(len(s.shown) > 1)
	trace.SetEnabled(s.explainable())

	return []key.Binding{s.left, s.right, s.output, prev, next, s.up, s.down, trace}
}

func (s jobScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, bodyHeight(msg.Height)
	case eventMsg:
		s.event(msg.Event)
	case profileSelectedMsg:
		s.profile = msg.name
	case openLogMsg:
		s.open(msg.name)
	case tea.KeyPressMsg:
		s.key(msg)
	}

	return s, nil
}

func (s *jobScreen) event(ev events.Event) {
	s.end = s.end.after(ev)
	switch data := ev.Data.(type) {
	case events.RunStarted:
		s.command = data.Command
	case *events.RunStarted:
		if data != nil {
			s.command = data.Command
		}
	case events.JobShown:
		s.shown = append(s.shown, data)
	case *events.JobShown:
		if data != nil {
			s.shown = append(s.shown, *data)
		}
	case events.JobStarted:
		s.start(data)
	case *events.JobStarted:
		if data != nil {
			s.start(*data)
		}
	case events.JobLog:
		s.appendLog(data)
	case *events.JobLog:
		if data != nil {
			s.appendLog(*data)
		}
	case events.JobFinished:
		s.finished[data.Name] = data
	case *events.JobFinished:
		if data != nil {
			s.finished[data.Name] = *data
		}
	}
}

func (s *jobScreen) start(j events.JobStarted) {
	delete(s.finished, j.Name)
	if s.index(j.Name) >= 0 {
		return
	}
	s.ran[j.Name] = true
	s.shown = append(s.shown, events.JobShown{Name: j.Name})
}

func (s *jobScreen) open(name string) {
	i := s.index(name)
	if i < 0 {
		return
	}
	if s.current != i {
		s.current, s.cursor = i, 0
	}
	s.tab, s.offset, s.explain = tabLog, 0, false
}

func (s jobScreen) index(name string) int {
	for i, j := range s.shown {
		if j.Name == name {
			return i
		}
	}

	return -1
}

func (s jobScreen) started() bool {
	j, ok := s.job()

	return ok && s.ran[j.Name]
}

func (s jobScreen) explainable() bool {
	return s.tab == tabConfig && len(s.shown) > 0 && !s.started()
}

func (s *jobScreen) appendLog(l events.JobLog) {
	text := strings.TrimSuffix(l.Text, "\n")
	s.logs[l.Name] = append(s.logs[l.Name], strings.Split(text, "\n")...)
}

func (s *jobScreen) key(msg tea.KeyPressMsg) {
	switch {
	case key.Matches(msg, s.left):
		s.switchTab((s.tab + 2) % 3)
	case key.Matches(msg, s.right):
		s.switchTab((s.tab + 1) % 3)
	case key.Matches(msg, s.output):
		s.switchTab(tabLog)
	case key.Matches(msg, s.prevInstance):
		s.switchInstance(-1)
	case key.Matches(msg, s.nextInstance):
		s.switchInstance(1)
	case key.Matches(msg, s.up):
		s.move(-1)
	case key.Matches(msg, s.down):
		s.move(1)
	case key.Matches(msg, s.trace):
		if s.explainable() {
			s.explain = !s.explain
		}
	}
}

func (s *jobScreen) switchTab(t jobTab) {
	if s.tab != t {
		s.tab, s.offset = t, 0
	}
}

func (s *jobScreen) switchInstance(delta int) {
	n := len(s.shown)
	if n < 2 {
		return
	}
	s.current = ((s.current+delta)%n + n) % n
	s.cursor, s.offset = 0, 0
}

func (s *jobScreen) move(delta int) {
	room := s.room(s.height)
	if s.tab == tabConfig {
		s.cursor = min(max(s.cursor+delta, 0), max(len(s.configLines())-1, 0))
		s.offset = min(s.offset, s.cursor)
		if room > 0 && s.cursor >= s.offset+room {
			s.offset = s.cursor - room + 1
		}

		return
	}
	s.offset = min(max(s.offset+delta, 0), max(len(s.content())-room, 0))
}

func (s jobScreen) job() (events.JobShown, bool) {
	if s.current < 0 || s.current >= len(s.shown) {
		return events.JobShown{}, false
	}

	return s.shown[s.current], true
}

func (s jobScreen) room(height int) int {
	height -= 2
	if s.footer() != "" {
		height--
	}

	return max(height, 0)
}

func (s jobScreen) header() string {
	j, ok := s.job()
	if !ok {
		return s.absent()
	}
	if s.ran[j.Name] {
		status := jobRunning
		if done, ok := s.finished[j.Name]; ok {
			status = done.Status
		}

		return fmt.Sprintf("%s  status: %s  instance %d/%d", report.EscapeControl(j.Name), status, s.current+1, len(s.shown))
	}
	status := "created"
	if !j.Included {
		status = "not created"
	}

	return fmt.Sprintf("%s  stage: %s  status: %s  instance %d/%d", report.EscapeControl(j.Name), report.EscapeControl(j.Stage), status, s.current+1, len(s.shown))
}

func (s jobScreen) absent() string {
	switch {
	case s.end == runOpen:
		return "waiting for the job"
	case s.end == runFailed && s.command == "show":
		return nothingToShow
	case s.profile != "":
		return "no job details in this run: glci show <job> --profile " + strconv.Quote(s.profile) + " has them"
	default:
		return "no job details in this run: glci show <job> has them"
	}
}

func (s jobScreen) tabBar() string {
	titles := jobTabTitles()
	parts := make([]string, 0, len(titles))
	for i, t := range titles {
		if jobTab(i) == s.tab {
			parts = append(parts, s.theme.activeTab.Render(t))

			continue
		}
		parts = append(parts, " "+t+" ")
	}

	return strings.Join(parts, " ")
}

func (s jobScreen) configLines() []string {
	j, ok := s.job()
	if !ok {
		return nil
	}
	text := strings.TrimRight(j.Config, "\n")
	if text == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

func (s jobScreen) originsAt(line int) []events.ShownOrigin {
	j, _ := s.job()
	var out []events.ShownOrigin
	for _, o := range j.Origins {
		if o.Line == line {
			out = append(out, o)
		}
	}

	return out
}

func (s jobScreen) content() []string {
	if s.tab != tabLog && s.started() {
		return []string{"the " + jobTabTitles()[s.tab] + " tab is not available for a run"}
	}
	switch s.tab {
	case tabConfig:
		return s.configView()
	case tabRules:
		return s.rulesView()
	default:
		return s.logView()
	}
}

func (s jobScreen) configView() []string {
	lines := s.configLines()
	textWidth := 0
	for _, l := range lines {
		textWidth = max(textWidth, lipgloss.Width(l))
	}
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		mark := "  "
		if i == s.cursor {
			mark = "> "
		}
		origins := s.originsAt(i + 1)
		if len(origins) == 0 {
			out = append(out, mark+l)

			continue
		}
		kind := origins[0].Kind
		padded := l + strings.Repeat(" ", textWidth-lipgloss.Width(l))
		out = append(out, mark+report.PaintOrigin(padded+"  ← "+kind, kind, s.depth))
	}

	return out
}

func (s jobScreen) rulesView() []string {
	j, ok := s.job()
	if !ok {
		return nil
	}
	lines := report.DecisionLines(j)
	if s.depth == report.NoColor {
		return lines
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.HasPrefix(l, "* ") {
			l = s.theme.matched.Render(l)
		}
		out = append(out, l)
	}

	return out
}

func (s jobScreen) logView() []string {
	j, ok := s.job()
	if !ok {
		return nil
	}
	lines, ran := s.logs[j.Name]
	done, finished := s.finished[j.Name]
	if !ran && !finished && !s.ran[j.Name] {
		return []string{"job has not run"}
	}
	out := append([]string(nil), lines...)
	if len(out) == 0 && !finished {
		return []string{"no output yet"}
	}
	if finished {
		out = append(out, "finished: "+done.Status+", exit code "+strconv.Itoa(done.ExitCode))
	}

	return out
}

func (s jobScreen) footer() string {
	if !s.explain || s.tab != tabConfig {
		return ""
	}
	origins := s.originsAt(s.cursor + 1)
	if len(origins) == 0 {
		return "nothing to explain: the value stands where it was written"
	}
	parts := make([]string, 0, len(origins))
	for _, o := range origins {
		parts = append(parts, strings.TrimRight(report.EscapeControl(o.Path)+" ← "+report.EscapeControl(o.Kind)+" "+report.EscapeControl(o.Where), " "))
	}

	return strings.Join(parts, "; ")
}

func (s jobScreen) View(width, height int) string {
	lines := []string{s.header()}
	if _, ok := s.job(); ok {
		content := s.content()
		room := s.room(height)
		top := min(s.offset, max(len(content)-room, 0))
		lines = append(lines, s.tabBar())
		lines = append(lines, visible(content, top, room)...)
		if f := s.footer(); f != "" {
			lines = append(lines, f)
		}
	}
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range lines {
			lines[i] = fit.Render(l)
		}
	}

	return strings.Join(lines, "\n")
}
