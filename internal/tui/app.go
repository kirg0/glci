package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type ScreenID int

const (
	ScreenChecks ScreenID = iota
	ScreenInput
	ScreenTree
	ScreenJob
	ScreenProfiles
	ScreenRun
)

type Options struct {
	Start        ScreenID
	Events       <-chan events.Event
	Style        report.Style
	Depth        report.ColorDepth
	TreeGraph    bool
	Diff         *DiffPair
	Baseline     string
	SecretsStore bool
	// Recheck is called from Update, so it must not block; its channel is read only after the current one is closed
	Recheck func([]Answer) <-chan events.Event
	// As Recheck; an empty job repeats the command line
	Rerun func(job string) <-chan events.Event
	// Non-nil opens the Init screen alone, without the other six; closing it tells that the wizard is over
	Init <-chan InitStep
}

type screen interface {
	Title() string
	Keys() []key.Binding
	Update(msg tea.Msg) (screen, tea.Cmd)
	View(width, height int) string
}

type capturer interface{ Capturing() bool }

type starter interface{ start() tea.Cmd }

type eventMsg struct{ events.Event }

type streamDoneMsg struct{}

type rerunMsg struct{ job string }

type repeatMsg struct{ job string }

type nextRun struct {
	events <-chan events.Event
	job    string
}

type app struct {
	screens       []screen
	active        ScreenID
	width, height int
	events        <-chan events.Event
	reading       bool
	stream        runEnd
	pending       []nextRun
	recheck       func([]Answer) <-chan events.Event
	rerun         func(job string) <-chan events.Event

	next, prev, input, help, quit   key.Binding
	scrollUp, scrollDown, closeHelp key.Binding

	helpOpen bool
	helpTop  int

	theme theme
}

func newApp(opts Options) app {
	if opts.Init != nil {
		return newAppWith(opts, []screen{newInitScreen(opts.Init)})
	}
	input := newInputScreen()
	input.store = opts.SecretsStore
	profiles := newProfilesScreen(opts.Diff, opts.Style, opts.Depth)
	if opts.Baseline != "" {
		profiles.compareWith(opts.Baseline)
	}
	run := newRunScreen(opts.Style, opts.Depth)
	run.rerun = opts.Rerun != nil
	screens := []screen{
		newChecksScreen(opts.Style, opts.Depth, opts.Recheck != nil),
		input,
		newTreeScreen(opts.TreeGraph, opts.Style, opts.Depth),
		newJobScreen(opts.Depth),
		profiles,
		run,
	}

	return newAppWith(opts, screens)
}

func newAppWith(opts Options, screens []screen) app {
	a := app{
		screens:    screens,
		active:     opts.Start,
		events:     opts.Events,
		reading:    opts.Events != nil,
		recheck:    opts.Recheck,
		rerun:      opts.Rerun,
		next:       bind("next screen", chordNextScreen),
		prev:       bind("previous screen", chordPrevScreen),
		input:      bind("input", chordInput),
		help:       bind("help", chordHelp),
		quit:       bind("quit", chordQuit),
		scrollUp:   bind("scroll up", chordUp),
		scrollDown: bind("scroll down", chordDown),
		closeHelp:  bind("close help", chordHelp, chordClose),
		theme:      newTheme(),
	}
	a.next.SetEnabled(!a.alone())
	a.prev.SetEnabled(!a.alone())

	return a
}

func (a app) alone() bool { return len(a.screens) == 1 }

func (a app) globalKeys() []key.Binding {
	if a.alone() {
		return []key.Binding{a.help, a.quit}
	}
	input := a.input
	input.SetEnabled(a.active != ScreenInput)

	return []key.Binding{a.next, a.prev, input, a.help, a.quit}
}

func (a app) helpKeys() []key.Binding {
	return []key.Binding{a.scrollUp, a.scrollDown, a.closeHelp, a.quit}
}

func (a app) Init() tea.Cmd {
	cmds := []tea.Cmd{a.readEvent()}
	for _, s := range a.screens {
		if s, ok := s.(starter); ok {
			cmds = append(cmds, s.start())
		}
	}

	return tea.Batch(cmds...)
}

func (a app) readEvent() tea.Cmd {
	if a.events == nil {
		return nil
	}

	ch := a.events

	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return streamDoneMsg{}
		}

		return eventMsg{ev}
	}
}

func (a app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return a, tea.Quit
		}
		if a.capturing() {
			break
		}
		if a.helpOpen {
			return a.helpKey(msg)
		}
		switch {
		case key.Matches(msg, a.quit):
			return a, tea.Quit
		case key.Matches(msg, a.next):
			a.active = a.shift(1)

			return a, nil
		case key.Matches(msg, a.prev):
			a.active = a.shift(-1)

			return a, nil
		case key.Matches(msg, a.input):
			if a.valid(ScreenInput) {
				a.active = ScreenInput
			}

			return a, nil
		case key.Matches(msg, a.help):
			a.helpOpen, a.helpTop = true, 0

			return a, nil
		}
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
	case eventMsg:
		a.stream = a.stream.after(msg.Event)
		cmd := a.broadcast(msg)

		return a, tea.Batch(cmd, a.readEvent())
	case streamDoneMsg:
		a.reading = false
		a.stream = a.stream.closed()
		// Only a panic breaks a begun run off, and nobody takes the queued runs after it
		if a.stream == runBrokenOff {
			a.pending = nil
		}
		if len(a.pending) > 0 {
			return a.nextStream()
		}
	case recheckMsg:
		if len(a.pending) > 0 {
			return a, nil
		}
	case answersMsg:
		if a.recheck == nil {
			return a, nil
		}
		a.active = ScreenChecks

		return a.enqueue(nextRun{events: a.recheck(msg.answers)})
	case repeatMsg:
		if a.rerun == nil {
			return a, nil
		}

		return a.enqueue(nextRun{events: a.rerun(msg.job), job: msg.job})
	case openJobMsg, openLogMsg:
		if a.valid(ScreenJob) {
			a.active = ScreenJob
		}
		cmd := a.broadcast(msg)

		return a, cmd
	case initStepMsg:
		if msg.Question != nil {
			a.helpOpen = false
		}
	}

	switch msg.(type) {
	case tea.KeyMsg, tea.MouseMsg, tea.PasteMsg, tea.PasteStartMsg, tea.PasteEndMsg:
	default:
		cmd := a.broadcast(msg)

		return a, cmd
	}

	if !a.valid(a.active) {
		return a, nil
	}

	s := slices.Clone(a.screens)
	var cmd tea.Cmd
	s[a.active], cmd = s[a.active].Update(msg)
	a.screens = s

	return a, cmd
}

func (a app) enqueue(run nextRun) (tea.Model, tea.Cmd) {
	if run.events == nil {
		return a, nil
	}
	a.pending = append(slices.Clone(a.pending), run)
	if a.reading {
		return a, nil
	}

	return a.nextStream()
}

func (a app) nextStream() (tea.Model, tea.Cmd) {
	run := a.pending[0]
	a.events, a.pending = run.events, slices.Clone(a.pending[1:])
	a.reading, a.stream = true, runOpen
	cmd := a.broadcast(rerunMsg{job: run.job})

	return a, tea.Batch(cmd, a.readEvent())
}

func (a *app) broadcast(msg tea.Msg) tea.Cmd {
	s := slices.Clone(a.screens)
	cmds := make([]tea.Cmd, 0, len(s))
	for i := range s {
		var cmd tea.Cmd
		s[i], cmd = s[i].Update(msg)
		cmds = append(cmds, cmd)
	}
	a.screens = s

	return tea.Batch(cmds...)
}

func (a app) helpKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, a.quit):
		return a, tea.Quit
	case key.Matches(msg, a.closeHelp):
		a.helpOpen = false
	case key.Matches(msg, a.scrollUp):
		a.helpTop = a.helpScroll(-1)
	case key.Matches(msg, a.scrollDown):
		a.helpTop = a.helpScroll(1)
	}

	return a, nil
}

func (a app) capturing() bool {
	if !a.valid(a.active) {
		return false
	}
	c, ok := a.screens[a.active].(capturer)

	return ok && c.Capturing()
}

func (a app) shift(delta ScreenID) ScreenID {
	n := ScreenID(len(a.screens))
	if n == 0 {
		return a.active
	}

	return ((a.active+delta)%n + n) % n
}

func (a app) valid(id ScreenID) bool {
	return id >= 0 && int(id) < len(a.screens)
}

func (a app) View() tea.View {
	tabs := make([]string, 0, len(a.screens))
	for i, s := range a.screens {
		style := a.theme.tab
		if ScreenID(i) == a.active {
			style = a.theme.activeTab
		}
		tabs = append(tabs, style.Render(s.Title()))
	}

	keys := a.globalKeys()
	if a.capturing() {
		keys = nil
	}
	body := ""
	switch {
	case a.helpOpen:
		keys = a.helpKeys()
		body = a.helpView(a.width, bodyHeight(a.height))
	case a.valid(a.active):
		keys = append(a.screens[a.active].Keys(), keys...)
		body = a.screens[a.active].View(a.width, bodyHeight(a.height))
	}
	help := make([]string, 0, len(keys))
	for _, b := range keys {
		if !b.Enabled() {
			continue
		}
		h := b.Help()
		help = append(help, h.Key+" "+h.Desc)
	}

	v := tea.NewView(strings.Join([]string{
		lipgloss.JoinHorizontal(lipgloss.Top, tabs...),
		body,
		a.theme.hint.Render(fitHints(help, a.width)),
	}, "\n"))
	v.AltScreen = true

	return v
}

const pinnedHints = 2

// Help and quit close the list, and they are the hints a narrow terminal must not cut off
func fitHints(hints []string, width int) string {
	const separator = " · "
	first := max(len(hints)-pinnedHints, 0)
	line := strings.Join(hints, separator)
	for first > 0 && width > 0 && lipgloss.Width(line) > width {
		first--
		line = strings.Join(slices.Concat(hints[:first], hints[len(hints)-pinnedHints:]), separator)
	}

	return line
}

func bodyHeight(height int) int {
	return max(height-2, 0)
}

func Run(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	a := newApp(opts)
	if !a.valid(opts.Start) {
		return fmt.Errorf("tui: unknown screen %d", opts.Start)
	}

	final, err := tea.NewProgram(a, tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(in), tea.WithOutput(out), tea.WithColorProfile(colorProfile(opts.Depth))).Run()
	if m, ok := final.(app); ok {
		m.wipe()
	}
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}

	return err
}

func (a app) wipe() {
	for _, s := range a.screens {
		if w, ok := s.(interface{ wipe() }); ok {
			w.wipe()
		}
	}
}
