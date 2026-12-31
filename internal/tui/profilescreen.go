package tui

import (
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type DiffPair struct {
	A, B string
}

type profileSelectedMsg struct {
	name   string
	failed bool
}

type profilesView int

const (
	viewMatrix profilesView = iota
	viewDiff
)

type profileEntry struct {
	name     string
	resolved *events.PipelineResolved
}

type profilesScreen struct {
	profiles []profileEntry
	end      runEnd
	active   int
	cursor   int
	view     profilesView
	pair     *DiffPair
	letters  bool
	depth    report.ColorDepth
	width    int
	height   int
	offset   int

	left, right, pick, matrix, diff, up, down key.Binding

	theme theme
}

func newProfilesScreen(pair *DiffPair, style report.Style, depth report.ColorDepth) profilesScreen {
	s := profilesScreen{
		pair:    pair,
		letters: style == report.Letters,
		depth:   depth,
		left:    bind("previous profile", chordLeft),
		right:   bind("next profile", chordRight),
		pick:    bind("select profile", chordProfile),
		matrix:  bind("matrix", chordMatrix),
		diff:    bind("diff", chordDiff),
		up:      bind("scroll up", chordUp),
		down:    bind("scroll down", chordDown),
		theme:   newTheme(),
	}
	if pair != nil {
		s.view = viewDiff
	}

	return s
}

func (profilesScreen) Title() string { return "Profiles" }

func (s profilesScreen) Keys() []key.Binding {
	return []key.Binding{s.left, s.right, s.pick, s.matrix, s.diff, s.up, s.down}
}

func (s profilesScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	before, hadBefore := s.selection()
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, bodyHeight(msg.Height)
		s.offset = min(s.offset, s.lastTop())
	case eventMsg:
		s.event(msg.Event)
	case tea.KeyPressMsg:
		s.key(msg)
	}
	after, ok := s.selection()
	if !ok || (hadBefore && after == before) {
		return s, nil
	}

	return s, func() tea.Msg { return after }
}

func (s *profilesScreen) event(ev events.Event) {
	s.end = s.end.after(ev)
	switch data := ev.Data.(type) {
	case events.ProfileStarted:
		s.started(data.Profile)
	case *events.ProfileStarted:
		if data != nil {
			s.started(data.Profile)
		}
	case events.PipelineResolved:
		s.resolved(data)
	case *events.PipelineResolved:
		if data != nil {
			s.resolved(*data)
		}
	}
}

func (s *profilesScreen) started(name string) {
	s.profiles = append(s.profiles, profileEntry{name: name})
	i := len(s.profiles) - 1
	if s.pair == nil {
		return
	}
	if name == s.pair.A {
		s.active = i
	}
	if name == s.pair.B {
		s.cursor, s.offset = i, 0
	}
}

func (s *profilesScreen) resolved(r events.PipelineResolved) {
	if r.Profile == "" {
		return
	}
	for i := len(s.profiles) - 1; i >= 0; i-- {
		if s.profiles[i].name == r.Profile {
			s.profiles[i].resolved = &r

			return
		}
	}
}

func (s *profilesScreen) key(msg tea.KeyPressMsg) {
	n := len(s.profiles)
	switch {
	case key.Matches(msg, s.left):
		if n > 0 {
			s.cursor, s.offset = (s.cursor+n-1)%n, 0
		}
	case key.Matches(msg, s.right):
		if n > 0 {
			s.cursor, s.offset = (s.cursor+1)%n, 0
		}
	case key.Matches(msg, s.pick):
		if n > 0 && s.active != s.cursor {
			s.active, s.offset = s.cursor, 0
		}
	case key.Matches(msg, s.matrix):
		s.switchView(viewMatrix)
	case key.Matches(msg, s.diff):
		s.switchView(viewDiff)
	case key.Matches(msg, s.up):
		s.scroll(-1)
	case key.Matches(msg, s.down):
		s.scroll(1)
	}
}

func (s *profilesScreen) switchView(v profilesView) {
	if s.view != v {
		s.view, s.offset = v, 0
	}
}

func (s *profilesScreen) scroll(delta int) {
	s.offset = min(max(s.offset+delta, 0), s.lastTop())
}

func (s profilesScreen) lastTop() int {
	return max(len(s.body())-s.room(s.height), 0)
}

func (s profilesScreen) room(height int) int {
	return max(height-1, 0)
}

func (s profilesScreen) selection() (profileSelectedMsg, bool) {
	if s.active < 0 || s.active >= len(s.profiles) {
		return profileSelectedMsg{}, false
	}

	return profileSelectedMsg{name: s.profiles[s.active].name, failed: s.failed(s.active)}, true
}

// Not from error events, which carry warnings as well: a failed profile emits no pipeline_resolved, and the next profile_started or the end of the run settles it
func (s profilesScreen) failed(i int) bool {
	return s.profiles[i].resolved == nil && (s.end != runOpen || i < len(s.profiles)-1)
}

func (s profilesScreen) settled(i int) bool {
	return s.profiles[i].resolved != nil || s.failed(i)
}

func (s profilesScreen) header() string {
	if len(s.profiles) == 0 {
		if s.end == runFailed {
			return nothingToShow
		}

		return "waiting for profiles…"
	}
	plain := matrixStyleFor(s.letters)
	painted := plain.painted(s.depth)
	parts := make([]string, 0, len(s.profiles))
	for i, p := range s.profiles {
		item := p.name
		if s.failed(i) {
			mark := painted.marks[cellFailed]
			// The reset that closes a painted mark would end the reverse video of the cursor before the name
			if i == s.cursor {
				mark = plain.marks[cellFailed]
			}
			item = mark + " " + item
		}
		if i == s.active {
			item = "* " + item
		}
		if i == s.cursor {
			if s.depth == report.NoColor {
				item = "[" + item + "]"
			} else {
				item = s.theme.selected.Render(item)
			}
		}
		parts = append(parts, item)
	}

	return strings.Join(parts, "  ")
}

func (s profilesScreen) body() []string {
	if len(s.profiles) == 0 {
		return nil
	}
	var text string
	if s.view == viewDiff {
		text = s.diffText()
	} else {
		text = s.matrixText()
	}
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

func (s profilesScreen) matrixText() string {
	cols := make([]MatrixColumn, 0, len(s.profiles))
	for i, p := range s.profiles {
		if s.settled(i) {
			cols = append(cols, MatrixColumn{Profile: p.name, Resolved: p.resolved})
		}
	}
	if len(cols) == 0 {
		return "waiting for the pipelines"
	}

	return RenderMatrixColored(cols, s.letters, s.depth)
}

func (s profilesScreen) diffText() string {
	a, b := s.profiles[s.active], s.profiles[s.cursor]
	if s.active == s.cursor {
		return "pick another profile with ←/→ to diff against " + strconv.Quote(a.name)
	}
	for _, i := range []int{s.active, s.cursor} {
		if s.failed(i) {
			return "profile " + strconv.Quote(s.profiles[i].name) + " failed to resolve"
		}
	}
	for _, i := range []int{s.active, s.cursor} {
		if !s.settled(i) {
			return "waiting for profile " + strconv.Quote(s.profiles[i].name)
		}
	}

	return RenderDiffColored(report.DiffProfiles(a.name, a.resolved, b.name, b.resolved), a.resolved, b.resolved, s.letters, s.depth)
}

func (s profilesScreen) View(width, height int) string {
	lines := []string{s.header()}
	body := s.body()
	room := s.room(height)
	lines = append(lines, visible(body, min(s.offset, max(len(body)-room, 0)), room)...)
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range lines {
			lines[i] = fit.Render(l)
		}
	}

	return strings.Join(lines, "\n")
}
