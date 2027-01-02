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
	jobWaiting  = "waiting"
	jobManual   = "manual"
	jobNotRun   = "not run"
	// A trigger job: no job_started precedes it
	jobResolvedNotRun = "resolved_not_run"

	earlierRun = " (earlier run)"
)

type runPhase int

const (
	phaseChecks runPhase = iota
	phaseRunning
	phaseFinished
	phaseNoVerdict
)

type runRow struct {
	name       string
	stage      string
	status     string
	attempt    int
	durationMS int64
	exitCode   int
	earlier    bool
}

type openLogMsg struct{ name string }

type runScreen struct {
	rows     []runRow
	phase    runPhase
	stream   runEnd
	verdict  events.PipelineFinished
	style    report.Style
	depth    report.ColorDepth
	spin     spinner.Model
	ticking  bool
	cursor   int
	offset   int
	height   int
	rerun    bool
	asked    bool
	returnTo string

	up, down, output, runAll, runJob key.Binding
}

func newRunScreen(style report.Style, depth report.ColorDepth) runScreen {
	return runScreen{
		style:  style,
		depth:  depth,
		spin:   spinner.New(spinner.WithSpinner(spinner.Dot)),
		up:     bind("up", chordUp),
		down:   bind("down", chordDown),
		output: bind("job log", chordOutput),
		runAll: bind("run again", chordRunAll),
		runJob: bind("run job", chordRunJob),
	}
}

func (runScreen) Title() string { return "Run" }

func (r runScreen) Keys() []key.Binding {
	up, down, output := r.up, r.down, r.output
	up.SetEnabled(len(r.rows) > 1)
	down.SetEnabled(len(r.rows) > 1)
	output.SetEnabled(len(r.rows) > 0)

	keys := []key.Binding{up, down, output}
	if r.rerun {
		runAll, runJob := r.runAll, r.runJob
		runAll.SetEnabled(r.canRerun())
		runJob.SetEnabled(r.canRerun() && len(r.rows) > 0)
		keys = append(keys, runAll, runJob)
	}

	return keys
}

func (r runScreen) over() bool { return r.phase >= phaseFinished }

func (r runScreen) canRerun() bool { return r.rerun && r.over() && !r.asked }

func (r runScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		r.height = bodyHeight(msg.Height)
	case eventMsg:
		return r.event(msg.Event)
	case rerunMsg:
		r.restart(msg.job)
	case streamDoneMsg:
		r.stream = r.stream.closed()
		if !r.over() {
			r.end(phaseNoVerdict)
		}
	case spinner.TickMsg:
		if msg.ID != r.spin.ID() {
			return r, nil
		}
		if r.over() || !r.anyRunning() {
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
		case key.Matches(msg, r.runAll) && r.canRerun():
			return r.ask("")
		case key.Matches(msg, r.runJob) && r.canRerun() && len(r.rows) > 0:
			return r.ask(r.rows[r.cursor].name)
		}
	}

	return r, nil
}

func (r runScreen) ask(job string) (screen, tea.Cmd) {
	r.asked = true

	return r, func() tea.Msg { return repeatMsg{job: job} }
}

func (r *runScreen) restart(job string) {
	r.phase, r.stream, r.asked, r.verdict = phaseChecks, runOpen, false, events.PipelineFinished{}
	if job == "" {
		if len(r.rows) > 0 {
			r.returnTo = r.rows[r.cursor].name
		}
		r.rows, r.cursor, r.offset = nil, 0, 0

		return
	}
	r.rows = slices.Clone(r.rows)
	for i := range r.rows {
		r.rows[i].earlier = true
	}
}

func (r *runScreen) end(phase runPhase) {
	r.phase = phase
	r.rows = slices.Clone(r.rows)
	for i, row := range r.rows {
		if row.status == jobWaiting {
			r.rows[i].status = jobNotRun
		}
	}
}

func (r runScreen) event(ev events.Event) (screen, tea.Cmd) {
	r.stream = r.stream.after(ev)
	switch data := ev.Data.(type) {
	case events.ChecksFinished:
		if r.phase == phaseChecks {
			r.phase = phaseRunning
		}
	case events.JobsSelected:
		r.selected(data.Jobs)
	case events.JobStarted:
		return r.started(data)
	case events.JobFinished:
		r.finished(data)
	case events.PipelineFinished:
		r.end(phaseFinished)
		r.verdict = data
	}

	return r, nil
}

func (r *runScreen) selected(jobs []events.SelectedJob) {
	at := make(map[string]int, len(r.rows))
	for i, row := range r.rows {
		at[row.name] = i
	}
	r.rows = slices.Clone(r.rows)
	for _, j := range jobs {
		row := runRow{name: j.Name, stage: j.Stage, status: jobWaiting}
		if j.AwaitsManual {
			row.status = jobManual
		}
		if i, ok := at[j.Name]; ok {
			r.rows[i] = row
		} else {
			r.rows = append(r.rows, row)
		}
	}
	if r.returnTo != "" {
		r.cursor = max(r.index(r.returnTo), 0)
		r.returnTo = ""
		r.move(0)
	}
}

func (r *runScreen) rowOf(name string) *runRow {
	r.rows = slices.Clone(r.rows)
	i := r.index(name)
	if i < 0 {
		r.rows = append(r.rows, runRow{name: name})
		i = len(r.rows) - 1
	}
	row := &r.rows[i]
	if row.earlier {
		*row = runRow{name: name, stage: row.stage}
	}

	return row
}

func (r runScreen) started(j events.JobStarted) (screen, tea.Cmd) {
	row := r.rowOf(j.Name)
	*row = runRow{name: j.Name, stage: row.stage, status: jobRunning, attempt: row.attempt + 1}
	if r.ticking {
		return r, nil
	}
	r.ticking = true

	return r, r.spin.Tick
}

func (r *runScreen) finished(j events.JobFinished) {
	if r.index(j.Name) < 0 && j.Status != jobResolvedNotRun {
		return
	}
	row := r.rowOf(j.Name)
	row.status, row.durationMS, row.exitCode = j.Status, j.DurationMS, j.ExitCode
}

func (r runScreen) index(name string) int {
	return slices.IndexFunc(r.rows, func(row runRow) bool { return row.name == name })
}

func (r runScreen) anyRunning() bool {
	return slices.ContainsFunc(r.rows, func(row runRow) bool { return row.status == jobRunning && !row.earlier })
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
		if counts := r.counts(); counts != "" {
			return "phase: running · " + counts
		}

		return "phase: running"
	case phaseNoVerdict:
		return r.stream.noVerdict()
	}
	verdict := fmt.Sprintf("pipeline %s, exit code %d", r.verdict.Status, r.verdict.ExitCode)
	counts := r.counts()
	switch {
	case counts != "":
		return verdict + " · " + counts
	case endOf(r.verdict) == runFailed:
		return verdict + " · no jobs ran, the diagnostics are on the Checks screen"
	default:
		return verdict + " · no jobs ran"
	}
}

func (r runScreen) counts() string {
	n := map[string]int{}
	for _, row := range r.rows {
		if !row.earlier {
			n[row.status]++
		}
	}
	statuses := [...]string{jobSuccess, jobFailed, jobCanceled, jobResolvedNotRun, jobRunning, jobWaiting, jobManual, jobNotRun}
	parts := make([]string, 0, len(statuses))
	for _, status := range statuses {
		if n[status] > 0 {
			parts = append(parts, status+" "+strconv.Itoa(n[status]))
		}
	}

	return strings.Join(parts, ", ")
}

func (r runScreen) statusCell(row runRow) string {
	text := row.status
	if r.style == report.Letters {
		text = strings.ToUpper(text)
	} else if mark := r.statusMark(row.status); mark != "" {
		text = mark + " " + text
	}
	if row.earlier {
		text += earlierRun
	}

	return text
}

func (r runScreen) statusMark(status string) string {
	switch status {
	case jobRunning:
		return strings.TrimSpace(r.spin.View())
	case jobSuccess:
		return report.Paint("✓", r.depth)
	case jobFailed:
		return report.Paint("✗", r.depth)
	case jobCanceled:
		return report.Paint("⊘", r.depth)
	case jobManual:
		return report.Paint("⏸", r.depth)
	case jobWaiting, jobNotRun, jobResolvedNotRun:
		return report.Paint("○", r.depth)
	default:
		return ""
	}
}

func (r runScreen) table() []string {
	cells := [][]string{{"JOB", "STATUS", "ATTEMPT", "DURATION", "EXIT CODE", "STAGE"}}
	for _, row := range r.rows {
		attempt, duration, exit := "", "", ""
		switch row.status {
		case jobWaiting, jobManual, jobNotRun, jobResolvedNotRun:
		case jobRunning:
			attempt = strconv.Itoa(row.attempt)
		default:
			attempt = strconv.Itoa(row.attempt)
			duration = (time.Duration(row.durationMS) * time.Millisecond).String()
		}
		if row.status == jobFailed {
			exit = strconv.Itoa(row.exitCode)
		}
		cells = append(cells, []string{report.EscapeControl(row.name), r.statusCell(row), attempt, duration, exit, report.EscapeControl(row.stage)})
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
	switch {
	case len(r.rows) == 0 && !r.over():
		lines = append(lines, "waiting for the first job")
	case len(r.rows) > 0:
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
