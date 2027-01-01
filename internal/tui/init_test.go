package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"
)

type initReplies struct{ got [][]byte }

func (r *initReplies) ask(prompt string, secret bool) initStepMsg {
	return initStepMsg{InitStep{Question: &InitQuestion{
		Prompt: prompt,
		Secret: secret,
		Reply:  func(answer []byte) { r.got = append(r.got, answer) },
	}}}
}

func (r *initReplies) texts() []string {
	var out []string
	for _, a := range r.got {
		out = append(out, string(a))
	}

	return out
}

func initLine(text string) initStepMsg { return initStepMsg{InitStep{Line: text}} }

func initApp(t *testing.T, w, h int) app {
	t.Helper()

	return sizedApp(t, newApp(Options{Init: make(chan InitStep)}), w, h)
}

func sendAll(t *testing.T, a app, msgs ...tea.Msg) app {
	t.Helper()
	for _, m := range msgs {
		a, _ = send(t, a, m)
	}

	return a
}

func initTyped(text string) []tea.Msg {
	var out []tea.Msg
	for _, r := range text {
		out = append(out, letter(r))
	}

	return out
}

func viewText(a app) string { return stripSGR(a.View().Content) }

func fieldRunes(t *testing.T, a app) []rune {
	t.Helper()
	s, ok := a.screens[0].(initScreen)
	if !ok {
		t.Fatalf("the screen is %T, want initScreen", a.screens[0])
	}

	return s.field.value
}

var outsideInit = []string{"Checks", "Input", "Tree", "Job", "Profiles"}

func TestInitScreenOpensAlone(t *testing.T) {
	t.Parallel()

	a := initApp(t, 80, 10)
	if diff := cmp.Diff([]string{"Init"}, titles(a)); diff != "" {
		t.Errorf("screens (-want +got):\n%s", diff)
	}
	if got := strings.TrimSpace(strings.Split(viewText(a), "\n")[0]); got != "Init" {
		t.Errorf("tab bar = %q, want Init alone", got)
	}
	for _, k := range []tea.Msg{keyTab, keyShiftTab, keyI} {
		before := viewText(a)
		next, cmd := send(t, a, k)
		if next.active != a.active || viewText(next) != before || hasQuit(cmd) {
			t.Errorf("key %v changed a screen that has no neighbour:\n%s", k, viewText(next))
		}
	}
	footer := footerOf(a)
	for _, gone := range append([]string{"tab", "next screen", "fill"}, outsideInit...) {
		if strings.Contains(footer, gone) {
			t.Errorf("footer %q offers %q", footer, gone)
		}
	}
}

func TestInitScreenReadsItsChannelUntilItCloses(t *testing.T) {
	t.Parallel()

	steps := make(chan InitStep, 2)
	steps <- InitStep{Line: "zzz-first"}
	close(steps)
	a := sizedApp(t, newApp(Options{Init: steps}), 80, 10)

	msgs := collect(a.Init(), 2*time.Second)
	if len(msgs) != 1 {
		t.Fatalf("Init produced %d messages, want the first step: %#v", len(msgs), msgs)
	}
	a, cmd := send(t, a, msgs[0])
	if !strings.Contains(viewText(a), "zzz-first") {
		t.Fatalf("the line is not on the screen:\n%s", viewText(a))
	}
	over := collect(cmd, 2*time.Second)
	if len(over) != 1 {
		t.Fatalf("the screen stopped reading after one step: %#v", over)
	}
	a, _ = send(t, a, over[0])
	if !strings.Contains(viewText(a), "finished: q closes the screen") {
		t.Errorf("a closed channel does not end the wizard:\n%s", viewText(a))
	}
}

func TestInitScreenLettersAreTheAnswerWhileAsking(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 80, 10), r.ask("zzz-prompt: ", false))
	for _, k := range append(initTyped("qi?"), keyTab, keyShiftTab, keyEsc, letter('r'), letter('R'), letter('c'), letter('f'), letter('/'), letter('h'), letter('j'), letter('k')) {
		next, cmd := send(t, a, k)
		a = next
		if hasQuit(cmd) {
			t.Fatalf("key %v quits while a question is open", k)
		}
		if a.helpOpen || a.notice != "" {
			t.Fatalf("key %v: help open = %v, notice = %q", k, a.helpOpen, a.notice)
		}
		if !strings.Contains(viewText(a), "zzz-prompt: ") {
			t.Fatalf("key %v lost the question:\n%s", k, viewText(a))
		}
	}
	if len(r.got) != 0 {
		t.Fatalf("answered before Enter: %q", r.texts())
	}
	a = sendAll(t, a, keyEnter)
	if diff := cmp.Diff([]string{"qi?rRcf/hjk"}, r.texts()); diff != "" {
		t.Errorf("answers (-want +got):\n%s", diff)
	}
	if strings.Contains(viewText(a), "zzz-prompt: ") {
		t.Errorf("the answered question is still open:\n%s", viewText(a))
	}
}

func TestInitScreenCtrlCQuitsWithAQuestionOpen(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 80, 10), r.ask("zzz-prompt: ", false))
	if _, cmd := send(t, a, keyCtrlC); !hasQuit(cmd) {
		t.Error("ctrl+c does not quit while a question is open")
	}
	if len(r.got) != 0 {
		t.Errorf("ctrl+c answered the question: %q", r.texts())
	}
}

func TestInitScreenQuitKeysWithoutAQuestion(t *testing.T) {
	t.Parallel()

	for _, over := range []bool{false, true} {
		t.Run(fmt.Sprintf("over=%v", over), func(t *testing.T) {
			t.Parallel()

			a := initApp(t, 80, 10)
			want := "working: q cancels"
			if over {
				a = sendAll(t, a, initOverMsg{})
				want = "finished: q closes the screen"
			}
			if !strings.Contains(viewText(a), want) {
				t.Errorf("no %q:\n%s", want, viewText(a))
			}
			if _, cmd := send(t, a, keyQ); !hasQuit(cmd) {
				t.Error("q does not quit without a question")
			}
			if _, cmd := send(t, a, keyEsc); hasQuit(cmd) {
				t.Error("Esc quits")
			}
		})
	}
}

func TestInitScreenKeysThatMeanNothingHereGiveNoNotice(t *testing.T) {
	t.Parallel()

	keys := []rune{'r', 'R', 'c', 'f', '/'}
	control := sizedApp(t, newApp(Options{}), 80, 10)
	for _, k := range []rune{'r', 'R', '/'} {
		got, _ := send(t, control, letter(k))
		if !strings.Contains(footerOf(got), "is not implemented in this release") {
			t.Fatalf("control: %q on the Checks screen gives no notice, footer %q", k, footerOf(got))
		}
	}
	for _, over := range []bool{false, true} {
		a := initApp(t, 80, 10)
		if over {
			a = sendAll(t, a, initOverMsg{})
		}
		for _, k := range keys {
			got, cmd := send(t, a, letter(k))
			if strings.Contains(viewText(got), "is not implemented") || hasQuit(cmd) {
				t.Errorf("over=%v key %q on Init:\n%s", over, k, viewText(got))
			}
		}
	}
}

func TestInitScreenMasksSecretsInEveryFrame(t *testing.T) {
	t.Parallel()

	const password = "Zx9#Kw7"
	var r initReplies
	a := sendAll(t, initApp(t, 80, 10), r.ask("zzz-secret: ", true))
	steps := append(initTyped(password), tea.Msg(tea.PasteMsg{Content: "Jv5!"}), tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyHome}, tea.KeyPressMsg{Code: tea.KeyEnd})
	length := 0
	for i, k := range steps {
		a = sendAll(t, a, k)
		switch k.(type) {
		case tea.PasteMsg:
			length += 4
		default:
			if i < len([]rune(password)) {
				length++
			}
		}
		frame := viewText(a)
		if strings.ContainsAny(frame, "Z9#K7J5!") {
			t.Fatalf("frame %d shows the secret:\n%s", i, frame)
		}
		if got := strings.Count(frame, "•"); got != length {
			t.Fatalf("frame %d: %d mask runes, want %d:\n%s", i, got, length, frame)
		}
	}
	a = sendAll(t, a, keyEnter)
	if diff := cmp.Diff([]string{password + "Jv5!"}, r.texts()); diff != "" {
		t.Errorf("answers (-want +got):\n%s", diff)
	}
	if strings.Contains(viewText(a), "•") {
		t.Errorf("the mask stays after the answer:\n%s", viewText(a))
	}
}

func TestInitScreenShowsAPlainAnswer(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 80, 10), r.ask("GitLab URL: ", false))
	a = sendAll(t, a, initTyped("https://gitlab.example.com")...)
	if !strings.Contains(viewText(a), "GitLab URL: https://gitlab.example.com") {
		t.Errorf("the URL is not shown:\n%s", viewText(a))
	}
}

func TestInitScreenEnterAloneAnswersEmpty(t *testing.T) {
	t.Parallel()

	for _, secret := range []bool{false, true} {
		var r initReplies
		sendAll(t, initApp(t, 80, 10), r.ask("zzz: ", secret), keyEnter)
		if diff := cmp.Diff([]string{""}, r.texts()); diff != "" {
			t.Errorf("secret=%v answers (-want +got):\n%s", secret, diff)
		}
	}
}

func TestInitScreenFieldStartsEmptyForEveryQuestion(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 80, 10), r.ask("one: ", true))
	a = sendAll(t, a, append(initTyped("abc"), keyEnter, r.ask("two: ", false))...)
	sendAll(t, a, append(initTyped("d"), keyEnter)...)
	if diff := cmp.Diff([]string{"abc", "d"}, r.texts()); diff != "" {
		t.Errorf("answers (-want +got):\n%s", diff)
	}
}

func TestInitScreenWrapsALongLine(t *testing.T) {
	t.Parallel()

	words := make([]string, 40)
	for i := range words {
		words[i] = fmt.Sprintf("w%02d", i)
	}
	a := sendAll(t, initApp(t, 30, 20), initLine("glci: "+strings.Join(words, " ")))
	var seen []string
	for _, l := range bodyOf(a) {
		if lipgloss.Width(strings.TrimRight(l, " ")) > 30 {
			t.Errorf("line wider than the window: %q", l)
		}
		for _, f := range strings.Fields(l) {
			if strings.HasPrefix(f, "w") && len(f) == 3 {
				seen = append(seen, f)
			}
		}
	}
	if diff := cmp.Diff(words, seen); diff != "" {
		t.Errorf("why: the line is wrapped, not cut (-want +got):\n%s", diff)
	}
}

func TestInitScreenScrollsBackToTheFirstLine(t *testing.T) {
	t.Parallel()

	a := initApp(t, 40, 8)
	for i := range 20 {
		a = sendAll(t, a, initLine(fmt.Sprintf("line-%02d", i)))
	}
	if strings.Contains(viewText(a), "line-00") || !strings.Contains(viewText(a), "line-19") {
		t.Fatalf("control: the tail is not what shows first:\n%s", viewText(a))
	}
	for range 40 {
		a = sendAll(t, a, keyUp)
	}
	if !strings.Contains(viewText(a), "line-00") {
		t.Errorf("up does not reach the first line:\n%s", viewText(a))
	}
	a = sendAll(t, a, keyDown)
	if strings.Contains(viewText(a), "line-00") {
		t.Errorf("down after overscroll does not move:\n%s", viewText(a))
	}
}

func TestInitScreenEscapesControlCharacters(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 80, 10), initLine("zzz\x1b]0;line\x07"), r.ask("zzz\x1b]0;prompt\x07: ", false))
	raw := a.View().Content
	if strings.Contains(raw, "\x1b]0;") || strings.Contains(raw, "\x07") {
		t.Errorf("a control sequence reached the terminal: %q", raw)
	}
}

func TestInitScreenKeepsTheCursorVisible(t *testing.T) {
	t.Parallel()

	const width, prompt = 30, "zzz prompt: "
	cursor := newTheme().cursor.Render(" ")
	for _, n := range []int{0, width - len(prompt) - 1, width - len(prompt), width - len(prompt) + 1, 2*width - len(prompt)} {
		t.Run(fmt.Sprintf("total=%d", len(prompt)+n), func(t *testing.T) {
			t.Parallel()

			var r initReplies
			a := sendAll(t, initApp(t, width, 12), r.ask(prompt, false))
			a = sendAll(t, a, initTyped(strings.Repeat("a", n))...)
			// The tab bar pads with the same reverse video, so only the body counts
			lines := strings.Split(a.View().Content, "\n")
			raw := strings.Join(lines[1:len(lines)-1], "\n")
			if !strings.Contains(raw, cursor) {
				t.Errorf("no cursor on the screen:\n%q", raw)
			}
			if got := strings.Count(viewText(a), "a"); got < n {
				t.Errorf("%d of %d typed runes shown:\n%s", got, n, viewText(a))
			}
		})
	}
}

func TestInitScreenQuestionClosesTheHelp(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 80, 20), keyHelp)
	if !a.helpOpen {
		t.Fatal("control: ? does not open the help without a question")
	}
	withLine := sendAll(t, a, initLine("zzz"))
	if !withLine.helpOpen {
		t.Error("a plain line closes the help")
	}
	a = sendAll(t, a, r.ask("zzz-prompt: ", false))
	if a.helpOpen || !strings.Contains(viewText(a), "zzz-prompt: ") {
		t.Fatalf("the question is hidden by the help:\n%s", viewText(a))
	}
	sendAll(t, a, letter('y'), keyEnter)
	if diff := cmp.Diff([]string{"y"}, r.texts()); diff != "" {
		t.Errorf("answers (-want +got):\n%s", diff)
	}
}

func TestInitScreenWipesTheField(t *testing.T) {
	t.Parallel()

	endings := map[string]func(t *testing.T, a app){
		"sent":            func(t *testing.T, a app) { sendAll(t, a, keyEnter) },
		"wizard is over":  func(t *testing.T, a app) { sendAll(t, a, initOverMsg{}) },
		"the screen ends": func(_ *testing.T, a app) { a.wipe() },
	}
	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var r initReplies
			a := sendAll(t, initApp(t, 80, 10), r.ask("zzz: ", true))
			a = sendAll(t, a, initTyped("secret")...)
			held := fieldRunes(t, a)
			if string(held) != "secret" {
				t.Fatalf("control: the field holds %q", string(held))
			}
			end(t, a)
			if !slices.Equal(held, make([]rune, len(held))) {
				t.Errorf("runes left in memory: %q", string(held))
			}
		})
	}
}

func TestInitScreenAnswerIsTheReceiversToClear(t *testing.T) {
	t.Parallel()

	var r initReplies
	a := sendAll(t, initApp(t, 80, 10), r.ask("zzz: ", true))
	sendAll(t, a, append(initTyped("secret"), keyEnter)...)
	if diff := cmp.Diff([]string{"secret"}, r.texts()); diff != "" {
		t.Errorf("why: wiping the field must not touch the answer handed over (-want +got):\n%s", diff)
	}
}

func TestInitScreenHelpListsNoPendingKeys(t *testing.T) {
	t.Parallel()

	const heading = "Not implemented in this release"
	control := sendAll(t, sizedApp(t, newApp(Options{}), 80, 60), keyHelp)
	if !strings.Contains(viewText(control), heading) {
		t.Fatalf("control: the help of the Checks screen lacks the section:\n%s", viewText(control))
	}
	frame := viewText(sendAll(t, initApp(t, 80, 60), keyHelp))
	if strings.Contains(frame, heading) {
		t.Errorf("keys that mean nothing on Init are listed:\n%s", frame)
	}
	if !strings.Contains(frame, "Global") || !strings.Contains(frame, "Init") {
		t.Errorf("the help lost its own sections:\n%s", frame)
	}
}
