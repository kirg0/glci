package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const (
	jobRunning  = "running"
	jobSuccess  = "success"
	jobFailed   = "failed"
	jobCanceled = "canceled"
	// A trigger job: no job_started precedes it
	jobResolvedNotRun = "resolved_not_run"
)

type runPhase int

const (
	phaseChecks runPhase = iota
	phaseRunning
	phaseFinished
)

type runRow struct {
	name       string
	status     string
	attempt    int
	durationMS int64
	exitCode   int
}

type openLogMsg struct{ name string }

type runScreen struct {
	rows    []runRow
	phase   runPhase
	verdict events.PipelineFinished
	style   report.Style
	depth   report.ColorDepth
	spin    spinner.Model
	ticking bool
	cursor  int
	offset  int
	height  int

	up, down, output key.Binding
}

func newRunScreen(style report.Style, depth report.ColorDepth) runScreen {
	return runScreen{
		style:  style,
		depth:  depth,
		spin:   spinner.New(spinner.WithSpinner(spinner.Dot)),
		up:     bind("up", chordUp),
		down:   bind("down", chordDown),
		output: bind("job log", chordOutput),
	}
}

func (runScreen) Title() string { return "Run" }

func (r runScreen) Keys() []key.Binding {
	up, down, output := r.up, r.down, r.output
	up.SetEnabled(len(r.rows) > 1)
	down.SetEnabled(len(r.rows) > 1)
	output.SetEnabled(len(r.rows) > 0)

	return []key.Binding{up, down, output}
}

func (r runScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		r.height = bodyHeight(msg.Height)
	case eventMsg:
		return r.event(msg.Event)
	case spinner.TickMsg:
		if msg.ID != r.spin.ID() {
			return r, nil
		}
		if r.phase == phaseFinished || !r.anyRunning() {
			r.ticking = false

			return r, nil
		}
		var cmd tea.Cmd
		r.spin, cmd = r.spin.Update(msg)

		return r, cmd
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, r.up):
			r.move(-1)
		case key.Matches(msg, r.down):
			r.move(1)
		case key.Matches(msg, r.output):
			if r.cursor < len(r.rows) {
				name := r.rows[r.cursor].name

				return r, func() tea.Msg { return openLogMsg{name: name} }
			}
		}
	}

	return r, nil
}

func (r runScreen) event(ev events.Event) (screen, tea.Cmd) {
	switch data := ev.Data.(type) {
	case events.ChecksFinished:
		if r.phase == phaseChecks {
			r.phase = phaseRunning
		}
	case events.JobStarted:
		return r.started(data)
	case events.JobFinished:
		r.finished(data)
	case events.PipelineFinished:
		r.phase, r.verdict = phaseFinished, data
	}

	return r, nil
}

func (r runScreen) started(j events.JobStarted) (screen, tea.Cmd) {
	r.rows = slices.Clone(r.rows)
	if i := r.index(j.Name); i >= 0 {
		r.rows[i] = runRow{name: j.Name, status: jobRunning, attempt: r.rows[i].attempt + 1}
	} else {
		r.rows = append(r.rows, runRow{name: j.Name, status: jobRunning, attempt: 1})
	}
	if r.ticking {
		return r, nil
	}
	r.ticking = true

	return r, r.spin.Tick
}

func (r *runScreen) finished(j events.JobFinished) {
	i := r.index(j.Name)
	if i < 0 && j.Status != jobResolvedNotRun {
		return
	}
	r.rows = slices.Clone(r.rows)
	if i < 0 {
		r.rows = append(r.rows, runRow{name: j.Name})
		i = len(r.rows) - 1
	}
	r.rows[i].status, r.rows[i].durationMS, r.rows[i].exitCode = j.Status, j.DurationMS, j.ExitCode
}

func (r runScreen) index(name string) int {
	return slices.IndexFunc(r.rows, func(row runRow) bool { return row.name == name })
}

func (r runScreen) anyRunning() bool {
	return slices.ContainsFunc(r.rows, func(row runRow) bool { return row.status == jobRunning })
}

func (r *runScreen) move(delta int) {
	r.cursor = min(max(r.cursor+delta, 0), max(len(r.rows)-1, 0))
	room := r.room(r.height)
	r.offset = min(r.offset, r.cursor)
	if room > 0 && r.cursor >= r.offset+room {
		r.offset = r.cursor - room + 1
	}
}

func (runScreen) room(height int) int {
	return max(height-2, 0)
}

func (r runScreen) header() string {
	switch r.phase {
	case phaseChecks:
		return "phase: checks"
	case phaseRunning:
		return "phase: running"
	}
	verdict := fmt.Sprintf("pipeline %s, exit code %d", r.verdict.Status, r.verdict.ExitCode)
	if len(r.rows) == 0 {
		return verdict + " · no jobs ran"
	}
	statuses := [...]string{jobSuccess, jobFailed, jobCanceled, jobResolvedNotRun, jobRunning}
	parts := make([]string, 0, len(statuses))
	for _, status := range statuses {
		n := 0
		for _, row := range r.rows {
			if row.status == status {
				n++
			}
		}
		if n > 0 {
			parts = append(parts, status+" "+strconv.Itoa(n))
		}
	}

	return verdict + " · " + strings.Join(parts, ", ")
}

func (r runScreen) statusCell(row runRow) string {
	if r.style == report.Letters {
		return strings.ToUpper(row.status)
	}
	switch row.status {
	case jobRunning:
		return strings.TrimSpace(r.spin.View()) + " " + row.status
	case jobSuccess:
		return report.Paint("✓", r.depth) + " " + row.status
	case jobFailed:
		return report.Paint("✗", r.depth) + " " + row.status
	case jobCanceled:
		return report.Paint("⊘", r.depth) + " " + row.status
	case jobResolvedNotRun:
		return report.Paint("○", r.depth) + " " + row.status
	default:
		return row.status
	}
}

func (r runScreen) table() []string {
	cells := [][]string{{"JOB", "STATUS", "ATTEMPT", "DURATION", "EXIT CODE"}}
	for _, row := range r.rows {
		attempt, duration, exit := strconv.Itoa(row.attempt), "", ""
		if row.status != jobRunning && row.status != jobResolvedNotRun {
			duration = (time.Duration(row.durationMS) * time.Millisecond).String()
		}
		if row.status == jobFailed {
			exit = strconv.Itoa(row.exitCode)
		}
		if row.status == jobResolvedNotRun {
			attempt = ""
		}
		cells = append(cells, []string{report.EscapeControl(row.name), r.statusCell(row), attempt, duration, exit})
	}
	widths := make([]int, len(cells[0]))
	for _, line := range cells {
		for i, c := range line {
			widths[i] = max(widths[i], lipgloss.Width(c))
		}
	}
	out := make([]string, 0, len(cells))
	for n, line := range cells {
		mark := "  "
		if n > 0 && n-1 == r.cursor {
			mark = "> "
		}
		var b strings.Builder
		b.WriteString(mark)
		for i, c := range line {
			b.WriteString(c)
			if i < len(line)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-lipgloss.Width(c)+2))
			}
		}
		out = append(out, strings.TrimRight(b.String(), " "))
	}

	return out
}

func (r runScreen) View(width, height int) string {
	lines := []string{r.header()}
	if len(r.rows) == 0 {
		lines = append(lines, "waiting for the first job")
	} else {
		table := r.table()
		room := r.room(height)
		top := min(r.offset, max(len(r.rows)-room, 0))
		if room > 0 && r.cursor >= top+room {
			top = r.cursor - room + 1
		}
		lines = append(lines, table[0])
		lines = append(lines, visible(table[1:], top, room)...)
	}
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range lines {
			lines[i] = fit.Render(l)
		}
	}

	return strings.Join(lines, "\n")
}
