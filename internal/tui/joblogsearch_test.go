package tui

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

var (
	keySlash  = letter('/')
	keyNMatch = letter('n')
	keyPMatch = letter('N')
	keyError  = letter('E')

	paramSGR = regexp.MustCompile("\x1b\\[([0-9;]*)m")
)

func typedText(text string) []tea.Msg {
	var out []tea.Msg
	for _, r := range text {
		if r == ' ' {
			out = append(out, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})

			continue
		}
		out = append(out, letter(r))
	}

	return out
}

func searchLog(t *testing.T, s screen, query string) screen {
	t.Helper()
	msgs := append([]tea.Msg{keySlash}, typedText(query)...)
	s, _ = drive(t, s, append(msgs, keyEnter)...)

	return s
}

func bottomOf(s screen, width, height int) string {
	rows := logRows(s, width, height)

	return rows[len(rows)-1]
}

func markedRows(rows []string) []string {
	var out []string
	for _, r := range rows {
		if strings.HasPrefix(r, "> ") {
			out = append(out, r)
		}
	}

	return out
}

func styled(line string) (reversed, red string) {
	var rev, isRed bool
	var revOut, redOut strings.Builder
	emit := func(text string) {
		for _, r := range ansi.Strip(text) {
			switch {
			case rev:
				revOut.WriteRune(r)
			case isRed:
				redOut.WriteRune(r)
			}
		}
	}
	at := 0
	for _, m := range paramSGR.FindAllStringSubmatchIndex(line, -1) {
		emit(line[at:m[0]])
		for _, p := range strings.Split(line[m[2]:m[3]], ";") {
			switch p {
			case "", "0":
				rev, isRed = false, false
			case "7":
				rev = true
			case "27":
				rev = false
			case "31":
				isRed = true
			case "39":
				isRed = false
			}
		}
		at = m[1]
	}
	emit(line[at:])

	return revOut.String(), redOut.String()
}

func TestStyledReadsTheLine(t *testing.T) {
	t.Parallel()
	rev, red := styled("a\x1b[31mb\x1b[7mc\x1b[27md\x1b[me")
	if rev != "c" || red != "bd" {
		t.Errorf("the helper is wrong: reversed = %q, red = %q", rev, red)
	}
}

func TestJobLogSearchMatching(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		lines []string
		query string
		want  string
		why   string
	}{
		{"case", []string{"Timeout here", "TIMEOUT", "other"}, "timeout", `search "timeout": match 1/2`, "ADR-0473 D6: no case"},
		{"cyrillic case", []string{"\u041e\u0428\u0418\u0411\u041a\u0410 \u0441\u0435\u0442\u0438", "\u043e\u0448\u0438\u0431\u043a\u0430", "\u043e\u043a"}, "\u041e\u0448\u0438\u0431\u043a\u0430", "search \"\u041e\u0448\u0438\u0431\u043a\u0430\": match 1/2", "ADR-0473 D6: no case beyond ASCII"},
		{"regexp characters", []string{"aXb[", "x a.b[ y"}, "a.b[", `search "a.b[": match 1/1`, "ADR-0473 D6: the query is literal"},
		{"spaces", []string{"a b", "ab"}, "a b", `search "a b": match 1/1`, "ADR-0473 D6: a substring"},
		{"quote in the query", []string{`say "x"`}, `"x"`, `search "\"x\"": match 1/1`, "ADR-0473: the query goes through strconv.Quote"},
		{"split by SGR", []string{"er\x1b[31mror"}, "error", `search "error": match 1/1`, "ADR-0473 D3, D6: the visible text is searched"},
		{"the parameters of SGR", []string{"\x1b[32;1mgreen\x1b[0m"}, "32;1m", `search "32;1m": no match`, "ADR-0473 D6: escape sequences are not text"},
		{"twice in a line", []string{"foo x foo"}, "foo", `search "foo": match 1/1`, "ADR-0473 D6: the unit is a line"},
		{"behind a CR", []string{"hidden\rshown"}, "hidden", `search "hidden": no match`, "ADR-0473 D2: only what is seen is kept"},
		{"nothing", []string{"one"}, "zzz-none", `search "zzz-none": no match`, "ADR-0473: no match"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := searchLog(t, logFed(t, report.NoColor, 80, 20, logText(tt.lines...)), tt.query)
			if got := bottomOf(s, 80, 20); got != tt.want {
				t.Errorf("why: %s\nbottom line = %q, want %q", tt.why, got, tt.want)
			}
		})
	}
}

func TestJobLogSearchReadsTheLinesOfTheScreen(t *testing.T) {
	t.Parallel()
	evs := []events.Event{startedEvent("build"), endedEvent("build", "failed", 1, 1), startedEvent("build")}
	for query, want := range map[string]string{
		"finished": `search "finished": match 1/1`,
		"attempt":  `search "attempt": match 1/1`,
	} {
		s := searchLog(t, logFed(t, report.NoColor, 80, 20, evs...), query)
		if got := bottomOf(s, 80, 20); got != want {
			t.Errorf("why: ADR-0473 D1: the outcome and the divider are searched\nbottom = %q, want %q", got, want)
		}
	}
}

func TestJobLogSearchOnATinyScreen(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("构", 30) + "目标 needle " + strings.Repeat("x", 30)
	for _, width := range []int{1, 2, 3, 4, 7, 12} {
		for _, height := range []int{1, 2, 3, 4} {
			for _, query := range []string{"目标", "needle"} {
				s := searchLog(t, logFed(t, report.NoColor, width, height, logText(text, text, text)), query)
				s, _ = drive(t, s, keyNMatch, keyNMatch, keyPMatch, keyError, keyUp, keyDown, keySlash, letter('a'))
				for _, l := range strings.Split(s.View(width, height), "\n")[2:] {
					if w := lipgloss.Width(l); w > width {
						t.Errorf("why: SPEC §8.1 lines fit\nwidth %d, height %d, %q: %d columns: %q", width, height, query, w, l)
					}
				}
			}
		}
	}
}

func TestJobLogSearchHighlights(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		depth report.ColorDepth
		line  string
		query string
		rev   string
		red   string
		why   string
	}{
		{"both occurrences", report.NoColor, "foo x foo", "foo", "foofoo", "", "ADR-0473 D6: every occurrence is reversed, NO_COLOR keeps it"},
		{"colour outside the match stays", report.Color256, "\x1b[31mab foo cd foo ef\x1b[0m", "foo", "foofoo", "ab  cd  ef", "ADR-0473 D6: the colour of the line stays"},
		{"split by SGR", report.Color256, "x er\x1b[31mror y", "error", "error", " y", "ADR-0473 D6: the range is counted on the visible text"},
		{"wide and multibyte runes before", report.NoColor, "构建 \u0442\u0435\u0441\u0442 目标 end", "目标", "目标", "", "ADR-0473 D6: ranges are in cells, not bytes or runes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := searchLog(t, logFed(t, tt.depth, 80, 20, logText(tt.line)), tt.query)
			line := jobBody(s, 80, 20)[0]
			rev, red := styled(line)
			if rev != tt.rev {
				t.Errorf("why: %s\nreversed = %q, want %q\nline = %q", tt.why, rev, tt.rev, line)
			}
			if red != tt.red {
				t.Errorf("why: %s\nred outside the match = %q, want %q\nline = %q", tt.why, red, tt.red, line)
			}
		})
	}
}

func TestJobLogMatchesAreWalkedInACircle(t *testing.T) {
	t.Parallel()
	view := func(mark int) []string {
		rows := []string{"  hit 0", "  x", "  hit 1", "  y", "  hit 2"}
		rows[2*mark] = "> " + rows[2*mark][2:]

		return append(rows, `search "hit": match `+string(rune('1'+mark))+"/3")
	}
	s := searchLog(t, logFed(t, report.NoColor, 80, 20, logText("hit 0", "x", "hit 1", "y", "hit 2")), "hit")
	steps := []struct {
		name string
		key  tea.Msg
		mark int
	}{
		{"enter", nil, 0},
		{"n", keyNMatch, 1},
		{"n again", keyNMatch, 2},
		{"n wraps", keyNMatch, 0},
		{"N wraps", keyPMatch, 2},
		{"N", keyPMatch, 1},
	}
	for _, st := range steps {
		if st.key != nil {
			s, _ = drive(t, s, st.key)
		}
		if diff := cmp.Diff(view(st.mark), logRows(s, 80, 20)); diff != "" {
			t.Fatalf("why: ADR-0473 D7: n and N go round, the marked line has the gutter\nafter %s (-want +got):\n%s", st.name, diff)
		}
	}

	t.Run("one match", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, 80, 20, logText("a", "hit")), "hit")
		for _, k := range []tea.Msg{keyNMatch, keyNMatch, keyPMatch} {
			s, _ = drive(t, s, k)
			if diff := cmp.Diff([]string{"  a", "> hit", `search "hit": match 1/1`}, logRows(s, 80, 20)); diff != "" {
				t.Errorf("why: ADR-0473 D7: a single match stays\n(-want +got):\n%s", diff)
			}
		}
	})
}

func TestJobLogSearchJumps(t *testing.T) {
	t.Parallel()
	lines := logLines(0, 30)
	lines[2], lines[25], lines[28] = "hit a", "hit b", "hit c"
	const height, room = 11, 8
	opened := func(t *testing.T) screen {
		t.Helper()

		return logFed(t, report.NoColor, 80, height, logText(lines...))
	}

	t.Run("from the top visible line down, no scroll for a line on screen", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), repeat(keyUp, 3)...)
		s, _ = drive(t, s, keySlash)
		top := logRows(s, 80, height)[0]
		s, _ = drive(t, s, append(typedText("hit"), keyEnter)...)
		rows := logRows(s, 80, height)
		if diff := cmp.Diff([]string{"> hit b"}, markedRows(rows)); diff != "" {
			t.Errorf("why: ADR-0473 D7: the first match from the top visible line\n(-want +got):\n%s", diff)
		}
		if rows[0] != "  "+top {
			t.Errorf("why: ADR-0473 D7: a line on screen does not scroll\ntop = %q, want %q", rows[0], "  "+top)
		}
	})

	t.Run("wraps to the start and centres the line", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, opened(t), "hit a")
		rows := logRows(s, 80, height)
		at := slices.Index(rows, "> hit a")
		// The log has two lines above line 2, so the middle cannot be reached
		if at != 2 || rows[0] != "  l00" {
			t.Errorf("why: ADR-0473 D7: no match below, the search starts over\nrows = %q", rows)
		}
	})

	t.Run("a line off screen comes to the middle", func(t *testing.T) {
		t.Parallel()
		all := logLines(0, 40)
		all[20] = "hit mid"
		s := searchLog(t, logFed(t, report.NoColor, 80, height, logText(all...)), "hit")
		rows := logRows(s, 80, height)
		at := slices.Index(rows, "> hit mid")
		if at < room/2-1 || at > room/2+1 {
			t.Errorf("why: ADR-0473 D7: a line off screen stands in the middle\nrow %d of %d, rows = %q", at, room, rows)
		}
	})

	t.Run("N goes up from the marked line", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, opened(t), "hit")
		s, _ = drive(t, s, keyPMatch)
		if diff := cmp.Diff([]string{"> hit a"}, markedRows(logRows(s, 80, height))); diff != "" {
			t.Errorf("why: ADR-0473 D7: N is the previous match\n(-want +got):\n%s", diff)
		}
		if got, want := bottomOf(s, 80, height), `search "hit": match 1/3`; got != want {
			t.Errorf("bottom = %q, want %q", got, want)
		}
	})

	t.Run("n without a mark starts at the top visible line", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, opened(t), "hit")
		s, _ = drive(t, s, keyNMatch, keyO)
		if got := markedRows(logRows(s, 80, height)); got != nil {
			t.Fatalf("why: ADR-0473 D9: o drops the mark\nmarked = %q", got)
		}
		s, _ = drive(t, s, keyNMatch)
		if diff := cmp.Diff([]string{"> hit b"}, markedRows(logRows(s, 80, height))); diff != "" {
			t.Errorf("why: ADR-0473 D7: without a mark from the top visible line\n(-want +got):\n%s", diff)
		}
	})
}

func TestJobLogSearchTurnsFollowingOff(t *testing.T) {
	t.Parallel()
	lines := logLines(0, 30)
	lines[27], lines[29] = "error: hit one", "error: hit two"
	tests := []struct {
		name string
		do   func(t *testing.T, s screen) screen
	}{
		{"Enter", func(t *testing.T, s screen) screen { return searchLog(t, s, "hit") }},
		{"n", func(t *testing.T, s screen) screen {
			s = searchLog(t, s, "hit")
			s, _ = drive(t, s, keyO, keyNMatch)

			return s
		}},
		{"N", func(t *testing.T, s screen) screen {
			s = searchLog(t, s, "hit")
			s, _ = drive(t, s, keyO, keyPMatch)

			return s
		}},
		{"E", func(t *testing.T, s screen) screen {
			s, _ = drive(t, s, keyError)

			return s
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := tt.do(t, logFed(t, report.NoColor, 80, 10, logText(lines...)))
			if markedRows(logRows(s, 80, 10)) == nil {
				t.Fatalf("setup: no jump happened\nrows = %q", logRows(s, 80, 10))
			}
			s, _ = feed(t, s, logText("zzz-new"))
			if view := s.View(80, 10); strings.Contains(view, "zzz-new") {
				t.Errorf("why: ADR-0473 D7: a jump turns following off\nView:\n%s", view)
			}
		})
	}
}

func TestJobLogSearchWithoutAMatch(t *testing.T) {
	t.Parallel()

	t.Run("position stays", func(t *testing.T) {
		t.Parallel()
		s := logFed(t, report.NoColor, 80, 10, logText(logLines(0, 30)...))
		s, _ = drive(t, s, repeat(keyUp, 5)...)
		top := logRows(s, 80, 10)[0]
		s = searchLog(t, s, "zzz-none")
		rows := logRows(s, 80, 10)
		if rows[0] != top || markedRows(rows) != nil {
			t.Errorf("why: ADR-0473 D7: nothing moves without a match\nrows = %q, want top %q", rows, top)
		}
		s, _ = feed(t, s, logText("l30"))
		if got := logRows(s, 80, 10)[0]; got != top {
			t.Errorf("why: ADR-0473 D7: following stays off\ntop = %q, want %q", got, top)
		}
	})

	t.Run("following stays on, a late match is counted", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, 80, 10, logText(logLines(0, 30)...)), "zzz-late")
		s, _ = feed(t, s, logText("zzz-late"))
		rows := logRows(s, 80, 10)
		if diff := cmp.Diff([]string{"zzz-late", `search "zzz-late": match -/1`}, rows[len(rows)-2:]); diff != "" {
			t.Errorf("why: ADR-0473 D7, D8: the end is still followed and new lines are counted\n(-want +got):\n%s", diff)
		}
		s, _ = drive(t, s, keyNMatch)
		rows = logRows(s, 80, 10)
		if diff := cmp.Diff([]string{"> zzz-late", `search "zzz-late": match 1/1`}, rows[len(rows)-2:]); diff != "" {
			t.Errorf("why: ADR-0473 D7: n finds the late match\n(-want +got):\n%s", diff)
		}
	})

	t.Run("the mark is dropped", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, 80, 10, logText("hit", "x")), "hit")
		s = searchLog(t, s, "zzz-none")
		if diff := cmp.Diff([]string{"hit", "x", `search "zzz-none": no match`}, logRows(s, 80, 10)); diff != "" {
			t.Errorf("why: ADR-0473 D7: no match drops the mark\n(-want +got):\n%s", diff)
		}
	})

	t.Run("new lines keep the mark and raise the count", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, 80, 10, logText("hit one")), "hit")
		s, _ = feed(t, s, logText("hit two"))
		if diff := cmp.Diff([]string{"> hit one", "  hit two", `search "hit": match 1/2`}, logRows(s, 80, 10)); diff != "" {
			t.Errorf("why: ADR-0473 D8\n(-want +got):\n%s", diff)
		}
	})
}

func TestJobLogSearchInput(t *testing.T) {
	t.Parallel()
	opened := func(t *testing.T) screen {
		t.Helper()

		return searchLog(t, logFed(t, report.NoColor, 80, 20, logText("hit", "zzz")), "hit")
	}
	capturing := func(s screen) bool {
		c, ok := s.(capturer)

		return ok && c.Capturing()
	}
	held := []string{"> hit", "  zzz", `search "hit": match 1/1`}

	t.Run("the field opens empty", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), keySlash)
		if !capturing(s) {
			t.Fatal("why: ADR-0473 D5: / opens the field")
		}
		if got := bottomOf(s, 80, 20); strings.TrimSpace(got) != "/" {
			t.Errorf("why: ADR-0473 D5: the old query is not kept in the field\nbottom = %q", got)
		}
		s, _ = drive(t, s, append(typedText("zzz"), keyEnter)...)
		if capturing(s) {
			t.Error("why: ADR-0473 D5: Enter closes the field")
		}
		if got, want := bottomOf(s, 80, 20), `search "zzz": match 1/1`; got != want {
			t.Errorf("why: ADR-0473 D5\nbottom = %q, want %q", got, want)
		}
	})

	t.Run("Enter searches, typing does not", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), append([]tea.Msg{keySlash}, typedText("zzz")...)...)
		rows := logRows(s, 80, 20)
		if diff := cmp.Diff([]string{"> hit"}, markedRows(rows)); diff != "" {
			t.Errorf("why: ADR-0473 D5: the search runs on Enter\n(-want +got):\n%s", diff)
		}
		if !strings.HasPrefix(rows[len(rows)-1], "/zzz") {
			t.Errorf("why: ADR-0473: the input line is / and the field\nbottom = %q", rows[len(rows)-1])
		}
	})

	t.Run("Esc keeps the old search", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), append([]tea.Msg{keySlash}, typedText("zzz")...)...)
		s, _ = drive(t, s, keyEsc)
		if capturing(s) {
			t.Error("why: ADR-0473 D5: Esc closes the field")
		}
		if diff := cmp.Diff(held, logRows(s, 80, 20)); diff != "" {
			t.Errorf("why: ADR-0473 D5: Esc keeps the previous search\n(-want +got):\n%s", diff)
		}
	})

	t.Run("Enter on an empty field removes the search", func(t *testing.T) {
		t.Parallel()
		s := opened(t)
		if rev, _ := styled(jobBody(s, 80, 20)[0]); rev != "hit" {
			t.Fatalf("control: the match is highlighted, reversed = %q", rev)
		}
		s, _ = drive(t, s, keySlash, keyEnter)
		if diff := cmp.Diff([]string{"hit", "zzz"}, logRows(s, 80, 20)); diff != "" {
			t.Errorf("why: ADR-0473 D5: search, gutter and bottom line go\n(-want +got):\n%s", diff)
		}
		if rev, _ := styled(strings.Join(jobBody(s, 80, 20), "\n")); rev != "" {
			t.Errorf("why: ADR-0473 D5: the highlight goes\nreversed = %q", rev)
		}
		s, _ = drive(t, s, keyNMatch)
		if diff := cmp.Diff([]string{"hit", "zzz"}, logRows(s, 80, 20)); diff != "" {
			t.Errorf("why: ADR-0473 D5: no search, n does nothing\n(-want +got):\n%s", diff)
		}
	})
}

func TestJobLogSearchInputHoldsTheKeyboard(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenJob}), 100, 24)
	for _, ev := range []events.Event{jobShownEvent(jobFixture("build", 0)), logText("one", "two")} {
		a, _ = send(t, a, eventMsg{ev})
	}
	a, _ = send(t, a, keyO)
	a, _ = send(t, a, keySlash)
	if !a.capturing() {
		t.Fatal("why: ADR-0473 D5: the screen is a capturer while the field is open")
	}
	for _, k := range []tea.KeyPressMsg{keyQ, keyI, keyHelp, keyL, keySlash, keyTab} {
		var cmd tea.Cmd
		a, cmd = send(t, a, k)
		if hasQuit(cmd) || a.active != ScreenJob || a.helpOpen || a.notice != "" {
			t.Fatalf("why: ADR-0473 D5: typed keys do not reach the app\nafter %s: active = %d, help = %v, notice = %q", k.String(), a.active, a.helpOpen, a.notice)
		}
	}
	if got, want := footerOf(a), "enter find · esc cancel"; got != want {
		t.Errorf("why: ADR-0473: hints while typing\nfooter = %q, want %q", got, want)
	}
	a, _ = send(t, a, tea.PasteMsg{Content: "pasted"})
	if _, cmd := send(t, a, keyCtrlC); !hasQuit(cmd) {
		t.Error("why: SPEC §8.4 Ctrl-C quits while typing")
	}
	a, _ = send(t, a, keyEnter)
	body := bodyOf(a)
	if got, want := body[len(body)-1], `search "qi?l/pasted": no match`; strings.TrimRight(got, " ") != want {
		t.Errorf("why: ADR-0473 D5: the letters and the paste are the query\nbottom = %q, want %q", got, want)
	}
}

func TestJobLogFooterHints(t *testing.T) {
	t.Parallel()
	a := sizedApp(t, newApp(Options{Start: ScreenJob}), 80, 24)
	for _, ev := range []events.Event{jobShownEvent(jobFixture("build", 0)), logText("hit")} {
		a, _ = send(t, a, eventMsg{ev})
	}
	hints := func(why string, want, not []string) {
		t.Helper()
		got := " " + footerOf(a) + " "
		for _, h := range want {
			if !strings.Contains(got, " "+h+" ") {
				t.Errorf("why: %s\nfooter lacks %q: %q", why, h, got)
			}
		}
		for _, h := range not {
			if strings.Contains(got, " "+h+" ") {
				t.Errorf("why: %s\nfooter holds %q: %q", why, h, got)
			}
		}
	}
	hints("ADR-0473: Config keeps o log and offers no search", []string{"o log"}, []string{"/ search", "E first error", "n next match", "o end of log"})
	a, _ = send(t, a, keyO)
	hints("ADR-0473: on Log without matches n and N are off", []string{"/ search", "E first error", "? help", "q quit"}, []string{"n next match", "N previous match", "o log"})
	a = sizedApp(t, a, 300, 24)
	hints("ADR-0473: o on Log is the end of the log", []string{"o end of log"}, []string{"o log"})
	a = sizedApp(t, a, 80, 24)
	for _, m := range append(append([]tea.Msg{keySlash}, typedText("hit")...), keyEnter) {
		a, _ = send(t, a, m)
	}
	hints("ADR-0473: the four new hints stand first and fit 80 columns", []string{"/ search", "E first error", "n next match", "N previous match", "? help", "q quit"}, nil)
}

func TestJobLogSearchSurvives(t *testing.T) {
	t.Parallel()
	first, second := jobFixture("build: [1]", 0), jobFixture("build: [2]", 1)
	opened := func(t *testing.T) screen {
		t.Helper()
		s := jobFed(t, report.NoColor, 80, 20, jobShownEvent(first), jobShownEvent(second),
			jobLogEvent("build: [1]", "hit a\n"), jobLogEvent("build: [2]", "hit b\nhit c\n"))
		s, _ = drive(t, s, keyO)

		return searchLog(t, s, "hit")
	}
	one := []string{"hit a", `search "hit": match -/1`}
	two := []string{"hit b", "hit c", `search "hit": match -/2`}
	tests := []struct {
		name string
		msgs []tea.Msg
		want []string
		why  string
	}{
		{"next instance", []tea.Msg{keyNext}, two, "ADR-0473 D8: the query stays, matches are of the shown log, no mark"},
		{"there and back", []tea.Msg{keyNext, keyPrev}, one, "ADR-0473 D8: the mark is not restored"},
		{"tab switch", []tea.Msg{keyRight, keyLeft}, one, "ADR-0473 D8: the query stays"},
		{"openLogMsg", []tea.Msg{openLogMsg{name: "build: [2]"}}, two, "ADR-0473 D8: the query stays"},
		{"openLogMsg of the same job", []tea.Msg{openLogMsg{name: "build: [1]"}}, one, "ADR-0473 D8: the mark is reset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := drive(t, opened(t), tt.msgs...)
			if diff := cmp.Diff(tt.want, logRows(s, 80, 20)); diff != "" {
				t.Errorf("why: %s\n(-want +got):\n%s", tt.why, diff)
			}
		})
	}

	t.Run("another profile", func(t *testing.T) {
		t.Parallel()
		group := jdGroups(t, nil, map[string][]events.JobShown{"zzz-a": {jdShown("zzz-a")}})
		s := jdJob(t, eventMsg{jdPipeline("zzz-one", "zzz-a")}, eventMsg{group}, eventMsg{jdPipeline("zzz-two", "zzz-a")}, eventMsg{group},
			profileSelectedMsg{name: "zzz-one"}, openLogMsg{name: "zzz-a"}, eventMsg{jobLogEvent("zzz-a", "hit")})
		s = searchLog(t, s, "hit")
		s, _ = drive(t, s, profileSelectedMsg{name: "zzz-two"})
		if diff := cmp.Diff([]string{"hit", `search "hit": match -/1`}, logRows(s, 160, 20)); diff != "" {
			t.Errorf("why: ADR-0473 D8: the query survives a profile change\n(-want +got):\n%s", diff)
		}
	})

	t.Run("rerun drops it", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), rerunMsg{})
		s, _ = feed(t, s, jobShownEvent(first), jobShownEvent(second), jobLogEvent("build: [1]", "hit again\n"))
		s, _ = drive(t, s, openLogMsg{name: "build: [1]"})
		if diff := cmp.Diff([]string{"hit again"}, logRows(s, 80, 20)); diff != "" {
			t.Errorf("why: ADR-0473 D8, ADR-0472 D7: a rerun drops everything\n(-want +got):\n%s", diff)
		}
	})
}

func TestJobLogShiftsTheMarkedLineToTheMatch(t *testing.T) {
	t.Parallel()
	const width = 40
	long := strings.Repeat("a", 100) + "NEEDLE" + strings.Repeat("b", 100)
	wide := strings.Repeat("W", 60) + strings.Repeat("x", 20)
	tests := []struct {
		name  string
		line  string
		query string
		cut   bool
		why   string
	}{
		{"far right", long, "needle", true, "ADR-0473 D7: the line shifts left"},
		{"across the edge", strings.Repeat("a", 35) + "NEEDLE" + strings.Repeat("b", 40), "needle", true, "ADR-0473 D7: the whole match is seen"},
		{"CJK before", strings.Repeat("构", 50) + "目标" + strings.Repeat("建", 50), "目标", true, "ADR-0473 D7: the shift is in cells"},
		{"odd cell before CJK", "a" + strings.Repeat("构", 50) + "NEEDLE", "needle", true, "ADR-0473 D7: a wide rune cut in half"},
		{"SGR before", "\x1b[31m" + strings.Repeat("a", 100) + "NEEDLE\x1b[0m", "needle", true, "ADR-0473 D7: escapes take no cells"},
		{"on screen", "a NEEDLE b" + strings.Repeat("c", 100), "needle", false, "ADR-0473 D7: a visible match does not shift"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := searchLog(t, logFed(t, report.Color256, width, 20, logText(tt.line)), tt.query)
			line := jobBody(s, width, 20)[0]
			plain := ansi.Strip(line)
			if w := lipgloss.Width(line); w > width {
				t.Errorf("why: SPEC §8.1 lines fit\n%d columns: %q", w, plain)
			}
			want := strings.ToUpper(tt.query)
			if !strings.Contains(plain, want) || !strings.HasPrefix(plain, "> ") {
				t.Errorf("why: %s\nmarked line = %q, want %q in it", tt.why, plain, want)
			}
			if got := strings.HasPrefix(plain, "> …"); got != tt.cut {
				t.Errorf("why: %s\nstarts with an ellipsis = %v, want %v: %q", tt.why, got, tt.cut, plain)
			}
			if rev, _ := styled(line); rev != want {
				t.Errorf("why: ADR-0473 D6: the highlight moves with the shift\nreversed = %q, want %q: %q", rev, want, line)
			}
		})
	}

	t.Run("a match wider than the screen starts the line", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, width, 20, logText(strings.Repeat("a", 30)+wide)), strings.Repeat("W", 60))
		plain := logRows(s, width, 20)[0]
		rest := strings.TrimPrefix(strings.TrimPrefix(plain, "> "), "…")
		if !strings.HasPrefix(rest, "WWWWWWWWWW") || lipgloss.Width(plain) > width {
			t.Errorf("why: ADR-0473 D7: a wider match starts the line\nline = %q", plain)
		}
	})

	t.Run("only the marked line shifts", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, width, 20, logText(long, long)), "needle")
		rows := logRows(s, width, 20)
		if !strings.Contains(rows[0], "NEEDLE") || strings.Contains(rows[1], "NEEDLE") || !strings.HasPrefix(rows[1], "  aaa") {
			t.Errorf("why: ADR-0473 D7: the shift is of the marked line\nrows = %q", rows[:2])
		}
	})
}

func TestJobLogKeysAreSilentWhereThereIsNothingToSearch(t *testing.T) {
	t.Parallel()
	logKeys := []tea.KeyPressMsg{keySlash, keyNMatch, keyPMatch, keyError}
	shown := jobShownEvent(jobFixture("build", 0))
	tests := []struct {
		name  string
		start ScreenID
		evs   []events.Event
		keys  []tea.Msg
	}{
		{"Job Config", ScreenJob, []events.Event{shown, logText("error: x")}, nil},
		{"Job Rules", ScreenJob, []events.Event{shown, logText("error: x")}, []tea.Msg{keyRight}},
		{"Job Log not run", ScreenJob, []events.Event{shown}, []tea.Msg{keyO}},
		{"Job Log no output", ScreenJob, []events.Event{startedEvent("zzz-a")}, []tea.Msg{keyO}},
		{"Job without a job", ScreenJob, nil, []tea.Msg{keyO}},
		{"Checks", ScreenChecks, nil, nil},
		{"Input", ScreenInput, nil, nil},
		{"Tree", ScreenTree, nil, nil},
		{"Profiles", ScreenProfiles, nil, nil},
		{"Run", ScreenRun, []events.Event{startedEvent("zzz-a"), jobLogEvent("zzz-a", "error: x")}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := sizedApp(t, newApp(Options{Start: tt.start}), 100, 24)
			for _, ev := range tt.evs {
				a, _ = send(t, a, eventMsg{ev})
			}
			for _, k := range tt.keys {
				a, _ = send(t, a, k)
			}
			before := a.View().Content
			for _, k := range logKeys {
				next, cmd := send(t, a, k)
				if got := next.View().Content; got != before || next.notice != "" || next.capturing() || hasQuit(cmd) {
					t.Errorf("why: ADR-0473 D4, ADR-0287 D3: not applicable here, no action and no notice\nkey %s: notice = %q\n(-before +after):\n%s", k.String(), next.notice, cmp.Diff(before, got))
				}
			}
		})
	}

	t.Run("control", func(t *testing.T) {
		t.Parallel()
		a := sizedApp(t, newApp(Options{Start: ScreenJob}), 100, 24)
		for _, ev := range []events.Event{shown, logText("error: x")} {
			a, _ = send(t, a, eventMsg{ev})
		}
		a, _ = send(t, a, keyO)
		before := a.View().Content
		if next, _ := send(t, a, keyError); next.View().Content == before {
			t.Error("control: E on Log with lines changed nothing")
		}
		if next, _ := send(t, a, keySlash); !next.capturing() {
			t.Error("control: / on Log with lines opened no field")
		}
	})
}

func TestErrorLine(t *testing.T) {
	t.Parallel()
	yes := []string{
		"npm ERR! code ELIFECYCLE",
		"error[E0425]: x",
		"TypeError: x",
		"java.lang.IllegalStateException: boom",
		"--- FAIL: TestX",
		"make: *** [all] Error 2",
		"a.ts(3,5): error TS2322",
		"Tests run: 5, Failures: 1, Errors: 0",
		"2 passed, 0 errors, 1 failed",
		"10 errors",
		"version 2.0 failed to start",
		"error: 0 tests matched",
		`{"level":"error"}`,
		"thread 'main' panicked at x",
		"Connection failed.",
		"FATAL: password authentication",
		"Traceback (most recent call last):",
		"panic: runtime error",
		"job failure",
	}
	no := []string{
		"0 errors",
		"no errors found",
		"without errors",
		"Failures: 0, Errors: 0",
		"ok=2 failed=0",
		"go: downloading github.com/pkg/errors v0.9.1",
		"gcc -Werror -c x.c",
		"run --fail-fast",
		"compiling errors.go",
		"error.log written",
		`C:\src\error\x.go`,
		"$ echo error",
		"failover done",
		"all good",
		"",
	}
	for _, l := range yes {
		if !errorLine(l) {
			t.Errorf("why: ADR-0473 D11\nerrorLine(%q) = false", l)
		}
	}
	for _, l := range no {
		if errorLine(l) {
			t.Errorf("why: ADR-0473 D11\nerrorLine(%q) = true", l)
		}
	}
}

func TestJobLogFirstError(t *testing.T) {
	t.Parallel()
	started := startedEvent("build")
	failed := endedEvent("build", "failed", 1, 1)
	passed := endedEvent("build", "success", 0, 1)
	tests := []struct {
		name string
		evs  []events.Event
		want []string
		why  string
	}{
		{
			"the first of several", []events.Event{logText("ok", "error: one", "error: two")},
			[]string{"  ok", "> error: one", "  error: two"}, "ADR-0473 D10",
		},
		{
			"colour does not hide it", []events.Event{logText("ok", "\x1b[31mer\x1b[1mror\x1b[0m: one")},
			[]string{"  ok", "> error: one"}, "ADR-0473 D11: the visible text",
		},
		{
			"a coloured echo is no error", []events.Event{logText("\x1b[32m$ echo error\x1b[0m", "error: real")},
			[]string{"  $ echo error", "> error: real"}, "ADR-0473 D11: the echo of a command",
		},
		{
			"the last attempt", []events.Event{started, logText("error: one"), failed, started, logText("error: two"), failed},
			[]string{"  error: one", "  " + failedLine, "  --- attempt 2 ---", "> error: two", "  " + failedLine},
			"ADR-0473 D10: its outcome is the outcome of the job",
		},
		{
			"only the first attempt had one, passed", []events.Event{started, logText("error: one"), failed, started, logText("fine"), passed},
			[]string{"error: one", failedLine, "--- attempt 2 ---", "fine", passedLine, "no error line found in attempt 2"},
			"ADR-0473 D10, D12",
		},
		{
			"only the first attempt had one, failed", []events.Event{started, logText("error: one"), failed, started, logText("fine"), failed},
			[]string{"error: one", failedLine, "--- attempt 2 ---", "fine", failedLine, "no error line found in attempt 2: this is the end of the log"},
			"ADR-0473 D12",
		},
		{
			"the finish line is no error", []events.Event{started, logText("fine"), failed},
			[]string{"fine", failedLine, "no error line found: this is the end of the log"}, "ADR-0473 D11: only job_log lines",
		},
		{
			"running", []events.Event{started, logText("fine")},
			[]string{"fine", "no error line found"}, "ADR-0473 D12",
		},
		{
			"passed", []events.Event{started, logText("0 errors"), passed},
			[]string{"0 errors", passedLine, "no error line found"}, "ADR-0473 D12",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := logFed(t, report.NoColor, 80, 20, tt.evs...)
			s, _ = drive(t, s, keyError)
			if diff := cmp.Diff(tt.want, logRows(s, 80, 20)); diff != "" {
				t.Errorf("why: %s\nLog body (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestJobLogFirstErrorPosition(t *testing.T) {
	t.Parallel()

	t.Run("failed without a match goes to the end and follows", func(t *testing.T) {
		t.Parallel()
		s := logFed(t, report.NoColor, 80, 10, startedEvent("build"), logText(logLines(0, 30)...), endedEvent("build", "failed", 1, 1))
		s, _ = drive(t, s, repeat(keyUp, 10)...)
		s, _ = drive(t, s, keyError)
		rows := logRows(s, 80, 10)
		if diff := cmp.Diff([]string{failedLine, "no error line found: this is the end of the log"}, rows[len(rows)-2:]); diff != "" {
			t.Errorf("why: ADR-0473 D12: a failed job, the end of the log\n(-want +got):\n%s", diff)
		}
		s, _ = feed(t, s, logText("zzz-new"))
		if view := s.View(80, 10); !strings.Contains(view, "zzz-new") {
			t.Errorf("why: ADR-0473 D12: as o, following is on\nView:\n%s", view)
		}
	})

	for name, end := range map[string][]events.Event{"running": nil, "passed": {endedEvent("build", "success", 0, 1)}} {
		t.Run(name+" without a match stays", func(t *testing.T) {
			t.Parallel()
			evs := append([]events.Event{startedEvent("build"), logText(logLines(0, 30)...)}, end...)
			s := logFed(t, report.NoColor, 80, 10, evs...)
			s, _ = drive(t, s, repeat(keyUp, 10)...)
			top := logRows(s, 80, 10)[0]
			s, _ = drive(t, s, keyError)
			rows := logRows(s, 80, 10)
			if rows[0] != top || rows[len(rows)-1] != "no error line found" {
				t.Errorf("why: ADR-0473 D12: only the message\nrows = %q, want top %q", rows, top)
			}
		})
	}

	t.Run("the message lives until the next key", func(t *testing.T) {
		t.Parallel()
		for _, k := range []tea.Msg{keyDown, keyUp, letter('z'), keyO} {
			s := logFed(t, report.NoColor, 80, 20, logText("fine"))
			s, _ = drive(t, s, keyError)
			s, _ = feed(t, s, logText("later"))
			if got := bottomOf(s, 80, 20); got != "no error line found" {
				t.Fatalf("why: ADR-0473 D12: an event does not clear the message\nbottom = %q", got)
			}
			s, _ = drive(t, s, k)
			if view := s.View(80, 20); strings.Contains(view, "no error line found") {
				t.Errorf("why: ADR-0473 D12: the next key clears it\nkey %v, View:\n%s", k, view)
			}
		}
	})

	t.Run("one bottom line: input, message, search state", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, 80, 20, logText("hit")), "hit")
		s, _ = drive(t, s, keyError)
		if diff := cmp.Diff([]string{"> hit", "no error line found"}, logRows(s, 80, 20)); diff != "" {
			t.Errorf("why: ADR-0473: the message stands before the search state\n(-want +got):\n%s", diff)
		}
		s, _ = drive(t, s, keySlash)
		rows := logRows(s, 80, 20)
		if len(rows) != 2 || !strings.HasPrefix(rows[1], "/") {
			t.Errorf("why: ADR-0473: the input line stands first\nrows = %q", rows)
		}
	})

	t.Run("does not touch the search, n goes on from the error", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, logFed(t, report.NoColor, 80, 20, logText("hit 0", "error: x", "hit 1")), "hit")
		s, _ = drive(t, s, keyError)
		if diff := cmp.Diff([]string{"  hit 0", "> error: x", "  hit 1", `search "hit": match -/2`}, logRows(s, 80, 20)); diff != "" {
			t.Errorf("why: ADR-0473 D10: E marks a line and leaves the search\n(-want +got):\n%s", diff)
		}
		s, _ = drive(t, s, keyNMatch)
		if diff := cmp.Diff([]string{"> hit 1"}, markedRows(logRows(s, 80, 20))); diff != "" {
			t.Errorf("why: ADR-0473 D7: n goes from the marked line\n(-want +got):\n%s", diff)
		}
	})
}

// A line "lNN" weighs 67, "error: first" 76
func TestJobLogDroppedMarkAndError(t *testing.T) {
	t.Parallel()

	t.Run("the marked line is dropped", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 4*67, 80, 20, logText("hit", "l01", "l02", "hit"))
		s = searchLog(t, s, "hit")
		if diff := cmp.Diff([]string{"> hit", "  l01", "  l02", "  hit", `search "hit": match 1/2`}, logRows(s, 80, 20)); diff != "" {
			t.Fatalf("setup (-want +got):\n%s", diff)
		}
		s, _ = feed(t, s, logText("l04"))
		want := []string{"earlier lines dropped: 1", "l01", "l02", "hit", "l04", `search "hit": match -/1`}
		if diff := cmp.Diff(want, logRows(s, 80, 20)); diff != "" {
			t.Errorf("why: ADR-0473 D15: the marked line is gone, no mark\n(-want +got):\n%s", diff)
		}
		s, _ = drive(t, s, keyNMatch)
		if diff := cmp.Diff([]string{"> hit"}, markedRows(logRows(s, 80, 20))); diff != "" {
			t.Errorf("why: ADR-0473 D15: n still works\n(-want +got):\n%s", diff)
		}
	})

	t.Run("the mark follows its line when earlier ones go", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 4*67, 80, 20, logText("l00", "l01", "hit", "l03"))
		s = searchLog(t, s, "hit")
		s, _ = feed(t, s, logText("l04"))
		if diff := cmp.Diff([]string{"> hit"}, markedRows(logRows(s, 80, 20))); diff != "" {
			t.Errorf("why: ADR-0473 D8: the mark stands where it was\n(-want +got):\n%s", diff)
		}
	})

	log := append(append([]string{"error: first"}, logLines(0, 10)...), append([]string{"error: second"}, logLines(10, 15)...)...)

	t.Run("the first error is dropped", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 1100, 80, 10, logText(log...))
		s, _ = drive(t, s, keyError)
		rows := logRows(s, 80, 10)
		if rows[0] != "earlier lines dropped: 1" || rows[len(rows)-1] != "the first error is among the dropped lines" {
			t.Errorf("why: ADR-0473 D12: to the first line, with the message\nrows = %q", rows)
		}
		if marked := markedRows(rows); marked != nil {
			t.Errorf("why: ADR-0473 D12: a later error is not passed off as the first\nmarked = %q", marked)
		}
	})

	t.Run("control, nothing dropped", func(t *testing.T) {
		t.Parallel()
		s := logFed(t, report.NoColor, 80, 10, logText(log...))
		s, _ = drive(t, s, keyError)
		if diff := cmp.Diff([]string{"> error: first"}, markedRows(logRows(s, 80, 10))); diff != "" {
			t.Errorf("why: ADR-0473 D10\n(-want +got):\n%s", diff)
		}
	})

	t.Run("dropped within the batch that brought it", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 4*67, 80, 20, logText(append([]string{"error: first"}, logLines(0, 10)...)...))
		s, _ = drive(t, s, keyError)
		if got, want := bottomOf(s, 80, 20), "the first error is among the dropped lines"; got != want {
			t.Errorf("why: ADR-0473 D10: a line is judged when it arrives\nbottom = %q, want %q", got, want)
		}
	})

	t.Run("a dropped error of an earlier attempt is not the first", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 4*67, 80, 20, startedEvent("build"), logText("error: old"), startedEvent("build"), logText(logLines(0, 10)...))
		s, _ = drive(t, s, keyError)
		if got, want := bottomOf(s, 80, 20), "no error line found in attempt 2"; got != want {
			t.Errorf("why: ADR-0473 D10: only the last attempt is searched\nbottom = %q, want %q", got, want)
		}
	})
}
