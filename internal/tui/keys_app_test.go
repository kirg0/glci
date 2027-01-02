package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"
)

var sgrRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripSGR(s string) string { return sgrRE.ReplaceAllString(s, "") }

func letter(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Text: string(r)} }

var (
	keyI    = letter('i')
	keyHelp = letter('?')
)

func footerOf(a app) string {
	lines := strings.Split(stripSGR(a.View().Content), "\n")

	return lines[len(lines)-1]
}

func bodyOf(a app) []string {
	lines := strings.Split(stripSGR(a.View().Content), "\n")

	return lines[1 : len(lines)-1]
}

func sizedApp(t *testing.T, a app, w, h int) app {
	t.Helper()
	a, _ = send(t, a, tea.WindowSizeMsg{Width: w, Height: h})

	return a
}

func fakeApp(start ScreenID) (app, []*fakeScreen) {
	ss, fs := fakes(wantTitles...)

	return newAppWith(Options{Start: start}, ss), fs
}

func formApp(t *testing.T) app {
	t.Helper()
	a := newApp(Options{Start: ScreenInput})
	a, _ = send(t, a, eventMsg{valueField("A", "zzz.a1", "block", "zzz-label")})

	return sizedApp(t, a, 100, 40)
}

func TestIOpensInputFromEveryOtherScreen(t *testing.T) {
	t.Parallel()
	for i, title := range wantTitles {
		if ScreenID(i) == ScreenInput {
			continue
		}
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			a, fs := fakeApp(ScreenID(i))
			a, cmd := send(t, a, keyI)
			if a.active != ScreenInput {
				t.Errorf("why: SPEC §8.4 i fills the gaps from any screen\nStart=%s active = %d, want %d", title, a.active, ScreenInput)
			}
			if hasQuit(cmd) {
				t.Errorf("why: i is no quit\nUpdate produced QuitMsg")
			}
			for _, f := range fs {
				if got := f.msgs(); len(got) != 0 {
					t.Errorf("why: a global key is the app's, not the screen's\n%s received %v", f.title, got)
				}
			}
		})
	}
}

func TestIOnInputScreenSwitchesNowhere(t *testing.T) {
	t.Parallel()
	a, fs := fakeApp(ScreenInput)
	a, cmd := send(t, a, keyI)
	if a.active != ScreenInput || hasQuit(cmd) {
		t.Errorf("why: i on the Input screen switches nowhere\nactive = %d, want %d", a.active, ScreenInput)
	}
	if got := fs[ScreenInput].msgs(); len(got) > 1 {
		t.Errorf("why: one key press is at most one message to the screen\nscreen received %v", got)
	}
	if a.helpOpen || a.notice != "" {
		t.Errorf("why: i on Input leaves help and notice alone\nhelpOpen = %v, notice = %q", a.helpOpen, a.notice)
	}
}

func msgStrings(msgs []tea.Msg) []string {
	var out []string
	for _, m := range msgs {
		if k, ok := m.(tea.KeyPressMsg); ok {
			out = append(out, k.String())
		} else {
			out = append(out, "?other")
		}
	}

	return out
}

func TestHelpOpensAndCloses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		close tea.KeyPressMsg
	}{
		{"question mark again", keyHelp},
		{"esc", keyEsc},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, fs := fakeApp(ScreenTree)
			a = sizedApp(t, a, 80, 20)
			before := len(fs[ScreenTree].msgs())
			a, _ = send(t, a, keyHelp)
			if !a.helpOpen || a.helpTop != 0 {
				t.Fatalf("why: SPEC §8.4 ? opens help\nhelpOpen = %v, helpTop = %d", a.helpOpen, a.helpTop)
			}
			if got := footerOf(a); got != "↑/k scroll up · ↓/j scroll down · ?/esc close help · q quit" {
				t.Errorf("why: the help footer lists the help keys\nfooter = %q", got)
			}
			a, _ = send(t, a, tc.close)
			if a.helpOpen {
				t.Errorf("why: SPEC §8.4 ? and esc close help\nhelpOpen after %s = true", tc.name)
			}
			if got := len(fs[ScreenTree].msgs()); got != before {
				t.Errorf("why: opening and closing help is the app's business\nscreen got %d messages besides the size", got-before)
			}
			if a.active != ScreenTree {
				t.Errorf("why: help does not change the screen\nactive = %d", a.active)
			}
		})
	}
}

func TestHelpReopensFromTheTop(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenChecks}), 80, 8)
	a, _ = send(t, a, keyHelp)
	a, _ = send(t, a, keyDown)
	a, _ = send(t, a, keyDown)
	if a.helpTop != 2 {
		t.Fatalf("helpTop = %d after two downs, want 2", a.helpTop)
	}
	a, _ = send(t, a, keyEsc)
	a, _ = send(t, a, keyHelp)
	if a.helpTop != 0 {
		t.Errorf("why: reopened help starts at the top\nhelpTop = %d", a.helpTop)
	}
}

func TestQuitWorksWithHelpOpen(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenJob}), 80, 20)
	a, _ = send(t, a, keyHelp)
	_, cmd := send(t, a, keyQ)
	if !hasQuit(cmd) {
		t.Errorf("why: SPEC §8.4 q quits, help open or not")
	}
}

func TestCtrlCQuitsOnEveryScreen(t *testing.T) {
	t.Parallel()
	screens := []ScreenID{ScreenChecks, ScreenInput, ScreenTree, ScreenJob, ScreenProfiles, ScreenRun}
	for _, start := range screens {
		for _, open := range []bool{false, true} {
			a := sizedApp(t, newApp(Options{Start: start}), 80, 20)
			if open {
				a, _ = send(t, a, keyHelp)
			}
			_, cmd := send(t, a, keyCtrlC)
			if !hasQuit(cmd) {
				t.Errorf("why: SPEC §8.4 binds Ctrl-C as the second name of q\nscreen %d, helpOpen = %v: no quit", start, open)
			}
		}
	}
}

func TestCtrlCQuitsWhileTypingInAField(t *testing.T) {
	t.Parallel()
	a := newApp(Options{Start: ScreenInput})
	a, _ = send(t, a, eventMsg{valueField("A", "zzz.a1", "block", "zzz-label")})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 100, Height: 40})
	a, _ = send(t, a, keyEnter)
	if !a.capturing() {
		t.Fatal("setup: Enter on a value field must start typing")
	}
	if _, cmd := send(t, a, keyQ); hasQuit(cmd) {
		t.Fatal("control run: q is a letter while typing")
	}
	if _, cmd := send(t, a, keyCtrlC); !hasQuit(cmd) {
		t.Error("why: Ctrl-C acts before the field takes the key (SPEC §8.4)\nno quit while typing")
	}
}

func TestHelpSwallowsOtherKeys(t *testing.T) {
	t.Parallel()
	keys := []tea.KeyPressMsg{
		keyTab, keyShiftTab, keyI, keyX, letter('r'), letter('R'), letter('c'), letter('f'), letter('/'),
		keyEnter, letter('v'), letter('['), letter(']'), letter('o'), letter('e'), letter('z'),
		{Code: tea.KeyLeft}, {Code: tea.KeyRight}, letter('h'), letter('l'),
	}
	for _, k := range keys {
		t.Run(k.String(), func(t *testing.T) {
			t.Parallel()
			a, fs := fakeApp(ScreenTree)
			a = sizedApp(t, a, 80, 20)
			a, _ = send(t, a, keyHelp)
			a, cmd := send(t, a, k)
			if hasQuit(cmd) {
				t.Errorf("why: only q quits\n%s quit", k.String())
			}
			if !a.helpOpen || a.active != ScreenTree || a.notice != "" || a.helpTop != 0 {
				t.Errorf("why: with help open the other keys do nothing\nafter %s: helpOpen = %v, active = %d, notice = %q, helpTop = %d", k.String(), a.helpOpen, a.active, a.notice, a.helpTop)
			}
			for _, f := range fs {
				for _, m := range f.msgs() {
					if _, isKey := m.(tea.KeyPressMsg); isKey {
						t.Errorf("why: with help open no key reaches a screen\n%s received %v", f.title, m)
					}
				}
			}
		})
	}
}

func TestHelpScrollClamps(t *testing.T) {
	t.Parallel()
	const total, room = 15, 6
	a := sizedApp(t, newApp(Options{Start: ScreenChecks}), 80, room+2)
	a, _ = send(t, a, keyHelp)
	if got := len(a.helpLines()); got != total {
		t.Fatalf("the Checks help holds %d lines, want %d", got, total)
	}
	last := total - room

	steps := []struct {
		name string
		msg  tea.KeyPressMsg
		want int
	}{
		{"up at the top", keyUp, 0},
		{"k at the top", keyK, 0},
		{"down", keyDown, 1},
		{"j", keyJ, 2},
		{"down", keyDown, 3},
		{"k", keyK, 2},
		{"up", keyUp, 1},
	}
	for _, s := range steps {
		a, _ = send(t, a, s.msg)
		if a.helpTop != s.want {
			t.Errorf("why: help scrolls by one line within [0, %d]\nafter %s: helpTop = %d, want %d", last, s.name, a.helpTop, s.want)
		}
	}
	for range total * 2 {
		a, _ = send(t, a, keyDown)
	}
	if a.helpTop != last {
		t.Errorf("why: scrolling stops at the last page\nhelpTop = %d, want %d", a.helpTop, last)
	}
	if diff := cmp.Diff(checksHelp[last:], bodyOf(a)); diff != "" {
		t.Errorf("why: the last page shows the last %d lines (-want +got):\n%s", room, diff)
	}
	a, _ = send(t, a, keyJ)
	if a.helpTop != last {
		t.Errorf("why: no scrolling past the end\nhelpTop = %d, want %d", a.helpTop, last)
	}
	a, _ = send(t, a, keyUp)
	if a.helpTop != last-1 {
		t.Errorf("why: scrolling back from the end is one line\nhelpTop = %d, want %d", a.helpTop, last-1)
	}
	for range total * 2 {
		a, _ = send(t, a, keyUp)
	}
	if a.helpTop != 0 {
		t.Errorf("why: scrolling stops at the top\nhelpTop = %d", a.helpTop)
	}
	if diff := cmp.Diff(checksHelp[:room], bodyOf(a)); diff != "" {
		t.Errorf("why: the first page shows the first %d lines (-want +got):\n%s", room, diff)
	}
}

func TestHelpViewFollowsWindowSize(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenChecks}), 80, 8)
	a, _ = send(t, a, keyHelp)
	for range 20 {
		a, _ = send(t, a, keyDown)
	}
	tall := sizedApp(t, a, 80, 40)
	if diff := cmp.Diff(checksHelp, bodyOf(tall)); diff != "" {
		t.Errorf("why: a window taller than the help shows all of it from the top (-want +got):\n%s", diff)
	}
	short := sizedApp(t, a, 80, 3)
	if diff := cmp.Diff(checksHelp[9:10], bodyOf(short)); diff != "" {
		t.Errorf("why: a shorter window keeps the scroll position (line 9 after scrolling to the end of a six-line body) (-want +got):\n%s", diff)
	}
	if got := footerOf(short); got != "↑/k scroll up · ↓/j scroll down · ?/esc close help · q quit" {
		t.Errorf("why: the footer survives the smallest body\nfooter = %q", got)
	}
}

func TestHelpViewClipsToWidth(t *testing.T) {
	t.Parallel()
	const width = 12
	a := sizedApp(t, newApp(Options{Start: ScreenChecks}), width, 40)
	a, _ = send(t, a, keyHelp)
	body := bodyOf(a)
	if len(body) != len(checksHelp) {
		t.Fatalf("body has %d lines, want %d", len(body), len(checksHelp))
	}
	clipped := false
	for i, l := range body {
		runes := []rune(checksHelp[i])
		want := checksHelp[i]
		if len(runes) > width {
			want = string(runes[:width])
			clipped = true
		}
		if l != want {
			t.Errorf("why: help lines are cut at the window width, not wrapped\nline %d = %q, want %q", i, l, want)
		}
	}
	if !clipped {
		t.Error("no line was longer than the width: the test proves nothing")
	}
}

func TestPendingKeysGiveNoticeOnEveryScreen(t *testing.T) {
	t.Parallel()
	pending := []struct {
		label string
		msg   tea.KeyPressMsg
	}{
		{"r", letter('r')}, {"R", letter('R')}, {"/", letter('/')},
	}
	for _, p := range pending {
		if p.msg.String() != p.label {
			t.Fatalf("the test message for %q reads as %q", p.label, p.msg.String())
		}
	}
	for i, title := range wantTitles {
		for _, p := range pending {
			t.Run(title+"/"+p.label, func(t *testing.T) {
				t.Parallel()
				a, fs := fakeApp(ScreenID(i))
				a = sizedApp(t, a, 80, 20)
				a, cmd := send(t, a, p.msg)
				want := `key "` + p.label + `" is not implemented in this release`
				if a.notice != want {
					t.Errorf("why: SPEC §8.4 keys without a feature give a notice (ADR-0287)\nnotice = %q, want %q", a.notice, want)
				}
				if got := footerOf(a); got != want {
					t.Errorf("why: the notice replaces the hint line\nfooter = %q, want %q", got, want)
				}
				if hasQuit(cmd) || a.helpOpen || a.active != ScreenID(i) {
					t.Errorf("why: a notice changes nothing else\nhelpOpen = %v, active = %d", a.helpOpen, a.active)
				}
				for _, f := range fs {
					for _, m := range f.msgs() {
						if _, isKey := m.(tea.KeyPressMsg); isKey {
							t.Errorf("why: a swallowed key does not reach the screen\n%s received %v", f.title, m)
						}
					}
				}

				a, _ = send(t, a, keyX)
				if a.notice != "" {
					t.Errorf("why: the next key clears the notice\nnotice = %q", a.notice)
				}
				if got := footerOf(a); strings.Contains(got, "not implemented") || !strings.Contains(got, "? help · q quit") {
					t.Errorf("why: after the next key the hints return\nfooter = %q", got)
				}
			})
		}
	}
}

func TestNoticeIsClearedByAnyKey(t *testing.T) {
	t.Parallel()
	for _, k := range []tea.KeyPressMsg{keyTab, keyHelp, keyI, keyQ, keyEsc, letter('r'), keyDown} {
		t.Run(k.String(), func(t *testing.T) {
			t.Parallel()
			a := sizedApp(t, newApp(Options{Start: ScreenTree}), 80, 20)
			a, _ = send(t, a, letter('/'))
			if a.notice == "" {
				t.Fatal("no notice after /")
			}
			a, _ = send(t, a, k)
			if k.String() == "r" {
				if a.notice != `key "r" is not implemented in this release` {
					t.Errorf("why: a second pending key replaces the notice\nnotice = %q", a.notice)
				}

				return
			}
			if a.notice != "" {
				t.Errorf("why: any key clears the notice\nnotice after %s = %q", k.String(), a.notice)
			}
		})
	}
}

func TestPendingKeyDeclaredByScreenGoesThrough(t *testing.T) {
	t.Parallel()
	ss, fs := fakes(wantTitles...)
	fs[ScreenTree].keys = []key.Binding{key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "zzz run"))}
	a := newAppWith(Options{Start: ScreenTree}, ss)
	control := newAppWith(Options{Start: ScreenTree}, func() []screen { s, _ := fakes(wantTitles...); return s }())

	a, _ = send(t, a, letter('r'))
	if a.notice != "" {
		t.Errorf("why: a screen that declares the key owns it\nnotice = %q", a.notice)
	}
	if diff := cmp.Diff([]string{"r"}, msgStrings(fs[ScreenTree].msgs())); diff != "" {
		t.Errorf("why: the declaring screen gets the key (-want +got):\n%s", diff)
	}
	control, _ = send(t, control, letter('r'))
	if control.notice == "" {
		t.Error("why: control run, the same key on a screen that does not declare it gives the notice\nnotice is empty")
	}
}

func TestForeignKeyIsSilent(t *testing.T) {
	t.Parallel()
	for _, k := range []tea.KeyPressMsg{letter('z'), letter('1'), keyEsc} {
		t.Run(k.String(), func(t *testing.T) {
			t.Parallel()
			a, fs := fakeApp(ScreenJob)
			a, cmd := send(t, a, k)
			if a.notice != "" || a.helpOpen || a.active != ScreenJob || hasQuit(cmd) {
				t.Errorf("why: a key nothing binds does nothing and says nothing\nnotice = %q, helpOpen = %v, active = %d", a.notice, a.helpOpen, a.active)
			}
			if diff := cmp.Diff([]string{k.String()}, msgStrings(fs[ScreenJob].msgs())); diff != "" {
				t.Errorf("why: the active screen still gets it (-want +got):\n%s", diff)
			}
		})
	}
}

func TestEnterAndEOnTreeAreSilent(t *testing.T) {
	t.Parallel()
	for _, k := range []tea.KeyPressMsg{keyEnter, keyE} {
		t.Run(k.String(), func(t *testing.T) {
			t.Parallel()
			a := sizedApp(t, newApp(Options{Start: ScreenTree}), 80, 20)
			before := a.View().Content
			a, _ = send(t, a, k)
			if a.notice != "" || a.active != ScreenTree || a.helpOpen {
				t.Errorf("why: enter and e are implemented keys, a screen that has no use for them stays silent\nnotice = %q, active = %d", a.notice, a.active)
			}
			if after := a.View().Content; after != before {
				t.Errorf("why: nothing to open on an empty Tree\nview changed:\n%s\n---\n%s", before, after)
			}
		})
	}
}

func TestEnterAndEOpenTheInputField(t *testing.T) {
	t.Parallel()
	for _, k := range []tea.KeyPressMsg{keyEnter, keyE} {
		t.Run(k.String(), func(t *testing.T) {
			t.Parallel()
			a := formApp(t)
			if a.capturing() {
				t.Fatal("the form captures before any key")
			}
			a, _ = send(t, a, k)
			if !a.capturing() || a.notice != "" {
				t.Errorf("why: SPEC §8.4 enter and e open the field\ncapturing = %v, notice = %q", a.capturing(), a.notice)
			}
			if got := footerOf(a); got != "tab/enter next field · shift+tab previous field · esc done" {
				t.Errorf("why: while editing the footer lists the field keys\nfooter = %q", got)
			}
		})
	}
}

func TestCapturingInputKeepsAppKeysInTheField(t *testing.T) {
	t.Parallel()
	a := formApp(t)
	a, _ = send(t, a, keyEnter)
	typed := "zz?iqrRcf/zz"
	for _, r := range typed {
		var cmd tea.Cmd
		a, cmd = send(t, a, letter(r))
		if hasQuit(cmd) || a.helpOpen || a.notice != "" || a.active != ScreenInput || !a.capturing() {
			t.Fatalf("why: ADR-0278: while typing every character is text\nafter %q: quit = %v, helpOpen = %v, notice = %q, active = %d, capturing = %v", r, hasQuit(cmd), a.helpOpen, a.notice, a.active, a.capturing())
		}
	}
	if view := a.View().Content; !strings.Contains(view, typed) {
		t.Errorf("why: ADR-0278: the typed text lands in the field\nview:\n%s", view)
	}

	a, _ = send(t, a, keyEsc)
	if a.capturing() {
		t.Fatal("esc leaves the field")
	}
	a, _ = send(t, a, keyHelp)
	if !a.helpOpen {
		t.Errorf("why: after esc the global ? works again (control run of the capture test)")
	}
}

func TestFooterLines(t *testing.T) {
	t.Parallel()
	const globals = "tab next screen · shift+tab previous screen · i input · ? help · q quit"
	cases := []struct {
		screen ScreenID
		want   string
	}{
		{ScreenChecks, "f problems only · " + globals},
		{ScreenInput, "tab next screen · shift+tab previous screen · ? help · q quit"},
		{ScreenTree, "↑/k up · ↓/j down · v toggle view · " + globals},
		{ScreenJob, "←/h previous tab · →/l next tab · o log · ↑/k up · ↓/j down · " + globals},
		{ScreenProfiles, "←/h previous profile · →/l next profile · p select profile · m matrix · d diff · ↑/k scroll up · ↓/j scroll down · " + globals},
		{ScreenRun, globals},
	}
	for _, tc := range cases {
		t.Run(wantTitles[tc.screen], func(t *testing.T) {
			t.Parallel()
			a := sizedApp(t, newApp(Options{Start: tc.screen}), 300, 24)
			if got := footerOf(a); got != tc.want {
				t.Errorf("why: SPEC §8.4 the footer shows the keys of the active screen and the global ones\nfooter = %q\nwant     %q", got, tc.want)
			}
			if got, again := a.View().Content, a.View().Content; got != again {
				t.Errorf("why: View is deterministic\ntwo renders differ")
			}
		})
	}
}

func TestFooterKeepsHelpAndQuitOnANarrowTerminal(t *testing.T) {
	t.Parallel()
	const pinned = "? help · q quit"
	for i, title := range wantTitles {
		for _, width := range []int{1, 15, 40, 80, 100, 120, 160, 300} {
			t.Run(fmt.Sprintf("%s %d", title, width), func(t *testing.T) {
				t.Parallel()
				full := footerOf(sizedApp(t, newApp(Options{Start: ScreenID(i)}), 1000, 24))
				got := footerOf(sizedApp(t, newApp(Options{Start: ScreenID(i)}), width, 24))
				if !strings.HasSuffix(got, pinned) {
					t.Errorf("why: ADR-0472 D12 help and quit stay at any width\nfooter = %q", got)
				}
				if w := lipgloss.Width(got); w > max(width, lipgloss.Width(pinned)) {
					t.Errorf("why: ADR-0472 D12 a hint that does not fit is dropped whole\nfooter is %d wide on a terminal of %d: %q", w, width, got)
				}
				if kept := strings.TrimSuffix(got, pinned); !strings.HasPrefix(full, kept) {
					t.Errorf("why: ADR-0472 D12 the hints before them are dropped from the end\nfooter = %q\nfull     %q", got, full)
				}
			})
		}
	}
}
