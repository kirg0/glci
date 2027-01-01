package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/kirg0/glci/internal/report"
)

type InitStep struct {
	Line     string
	Question *InitQuestion
}

// Reply is called from Update, so it must not block; the answer is its to clear
type InitQuestion struct {
	Prompt string
	Secret bool
	Reply  func(answer []byte)
}

type initStepMsg struct{ InitStep }

type initOverMsg struct{}

type initScreen struct {
	steps         <-chan InitStep
	lines         []string
	question      *InitQuestion
	field         field
	over          bool
	back          int
	width, height int

	up, down, send       key.Binding
	askingUp, askingDown key.Binding
	theme                theme
}

func newInitScreen(steps <-chan InitStep) initScreen {
	return initScreen{
		steps:      steps,
		up:         bind("scroll up", chordUp),
		down:       bind("scroll down", chordDown),
		send:       bind("send", chordEnter),
		askingUp:   bindTyping("scroll up", chordUp),
		askingDown: bindTyping("scroll down", chordDown),
		theme:      newTheme(),
	}
}

func (initScreen) Title() string { return "Init" }

func (s initScreen) Capturing() bool { return s.question != nil }

func (s initScreen) Keys() []key.Binding {
	if s.Capturing() {
		return []key.Binding{s.askingUp, s.askingDown, s.send}
	}

	return []key.Binding{s.up, s.down}
}

func (s initScreen) start() tea.Cmd {
	steps := s.steps

	return func() tea.Msg {
		step, ok := <-steps
		if !ok {
			return initOverMsg{}
		}

		return initStepMsg{step}
	}
}

func (s initScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, bodyHeight(msg.Height)
	case initStepMsg:
		s.back = 0
		if msg.Question != nil {
			s.question, s.field = msg.Question, field{secret: msg.Question.Secret}
		} else {
			s.lines = append(slices.Clone(s.lines), report.EscapeControl(msg.Line))
		}

		return s, s.start()
	case initOverMsg:
		s.over = true

		return s.closeQuestion(), nil
	case tea.KeyPressMsg:
		return s.key(msg), nil
	case tea.PasteMsg:
		if s.Capturing() {
			s.field = s.field.update(msg)
		}
	}

	return s, nil
}

func (s initScreen) key(msg tea.KeyPressMsg) initScreen {
	up, down := s.up, s.down
	if s.Capturing() {
		up, down = s.askingUp, s.askingDown
	}
	switch {
	case s.Capturing() && key.Matches(msg, s.send):
		s.question.Reply(s.field.bytes())

		return s.closeQuestion()
	case key.Matches(msg, up):
		return s.scroll(1)
	case key.Matches(msg, down):
		return s.scroll(-1)
	case s.Capturing():
		s.field = s.field.update(msg)
	}

	return s
}

func (s initScreen) closeQuestion() initScreen {
	s.wipe()
	s.question, s.field = nil, field{}

	return s
}

func (s initScreen) wipe() {
	clear(s.field.value)
}

func (s initScreen) scroll(delta int) initScreen {
	room := s.height - len(s.bottom(s.width, s.height))
	s.back = min(max(s.back+delta, 0), max(len(wrapped(s.lines, s.width))-room, 0))

	return s
}

func (s initScreen) View(width, height int) string {
	bottom := s.bottom(width, height)
	room := max(height-len(bottom), 0)
	tape := wrapped(s.lines, width)

	return strings.Join(append(visible(tape, max(len(tape)-room-s.back, 0), room), bottom...), "\n")
}

func (s initScreen) bottom(width, height int) []string {
	status := "working: q cancels"
	switch {
	case s.Capturing():
		status = "ctrl+c cancels: nothing is written yet"
	case s.over:
		status = "finished: q closes the screen"
	}
	lines := append(s.questionLines(width), wrapped([]string{s.theme.faint.Render(status)}, width)...)

	return visible(lines, 0, max(height, 0))
}

// Wrapping drops a space that falls on the edge, and the cursor at the end of the field is a space
func (s initScreen) questionLines(width int) []string {
	if !s.Capturing() {
		return nil
	}
	const nbsp = "\u00a0"
	typed := strings.ReplaceAll(s.field.view(true, s.theme.cursor), " ", nbsp)
	lines := wrapped([]string{s.theme.title.Render(report.EscapeControl(s.question.Prompt)) + typed}, width)
	for i, l := range lines {
		lines[i] = strings.ReplaceAll(l, nbsp, " ")
	}

	return lines
}
