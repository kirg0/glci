package tui

import (
	"bytes"
	"context"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

var (
	keyTab      = tea.KeyPressMsg{Code: tea.KeyTab}
	keyShiftTab = tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	keyQ        = tea.KeyPressMsg{Code: 'q', Text: "q"}
	keyCtrlC    = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	keyX        = tea.KeyPressMsg{Code: 'x', Text: "x"}
)

type fakeScreen struct {
	title string
	keys  []key.Binding
	mu    sync.Mutex
	got   []tea.Msg
}

func (f *fakeScreen) Title() string        { return f.title }
func (f *fakeScreen) Keys() []key.Binding  { return f.keys }
func (f *fakeScreen) View(int, int) string { return f.title }

func (f *fakeScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, msg)

	return f, nil
}

func (f *fakeScreen) msgs() []tea.Msg {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]tea.Msg(nil), f.got...)
}

func fakes(titles ...string) ([]screen, []*fakeScreen) {
	ss := make([]screen, len(titles))
	fs := make([]*fakeScreen, len(titles))
	for i, t := range titles {
		fs[i] = &fakeScreen{title: t}
		ss[i] = fs[i]
	}

	return ss, fs
}

func send(t *testing.T, a app, msg tea.Msg) (app, tea.Cmd) {
	t.Helper()
	m, cmd := a.Update(msg)
	next, ok := m.(app)
	if !ok {
		t.Fatalf("why: the root model must stay an app value (SPEC §8.1)\nUpdate(%T) returned %T", msg, m)
	}

	return next, cmd
}

func runCmd(cmd tea.Cmd, timeout time.Duration) (tea.Msg, bool) {
	if cmd == nil {
		return nil, false
	}
	res := make(chan tea.Msg, 1)
	go func() { res <- cmd() }()
	select {
	case m := <-res:
		return m, true
	case <-time.After(timeout):
		return nil, false
	}
}

func collect(cmd tea.Cmd, timeout time.Duration) []tea.Msg {
	m, ok := runCmd(cmd, timeout)
	if !ok {
		return nil
	}
	if b, isBatch := m.(tea.BatchMsg); isBatch {
		var out []tea.Msg
		for _, c := range b {
			out = append(out, collect(c, timeout)...)
		}

		return out
	}

	return []tea.Msg{m}
}

func hasQuit(cmd tea.Cmd) bool {
	for _, m := range collect(cmd, time.Second) {
		if _, ok := m.(tea.QuitMsg); ok {
			return true
		}
	}

	return false
}

func titles(a app) []string {
	out := make([]string, len(a.screens))
	for i, s := range a.screens {
		out[i] = s.Title()
	}

	return out
}

func duplicateKeys(global, own []key.Binding) []string {
	seen := map[string]int{}
	for _, b := range append(append([]key.Binding(nil), global...), own...) {
		for _, k := range b.Keys() {
			seen[k]++
		}
	}
	var dup []string
	for k, n := range seen {
		if n > 1 {
			dup = append(dup, k)
		}
	}
	sort.Strings(dup)

	return dup
}

var wantTitles = []string{"Checks", "Input", "Tree", "Job", "Profiles", "Run"}

func TestNewAppScreensInOrder(t *testing.T) {
	t.Parallel()
	a := newApp(Options{})

	if diff := cmp.Diff(wantTitles, titles(a)); diff != "" {
		t.Errorf("why: SPEC §8.1 fixes the screen order\ntitles mismatch (-want +got):\n%s", diff)
	}
	for _, s := range a.screens {
		if got := s.View(80, 24); strings.Contains(got, "not implemented") {
			t.Errorf("why: every screen is implemented (ADR-0282, ADR-0278, ADR-0324)\n%s View = %q, want no placeholder text", s.Title(), got)
		}
	}
	if a.active != ScreenChecks {
		t.Errorf("why: Options.Start zero value is the first screen (SPEC §8.1)\nactive = %d, want %d", a.active, ScreenChecks)
	}
}

func TestScreenIDConstants(t *testing.T) {
	t.Parallel()
	table := []struct {
		id   ScreenID
		want int
	}{
		{ScreenChecks, 0}, {ScreenInput, 1}, {ScreenTree, 2},
		{ScreenJob, 3}, {ScreenProfiles, 4}, {ScreenRun, 5},
	}
	for _, c := range table {
		if int(c.id) != c.want {
			t.Errorf("why: ScreenID indexes the screen list in SPEC §8.1 order\nScreenID = %d, want %d", c.id, c.want)
		}
	}
}

func TestStartSelectsScreen(t *testing.T) {
	t.Parallel()
	for i, title := range wantTitles {
		a := newApp(Options{Start: ScreenID(i)})
		if a.active != ScreenID(i) || a.screens[a.active].Title() != title {
			t.Errorf("why: Options.Start picks the opening screen (SPEC §8.1)\nStart=%d active=%d, want screen %s", i, a.active, title)
		}
	}
}

func TestTabCyclesForwardAndBack(t *testing.T) {
	t.Parallel()
	ss, _ := fakes(wantTitles...)
	a := newAppWith(Options{}, ss)

	for i := 1; i <= len(wantTitles); i++ {
		a, _ = send(t, a, keyTab)
		want := ScreenID(i % len(wantTitles))
		if a.active != want {
			t.Errorf("why: tab goes to the next screen and wraps Run to Checks (SPEC §8.4)\nafter %d tabs active = %d, want %d", i, a.active, want)
		}
	}

	a = newAppWith(Options{Start: ScreenChecks}, ss)
	a, _ = send(t, a, keyShiftTab)
	if a.active != ScreenRun {
		t.Errorf("why: shift+tab wraps Checks to Run (SPEC §8.4)\nactive = %d, want %d", a.active, ScreenRun)
	}
	for i := len(wantTitles) - 2; i >= 0; i-- {
		a, _ = send(t, a, keyShiftTab)
		if a.active != ScreenID(i) {
			t.Errorf("why: shift+tab goes to the previous screen (SPEC §8.4)\nactive = %d, want %d", a.active, i)
		}
	}
}

func TestNavigationKeysNotForwardedToScreens(t *testing.T) {
	t.Parallel()
	ss, fs := fakes(wantTitles...)
	a := newAppWith(Options{}, ss)
	a, _ = send(t, a, keyTab)
	_, _ = send(t, a, keyShiftTab)

	for _, f := range fs {
		if got := f.msgs(); len(got) != 0 {
			t.Errorf("why: navigation keys belong to the root, not to screens (SPEC §8.4)\n%s received %v", f.title, got)
		}
	}
}

func TestQuit(t *testing.T) {
	t.Parallel()
	table := []struct {
		name string
		msg  tea.Msg
		quit bool
		why  string
	}{
		{"q", keyQ, true, "SPEC §8.4 binds q to quit"},
		{"ctrl+c", keyCtrlC, true, "SPEC §8.4 binds Ctrl-C as the second name of quit"},
		{"x", keyX, false, "only q quits (SPEC §8.4)"},
		{"tab", keyTab, false, "tab navigates, it does not quit (SPEC §8.4)"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ss, _ := fakes(wantTitles...)
			a := newAppWith(Options{}, ss)
			_, cmd := send(t, a, c.msg)
			if got := hasQuit(cmd); got != c.quit {
				t.Errorf("why: %s\nquit after %s = %v, want %v", c.why, c.name, got, c.quit)
			}
		})
	}
}

func TestOtherKeysGoToActiveScreenOnly(t *testing.T) {
	t.Parallel()
	ss, fs := fakes(wantTitles...)
	a := newAppWith(Options{Start: ScreenTree}, ss)
	_, _ = send(t, a, keyX)

	for i, f := range fs {
		got := f.msgs()
		if ScreenID(i) == ScreenTree {
			if diff := cmp.Diff([]tea.Msg{keyX}, got); diff != "" {
				t.Errorf("why: unbound keys reach the active screen (SPEC §8.4)\nactive screen messages (-want +got):\n%s", diff)
			}

			continue
		}
		if len(got) != 0 {
			t.Errorf("why: inactive screens get no key presses (SPEC §8.4)\n%s received %v", f.title, got)
		}
	}
}

type tickMsg struct{ N int }

func TestInputGoesToActiveScreenOnlyOtherMessagesToAll(t *testing.T) {
	t.Parallel()
	table := []struct {
		name  string
		msg   tea.Msg
		toAll bool
		why   string
	}{
		{"key press", keyX, false, "SPEC §8.4: keys are for the active screen"},
		{"key release", tea.KeyReleaseMsg{Code: 'x'}, false, "user input is for the active screen"},
		{"mouse click", tea.MouseClickMsg{X: 1, Y: 1, Button: tea.MouseLeft}, false, "user input is for the active screen"},
		{"paste", tea.PasteMsg{Content: "x"}, false, "user input is for the active screen"},
		{"paste start", tea.PasteStartMsg{}, false, "user input is for the active screen"},
		{"paste end", tea.PasteEndMsg{}, false, "user input is for the active screen"},
		{"tick", tickMsg{N: 1}, true, "a spinner tick chain of an inactive screen must not break"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ss, fs := fakes(wantTitles...)
			a := newAppWith(Options{Start: ScreenProfiles}, ss)
			_, _ = send(t, a, c.msg)

			for i, f := range fs {
				want := c.toAll || ScreenID(i) == ScreenProfiles
				got := f.msgs()
				if want {
					if diff := cmp.Diff([]tea.Msg{c.msg}, got); diff != "" {
						t.Errorf("why: %s\n%s messages (-want +got):\n%s", c.why, f.title, diff)
					}

					continue
				}
				if len(got) != 0 {
					t.Errorf("why: %s\n%s received %v, want nothing", c.why, f.title, got)
				}
			}
		})
	}
}

func TestWindowSizeReachesAllScreens(t *testing.T) {
	t.Parallel()
	ss, fs := fakes(wantTitles...)
	a := newAppWith(Options{Start: ScreenJob}, ss)
	msg := tea.WindowSizeMsg{Width: 101, Height: 37}
	a, _ = send(t, a, msg)

	if a.width != 101 || a.height != 37 {
		t.Errorf("why: the root keeps the terminal size for View (SPEC §8.1)\nsize = %dx%d, want 101x37", a.width, a.height)
	}
	for _, f := range fs {
		if diff := cmp.Diff([]tea.Msg{msg}, f.msgs()); diff != "" {
			t.Errorf("why: a screen opened later must already know the size (SPEC §8.1)\n%s messages (-want +got):\n%s", f.title, diff)
		}
	}
}

func TestEventReachesAllScreensAndRearms(t *testing.T) {
	t.Parallel()
	ch := make(chan events.Event, 1)
	ss, fs := fakes(wantTitles...)
	a := newAppWith(Options{Start: ScreenInput, Events: ch}, ss)

	first := events.Event{Schema: events.Schema, Type: events.TypeRunStarted}
	second := events.Event{Schema: events.Schema, Type: events.TypeChecksFinished}
	ch <- second

	_, cmd := send(t, a, eventMsg{first})
	for _, f := range fs {
		if diff := cmp.Diff([]tea.Msg{eventMsg{first}}, f.msgs()); diff != "" {
			t.Errorf("why: every screen follows the event stream, active or not (SPEC §8.1)\n%s messages (-want +got):\n%s", f.title, diff)
		}
	}

	var got []tea.Msg
	for _, m := range collect(cmd, time.Second) {
		if _, ok := m.(eventMsg); ok {
			got = append(got, m)
		}
	}
	if diff := cmp.Diff([]tea.Msg{eventMsg{second}}, got); diff != "" {
		t.Errorf("why: the model re-arms the channel read after each event (SPEC §8.1)\nre-armed messages (-want +got):\n%s", diff)
	}
}

func TestClosedEventChannelKeepsProgramAlive(t *testing.T) {
	t.Parallel()
	ch := make(chan events.Event)
	close(ch)
	ss, _ := fakes(wantTitles...)
	a := newAppWith(Options{Events: ch}, ss)

	if hasQuit(a.Init()) {
		t.Error("why: a finished event stream leaves the screens open (SPEC §8.4)\nInit produced QuitMsg on a closed channel")
	}
	_, cmd := send(t, a, eventMsg{events.Event{Type: events.TypeRunStarted}})
	if hasQuit(cmd) {
		t.Error("why: a finished event stream leaves the screens open (SPEC §8.4)\nUpdate produced QuitMsg on a closed channel")
	}
}

func TestNilEventsAllowed(t *testing.T) {
	t.Parallel()
	a := newApp(Options{})
	if got := collect(a.Init(), 100*time.Millisecond); len(got) != 0 {
		t.Errorf("why: Events may be nil (tui.Options contract)\nInit produced %v", got)
	}
	_, cmd := send(t, a, eventMsg{events.Event{Type: events.TypeRunStarted}})
	if hasQuit(cmd) {
		t.Error("why: Events may be nil (tui.Options contract)\nUpdate produced QuitMsg")
	}
}

func TestKeybindingsUniquePerScreen(t *testing.T) {
	t.Parallel()
	a := newApp(Options{})
	for _, s := range a.screens {
		if dup := duplicateKeys(a.globalKeys(), s.Keys()); len(dup) != 0 {
			t.Errorf("why: no keybinding is declared twice within a screen (SPEC §8.4)\n%s declares %v twice", s.Title(), dup)
		}
	}

	global := map[string]bool{}
	for _, b := range a.globalKeys() {
		for _, k := range b.Keys() {
			global[k] = true
		}
	}
	for _, want := range []string{"tab", "shift+tab", "q"} {
		if !global[want] {
			t.Errorf("why: SPEC §8.4 binds tab, shift+tab and q globally\nglobalKeys lacks %q", want)
		}
	}
}

func TestDuplicateKeyHelperCatchesClash(t *testing.T) {
	t.Parallel()
	a := newApp(Options{})
	clash := &fakeScreen{title: "Clash", keys: []key.Binding{key.NewBinding(key.WithKeys("tab"))}}
	twice := &fakeScreen{title: "Twice", keys: []key.Binding{
		key.NewBinding(key.WithKeys("x")), key.NewBinding(key.WithKeys("x")),
	}}

	if diff := cmp.Diff([]string{"tab"}, duplicateKeys(a.globalKeys(), clash.Keys())); diff != "" {
		t.Errorf("why: the table guard must catch a screen key that shadows a global one (SPEC §8.4)\nduplicates (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"x"}, duplicateKeys(a.globalKeys(), twice.Keys())); diff != "" {
		t.Errorf("why: the table guard must catch a key declared twice on one screen (SPEC §8.4)\nduplicates (-want +got):\n%s", diff)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.b.String()
}

func startRun(t *testing.T, opts Options) (*io.PipeWriter, context.CancelFunc, <-chan error, *syncBuffer) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, in, out, opts) }()
	t.Cleanup(func() {
		cancel()
		_ = keys.Close()
	})

	return keys, cancel, done, out
}

func waitDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the program is still running 10s after the exit request")

		return nil
	}
}

func TestViewShowsActiveTitleAndKeyHints(t *testing.T) {
	t.Parallel()
	for i, title := range wantTitles {
		a := newApp(Options{Start: ScreenID(i)})
		a, _ = send(t, a, tea.WindowSizeMsg{Width: 300, Height: 24})
		got := a.View().Content
		if strings.Contains(got, "not implemented") {
			t.Errorf("why: every screen is implemented (ADR-0282, ADR-0278, ADR-0324)\nView = %q, want no placeholder text", got)
		}
		for _, name := range wantTitles {
			if !strings.Contains(got, name) {
				t.Errorf("why: the tab bar lists all six screens (SPEC §8.1)\nStart=%s View lacks tab %q", title, name)
			}
		}
		for _, hint := range []string{"tab", "shift+tab", "q"} {
			if !strings.Contains(got, hint) {
				t.Errorf("why: global keys are shown in the footer (SPEC §8.4)\nStart=%s View lacks hint %q", title, hint)
			}
		}
	}
}

func TestRunTabThenQ(t *testing.T) {
	t.Parallel()
	keys, _, done, out := startRun(t, Options{Start: ScreenTree})
	defer func() {
		if got := out.String(); got == "" {
			t.Error("why: the program draws to its output (SPEC §8.1)\nRun wrote nothing")
		}
	}()

	if _, err := keys.Write([]byte{'\t'}); err != nil {
		t.Fatalf("writing tab: %v", err)
	}
	if _, err := keys.Write([]byte("q")); err != nil {
		t.Fatalf("writing q: %v", err)
	}
	if err := waitDone(t, done); err != nil {
		t.Errorf("why: SPEC §8.4 binds q to quit\nRun after tab, q = %v, want nil", err)
	}
}

func TestRunStaysOpenOnOtherKeys(t *testing.T) {
	t.Parallel()
	keys, cancel, done, _ := startRun(t, Options{})

	if _, err := keys.Write([]byte("x")); err != nil {
		t.Fatalf("writing x: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("why: only q and Ctrl-C quit (SPEC §8.4)\nRun closed with %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	cancel()
	if err := waitDone(t, done); err != nil {
		t.Errorf("why: a program stopped by its parent context ends without an error\nRun after cancel = %v, want nil", err)
	}
}

func TestRunEndsOnCtrlC(t *testing.T) {
	t.Parallel()
	keys, _, done, _ := startRun(t, Options{})

	if _, err := keys.Write([]byte{0x03}); err != nil {
		t.Fatalf("writing ctrl+c: %v", err)
	}
	if err := waitDone(t, done); err != nil {
		t.Errorf("why: SPEC §8.4 binds Ctrl-C to quit, the program takes it as a key\nRun after ctrl+c = %v, want nil", err)
	}
}

func TestRunCancelledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	in, keys := io.Pipe()
	t.Cleanup(func() { _ = keys.Close() })

	done := make(chan error, 1)
	go func() { done <- Run(ctx, in, &syncBuffer{}, Options{}) }()
	if err := waitDone(t, done); err != nil {
		t.Errorf("why: a cancelled parent context closes the screen, the cancellation belongs to the run\nRun = %v, want nil", err)
	}
}

func TestRunRejectsStartOutOfRange(t *testing.T) {
	t.Parallel()
	for _, start := range []ScreenID{-1, ScreenRun + 1, 100} {
		in, keys := io.Pipe()
		out := &syncBuffer{}
		err := Run(context.Background(), in, out, Options{Start: start})
		_ = keys.Close()
		if err == nil {
			t.Errorf("why: Options.Start outside the six screens is a caller bug (SPEC §8.1)\nRun(Start=%d) = nil, want an error", start)
		}
		if got := out.String(); got != "" {
			t.Errorf("why: a rejected Start launches nothing (SPEC §8.1)\nRun(Start=%d) wrote %q", start, got)
		}
	}
}
