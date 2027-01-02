package tui

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/teatest/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const (
	failedLine = "finished: failed, exit code 1"
	passedLine = "finished: success, exit code 0"
)

func logText(lines ...string) events.Event {
	return jobLogEvent("build", strings.Join(lines, "\n")+"\n")
}

func logFed(t *testing.T, depth report.ColorDepth, width, body int, evs ...events.Event) screen {
	t.Helper()
	s := jobFed(t, depth, width, body, append([]events.Event{jobShownEvent(jobFixture("build", 0))}, evs...)...)
	s, _ = drive(t, s, keyO)

	return s
}

func logRows(s screen, width, height int) []string {
	out := jobBody(s, width, height)
	for i, l := range out {
		out[i] = ansi.Strip(l)
	}

	return out
}

func logLines(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("l%02d", i))
	}

	return out
}

func withLimit(t *testing.T, s screen, limit int) screen {
	t.Helper()
	js, ok := s.(jobScreen)
	if !ok {
		t.Fatalf("screen is %T, want jobScreen", s)
	}
	js.limit = limit

	return js
}

func limitedLog(t *testing.T, limit, width, body int, evs ...events.Event) screen {
	t.Helper()
	var s screen = newJobScreen(report.NoColor)
	s = sized(t, s, width, body)
	s = withLimit(t, s, limit)
	s, _ = feed(t, s, append([]events.Event{jobShownEvent(jobFixture("build", 0))}, evs...)...)
	s, _ = drive(t, s, keyO)

	return s
}

func TestJobLogAttempts(t *testing.T) {
	t.Parallel()
	started := startedEvent("build")
	tests := []struct {
		name string
		evs  []events.Event
		want []string
		why  string
	}{
		{
			"three attempts", []events.Event{
				started, logText("a1"), endedEvent("build", "failed", 1, 1),
				started, logText("a2"), endedEvent("build", "failed", 2, 1),
				started, logText("a3"), endedEvent("build", "success", 0, 1),
			},
			[]string{
				"a1", failedLine,
				"--- attempt 2 ---", "a2", "finished: failed, exit code 2",
				"--- attempt 3 ---", "a3", passedLine,
			},
			"ADR-0473 D1: every attempt keeps its outcome and the next one is announced",
		},
		{
			"one attempt", []events.Event{started, logText("a1"), endedEvent("build", "success", 0, 1)},
			[]string{"a1", passedLine}, "ADR-0473 D1: no retry, no number",
		},
		{
			"retry without a finish", []events.Event{started, logText("a1"), started, logText("a2")},
			[]string{"a1", "--- attempt 2 ---", "a2"}, "ADR-0473 D1: the second job_started is the second attempt",
		},
		{
			"attempts are counted by name", []events.Event{startedEvent("zzz-other"), started, logText("a1")},
			[]string{"a1"}, "ADR-0473 D1, ADR-0324 D1: another job's start is not an attempt of this one",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := logFed(t, report.NoColor, 80, 20, tt.evs...)
			if diff := cmp.Diff(tt.want, logRows(s, 80, 20)); diff != "" {
				t.Errorf("why: %s\nLog body (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestJobLogAttemptDividerIsBoldWithoutColour(t *testing.T) {
	t.Parallel()
	s := logFed(t, report.NoColor, 80, 20, startedEvent("build"), logText("a1"), startedEvent("build"))
	body := jobBody(s, 80, 20)
	divider := body[len(body)-1]
	if !strings.HasPrefix(divider, "\x1b[1m") || ansi.Strip(divider) != "--- attempt 2 ---" {
		t.Errorf("why: ADR-0473 D1, ADR-0288: the attribute stays under NO_COLOR\ndivider = %q", divider)
	}
	if bad := colourSGR.FindString(divider); bad != "" {
		t.Errorf("why: NO_COLOR forbids colour\ndivider holds %q", bad)
	}
	if strings.Contains(body[0], "\x1b[") {
		t.Errorf("why: control, an ordinary line carries no attribute\nline = %q", body[0])
	}
}

func TestJobLogStoresTheVisibleLine(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
		want []string
		why  string
	}{
		{"overwritten", "a\rb\n", []string{"b"}, "ADR-0473 D2: the segment after the last CR"},
		{"trailing CR", "text\r\n", []string{"text"}, "ADR-0473 D2: trailing CRs are dropped first"},
		{"two trailing CRs", "text\r\r\n", []string{"text"}, "ADR-0473 D2: trailing CRs are dropped first"},
		{"CRLF", "one\r\ntwo\r\n", []string{"one", "two"}, "ADR-0473 D2: CRLF output"},
		{"section marker", "section_start:1:x\r\x1b[0KHeader\n", []string{"Header"}, "ADR-0473 D2: GitLab section markers hide behind the CR"},
		{"tab", "a\tb\n\tc\n", []string{"a    b", "    c"}, "ADR-0473 D2: a tab is four spaces"},
		{"progress", "10%\r50%\r100%\n", []string{"100%"}, "ADR-0473 D2: only the last redraw stays"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := logFed(t, report.NoColor, 80, 20, jobLogEvent("build", tt.text))
			if diff := cmp.Diff(tt.want, logRows(s, 80, 20)); diff != "" {
				t.Errorf("why: %s\nLog body (-want +got):\n%s", tt.why, diff)
			}
		})
	}
	t.Run("SGR survives", func(t *testing.T) {
		t.Parallel()
		s := logFed(t, report.Color256, 80, 20, jobLogEvent("build", "gone\r\x1b[31mred\x1b[0m\n"))
		line := jobBody(s, 80, 20)[0]
		if !strings.Contains(line, "\x1b[31m") || ansi.Strip(line) != "red" {
			t.Errorf("why: ADR-0473 D2: colour of the job output is kept\nline = %q", line)
		}
	})
}

func TestJobLogKeepsOnlyTextAndSGR(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
		want string
		why  string
	}{
		{"erase line", "\x1b[2Kx", "x", "a CSI that is not SGR"},
		{"private CSI", "\x1b[?25lx", "x", "a CSI that is not SGR"},
		{"private CSI ending in m", "\x1b[>4;2mx", "x", "a private sequence is not SGR"},
		{"SGR", "a\x1b[1;31mb\x1b[0m", "ab", "SGR is kept"},
		{"OSC 8", "\x1b]8;;http://h\x1b\\link\x1b]8;;\x1b\\", "link", "the text of a link stays"},
		{"OSC ended by BEL", "\x1b]0;title\x07x", "x", "OSC"},
		{"DCS", "\x1bPdata\x1b\\x", "x", "DCS"},
		{"APC", "\x1b_data\x1b\\x", "x", "APC"},
		{"PM", "\x1b^data\x1b\\x", "x", "PM"},
		{"SOS", "\x1bXdata\x1b\\x", "x", "SOS"},
		{"backspace", "a\bb", "ab", "a control character"},
		{"bell", "\x07x", "x", "a control character"},
		{"lone ESC", "y\x1b", "y", "a lone ESC"},
		{"unfinished CSI", "y\x1b[31", "y", "an unfinished sequence is dropped"},
		{"unfinished OSC", "y\x1b]0;title", "y", "an unfinished sequence is dropped"},
		{"unfinished DCS", "y\x1bPdata", "y", "an unfinished sequence is dropped"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := logFed(t, report.Color256, 80, 20, jobLogEvent("build", tt.text+"\n"))
			body := jobBody(s, 80, 20)
			if len(body) != 1 || stripSGR(body[0]) != tt.want {
				t.Errorf("why: ADR-0473 D2: %s\nbody = %q, want %q beside SGR", tt.why, body, tt.want)
			}
			if tt.name == "SGR" && !strings.Contains(body[0], "\x1b[1;31m") {
				t.Errorf("why: ADR-0473 D2: the colour stays\nbody = %q", body)
			}
		})
	}
}

// drawnByTheRenderer returns what the terminal got: View() hides what the cell renderer of bubbletea makes of a sequence
func drawnByTheRenderer(t *testing.T, evs []events.Event, keys ...tea.Msg) string {
	t.Helper()
	var m tea.Model = newApp(Options{Start: ScreenJob})
	msgs := []tea.Msg{tea.WindowSizeMsg{Width: 80, Height: 24}, eventMsg{jobShownEvent(jobFixture("build", 0))}}
	for _, ev := range evs {
		msgs = append(msgs, eventMsg{ev})
	}
	for _, msg := range append(msgs, keys...) {
		m, _ = m.Update(msg)
	}
	tm := teatest.NewTestModel(t, m,
		teatest.WithInitialTermSize(80, 24),
		teatest.WithProgramOptions(tea.WithColorProfile(colorProfile(report.Color256))),
	)
	if err := tm.Quit(); err != nil {
		t.Fatalf("quit: %v", err)
	}
	out, err := io.ReadAll(tm.FinalOutput(t, teatest.WithFinalTimeout(10*time.Second)))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}

	return ansi.Strip(string(out))
}

func TestJobLogUnfinishedSequencesDoNotSwallowTheScreen(t *testing.T) {
	t.Parallel()
	drawn := drawnByTheRenderer(t,
		[]events.Event{logText("first zz", "P \x1bPunterminated dcs", "after1 zz", "O \x1b]0;unterminated osc", "after2 zz", "lone \x1b", "after3 zz")},
		keyO, keySlash, letter('z'), letter('z'), keyEnter)
	for _, want := range []string{"first zz", "after1 zz", "after2 zz", "after3 zz", `search "zz": match 1/4`} {
		if !strings.Contains(drawn, want) {
			t.Errorf("why: ADR-0473 D2: no line of the log eats what follows it\nthe terminal never got %q:\n%q", want, drawn)
		}
	}
}

func TestJobLogSGRParameterLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		params int
		kept   bool
	}{
		{"at the limit", 32, true},
		{"one over", 33, false},
		{"far over", 41, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			seq := "\x1b[" + strings.Repeat("1;", tt.params-1) + "1m"
			evs := []events.Event{logText(seq+"long", "after")}
			want := "long"
			if tt.kept {
				want = seq + "long"
			}
			s := logFed(t, report.Color256, 80, 20, evs...)
			if got := jobBody(s, 80, 20)[0]; stripSGR(got) != "long" || strings.Contains(got, seq) != tt.kept {
				t.Errorf("why: the renderer of bubbletea takes 32 parameters\nline = %q, want %q", got, want)
			}
			drawn := drawnByTheRenderer(t, evs, keyO)
			for _, text := range []string{"long", "after"} {
				if !strings.Contains(drawn, text) {
					t.Errorf("why: the renderer draws the log and does not panic\nthe terminal never got %q:\n%q", text, drawn)
				}
			}
		})
	}
}

func TestJobLogBrokenUTF8BesideSGR(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"before the sequence": "\xc0\x1b[31mred",
		"after the sequence":  "\x1b[31m\xc0red",
		"inside a sequence":   "\x1b[3\xc0m\x1b[31mred",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := searchLog(t, logFed(t, report.Color256, 80, 20, logText(line)), "red")
			rows := logRows(s, 80, 20)
			if !strings.Contains(rows[0], "red") || rows[len(rows)-1] != `search "red": match 1/1` {
				t.Errorf("why: ADR-0473 D2, D6: a broken byte hides no text\nrows = %q", rows)
			}
			if drawn := drawnByTheRenderer(t, []events.Event{logText(line)}, keyO); !strings.Contains(drawn, "red") {
				t.Errorf("why: the renderer draws the line\n%q", drawn)
			}
		})
	}
}

func TestJobLogUnclosedColourStaysOnItsLine(t *testing.T) {
	t.Parallel()
	long := "\x1b[31m" + strings.Repeat("r", 100)
	tests := []struct {
		name  string
		width int
		lines []string
		red   string
	}{
		{"next line and gutter", 80, []string{"\x1b[31mred", "x", "plain hit"}, "red"},
		{"bottom line of the search", 80, []string{"plain hit", "\x1b[31mred"}, "red"},
		{"cut by the width", 20, []string{"plain hit", long}, strings.Repeat("r", 18)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := searchLog(t, logFed(t, report.Color256, tt.width, 20, logText(tt.lines...)), "hit")
			view := strings.Join(jobBody(s, tt.width, 20), "\n")
			if _, red := styled(view); red != tt.red {
				t.Errorf("why: ADR-0473 D2: the colour of a line ends with the line\nred = %q, want %q\nbody = %q", red, tt.red, view)
			}
		})
	}
}

func TestJobLogFollowsWhateverLeftTheEndOnScreen(t *testing.T) {
	t.Parallel()
	var lines []string
	for i := range 50 {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	opened := func(t *testing.T) screen {
		t.Helper()

		return logFed(t, report.NoColor, 80, 20, logText(lines...))
	}
	lastRow := func(s screen, height int) string {
		rows := logRows(s, 80, height)

		return rows[len(rows)-1]
	}

	t.Run("a search removed at the end", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, opened(t), "line 49")
		s, _ = drive(t, s, keyNMatch, keySlash, keyEnter)
		if got := lastRow(s, 20); got != "line 49" {
			t.Fatalf("setup: last = %q", got)
		}
		s, _ = feed(t, s, logText("zzz-new"))
		if got := lastRow(s, 20); got != "zzz-new" {
			t.Errorf("why: ADR-0473 D9: the last line on screen and no mark follow\nlast = %q", got)
		}
	})

	t.Run("a taller window reaches the end", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), keyUp)
		s = sized(t, s, 80, 21)
		if got := lastRow(s, 21); got != "line 49" {
			t.Fatalf("setup: last = %q", got)
		}
		s, _ = feed(t, s, logText("zzz-new"))
		if got := lastRow(s, 21); got != "zzz-new" {
			t.Errorf("why: ADR-0473 D9: the last line on screen and no mark follow\nlast = %q", got)
		}
	})

	t.Run("a search removed in the middle stays", func(t *testing.T) {
		t.Parallel()
		s := searchLog(t, opened(t), "line 10")
		s, _ = drive(t, s, keySlash, keyEnter)
		top := logRows(s, 80, 20)[0]
		s, _ = feed(t, s, logText("zzz-new"))
		if got := logRows(s, 80, 20)[0]; got != top {
			t.Errorf("why: ADR-0473 D9: a reader in the middle stays\ntop = %q, want %q", got, top)
		}
	})

	t.Run("at the first line after a dropped first error", func(t *testing.T) {
		t.Parallel()
		log := append(append([]string{"error: first"}, logLines(0, 10)...), append([]string{"error: second"}, logLines(10, 15)...)...)
		s := limitedLog(t, 1100, 80, 10, logText(log...))
		s, _ = drive(t, s, keyError)
		s, _ = feed(t, s, logText("zzz-new"))
		rows := logRows(s, 80, 10)
		if !strings.HasPrefix(rows[0], "earlier lines dropped: ") || strings.Contains(s.View(80, 10), "zzz-new") {
			t.Errorf("why: ADR-0473 D12, D9: the screen stays at the first line\nrows = %q", rows)
		}
	})
}

func TestJobLogLimitNumbers(t *testing.T) {
	t.Parallel()
	if maxLogBytes != 16777216 || logRowCost != 64 {
		t.Errorf("why: ADR-0473 D13: 16 MiB and 64 bytes a row\nmaxLogBytes = %d, logRowCost = %d", maxLogBytes, logRowCost)
	}
	if got := newJobScreen(report.NoColor).limit; got != maxLogBytes {
		t.Errorf("why: ADR-0473 D13: the screen starts with the full limit\nlimit = %d", got)
	}
}

// A line "lNN" weighs 3 + 64 = 67
func TestJobLogLimit(t *testing.T) {
	t.Parallel()

	t.Run("empty lines weigh too", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 640, 80, 30, jobLogEvent("build", strings.Repeat("\n", 100)))
		want := append([]string{"earlier lines dropped: 90"}, make([]string, 10)...)
		if diff := cmp.Diff(want, logRows(s, 80, 30)); diff != "" {
			t.Errorf("why: ADR-0473 D13: a row weighs 64 beside its bytes\nLog body (-want +got):\n%s", diff)
		}
	})

	t.Run("exactly at the limit nothing is dropped", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 670, 80, 30, logText(logLines(0, 10)...))
		if diff := cmp.Diff(logLines(0, 10), logRows(s, 80, 30)); diff != "" {
			t.Errorf("why: ADR-0473 D13: rows go only when the sum is over the limit\nLog body (-want +got):\n%s", diff)
		}
		s, _ = feed(t, s, logText("l10"))
		if diff := cmp.Diff(append([]string{"earlier lines dropped: 1"}, logLines(1, 11)...), logRows(s, 80, 30)); diff != "" {
			t.Errorf("why: ADR-0473 D13: the oldest goes first\nLog body (-want +got):\n%s", diff)
		}
	})

	t.Run("the dropped line is faint and is not searched", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 670, 80, 30, logText(logLines(0, 22)...))
		head := jobBody(s, 80, 30)[0]
		if !strings.HasPrefix(head, "\x1b[2m") || ansi.Strip(head) != "earlier lines dropped: 12" {
			t.Errorf("why: ADR-0473 D14: the truncation line is faint\nline = %q", head)
		}
		s = searchLog(t, s, "earlier")
		rows := logRows(s, 80, 30)
		if got, want := rows[len(rows)-1], `search "earlier": no match`; got != want {
			t.Errorf("why: ADR-0473 D14: the line is no part of the log\nfooter = %q, want %q", got, want)
		}
	})

	t.Run("the path appears with the finish and survives a retry", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 670, 80, 30, startedEvent("build"), logText(logLines(0, 22)...))
		if got, want := logRows(s, 80, 30)[0], "earlier lines dropped: 12"; got != want {
			t.Errorf("why: ADR-0473 D14: no path before the first attempt ends\nline = %q, want %q", got, want)
		}
		done := runEvent(events.TypeJobFinished, events.JobFinished{Name: "build", Status: "failed", ExitCode: 1, Log: ".glci/logs/12/build.log"})
		s, _ = feed(t, s, done)
		// 93 bytes of the finish line push out two more lines
		if got, want := logRows(s, 80, 30)[0], "earlier lines dropped: 14, full log: .glci/logs/12/build.log"; got != want {
			t.Errorf("why: ADR-0473 D14: job_finished names the file\nline = %q, want %q", got, want)
		}
		s, _ = feed(t, s, startedEvent("build"))
		got := logRows(s, 80, 30)[0]
		if !strings.HasSuffix(got, ", full log: .glci/logs/12/build.log") {
			t.Errorf("why: ADR-0473 D14: the attempts go to one file\nline = %q", got)
		}
	})

	t.Run("an empty log field names no file", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, 670, 80, 30, logText(logLines(0, 22)...), endedEvent("build", "failed", 1, 1))
		if got, want := logRows(s, 80, 30)[0], "earlier lines dropped: 14"; got != want {
			t.Errorf("why: ADR-0473 D14: the screen does not guess the path\nline = %q, want %q", got, want)
		}
	})

	t.Run("a control sequence in the path is escaped", func(t *testing.T) {
		t.Parallel()
		done := runEvent(events.TypeJobFinished, events.JobFinished{Name: "build", Status: "failed", ExitCode: 1, Log: "zzz\x1b[2Jlog"})
		s := limitedLog(t, 670, 200, 30, logText(logLines(0, 22)...), done)
		view := s.View(200, 30)
		if !strings.Contains(view, "full log: zzz") || strings.Contains(view, "\x1b[2J") {
			t.Errorf("why: ADR-0473 D14: the path goes through report.EscapeControl\nView = %q", view)
		}
	})
}

func TestJobLogLimitIsSharedAndTakesFromTheLargest(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T, s screen, name string) []string {
		t.Helper()
		s, _ = drive(t, s, openLogMsg{name: name})

		return logRows(s, 800, 30)
	}
	feedLimited := func(t *testing.T, limit int, evs ...events.Event) screen {
		t.Helper()
		var s screen = newJobScreen(report.NoColor)
		s = sized(t, s, 800, 30)
		s = withLimit(t, s, limit)
		s, _ = feed(t, s, evs...)

		return s
	}

	t.Run("the largest by weight, not by count", func(t *testing.T) {
		t.Parallel()
		long := strings.Repeat("x", 500)
		var small []events.Event
		for _, l := range logLines(0, 11) {
			small = append(small, jobLogEvent("zzz-small", l+"\n"))
		}
		evs := append([]events.Event{
			startedEvent("zzz-big"), startedEvent("zzz-small"), jobLogEvent("zzz-big", long+"\n"+long+"\n"),
		}, small...)
		// big weighs 1128, small 11*67 = 737, together 1865
		s := feedLimited(t, 1800, evs...)
		if diff := cmp.Diff(logLines(0, 11), open(t, s, "zzz-small")); diff != "" {
			t.Errorf("why: ADR-0473 D13: the small log is left whole\nsmall (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"earlier lines dropped: 1", long}, open(t, s, "zzz-big")); diff != "" {
			t.Errorf("why: ADR-0473 D13: the largest log loses the line\nbig (-want +got):\n%s", diff)
		}
	})

	for _, last := range []string{"zzz-a", "zzz-b"} {
		t.Run("equal weights, last line to "+last, func(t *testing.T) {
			t.Parallel()
			other := map[string]string{"zzz-a": "zzz-b", "zzz-b": "zzz-a"}[last]
			for range 20 {
				s := feedLimited(t, 669,
					startedEvent("zzz-b"), startedEvent("zzz-a"),
					jobLogEvent(other, strings.Join(logLines(0, 5), "\n")),
					jobLogEvent(last, strings.Join(logLines(0, 5), "\n")),
				)
				if diff := cmp.Diff(append([]string{"earlier lines dropped: 1"}, logLines(1, 5)...), open(t, s, "zzz-a")); diff != "" {
					t.Fatalf("why: ADR-0473 D13: equal logs, the smaller name loses\nzzz-a (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(logLines(0, 5), open(t, s, "zzz-b")); diff != "" {
					t.Fatalf("why: ADR-0473 D13: equal logs, the larger name is whole\nzzz-b (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestJobLogReaderKeepsItsPlaceWhenLinesAreDropped(t *testing.T) {
	t.Parallel()
	const limit = 20 * 67

	t.Run("in the middle", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, limit, 80, 10, logText(logLines(0, 20)...))
		s, _ = drive(t, s, repeat(keyUp, 5)...)
		if got := logRows(s, 80, 10)[0]; got != "l07" {
			t.Fatalf("setup: top line = %q, want l07", got)
		}
		for i, batch := range [][]string{logLines(20, 23), logLines(23, 25)} {
			s, _ = feed(t, s, logText(batch...))
			if got := logRows(s, 80, 10)[0]; got != "l07" {
				t.Errorf("why: ADR-0473 D15: the top line stays while it is kept\nbatch %d: top line = %q, want l07", i+1, got)
			}
		}
		s, _ = feed(t, s, logText(logLines(25, 28)...))
		rows := logRows(s, 80, 10)
		if rows[0] == "earlier lines dropped: 8" {
			rows = rows[1:]
		}
		if rows[0] != "l08" {
			t.Errorf("why: ADR-0473 D15: then the first kept line\nrows = %q", rows)
		}
	})

	t.Run("at the start", func(t *testing.T) {
		t.Parallel()
		s := limitedLog(t, limit, 80, 10, logText(logLines(0, 20)...))
		s, _ = drive(t, s, repeat(keyUp, 100)...)
		s, _ = feed(t, s, logText(logLines(20, 23)...))
		rows := logRows(s, 80, 10)
		if rows[0] == "earlier lines dropped: 3" {
			rows = rows[1:]
		}
		if rows[0] != "l03" {
			t.Errorf("why: ADR-0473 D15: the first kept line\nrows = %q", rows)
		}
	})
}

func TestJobLogFollowsTheEnd(t *testing.T) {
	t.Parallel()
	last := func(s screen) string {
		rows := logRows(s, 80, 10)

		return rows[len(rows)-1]
	}
	opened := func(t *testing.T) screen {
		t.Helper()

		return logFed(t, report.NoColor, 80, 10, logText(logLines(0, 30)...))
	}
	more := logText("zzz-new")

	t.Run("new lines show while the end is on screen", func(t *testing.T) {
		t.Parallel()
		s := opened(t)
		if got := last(s); got != "l29" {
			t.Fatalf("why: ADR-0473 D9: the Log tab opens at the end\nlast = %q", got)
		}
		s, _ = feed(t, s, more)
		if got := last(s); got != "zzz-new" {
			t.Errorf("why: ADR-0473 D9: the end is followed\nlast = %q", got)
		}
	})

	t.Run("up stops, down to the end resumes", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), keyUp)
		before := logRows(s, 80, 10)
		s, _ = feed(t, s, more)
		if diff := cmp.Diff(before, logRows(s, 80, 10)); diff != "" {
			t.Errorf("why: ADR-0473 D9: a reader above the end stays\n(-before +after):\n%s", diff)
		}
		s, _ = drive(t, s, keyDown, keyDown)
		if got := last(s); got != "zzz-new" {
			t.Fatalf("setup: down reaches the end, last = %q", got)
		}
		s, _ = feed(t, s, logText("zzz-newer"))
		if got := last(s); got != "zzz-newer" {
			t.Errorf("why: ADR-0473 D9: following is on again with the last line on screen\nlast = %q", got)
		}
	})

	returns := []struct {
		name string
		keys []tea.Msg
		why  string
	}{
		{"o", []tea.Msg{keyO}, "ADR-0473 D9: o on Log goes to the end"},
		{"tab away and back", []tea.Msg{keyRight, keyLeft}, "ADR-0473 D9: the Log tab always opens at the end"},
		{"openLogMsg", []tea.Msg{openLogMsg{name: "build"}}, "ADR-0473 D9: o from Run opens at the end"},
	}
	for _, tt := range returns {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := drive(t, opened(t), repeat(keyUp, 10)...)
			if got := last(s); got == "l29" {
				t.Fatalf("setup: the screen did not scroll, last = %q", got)
			}
			s, _ = drive(t, s, tt.keys...)
			s, _ = feed(t, s, more)
			if got := last(s); got != "zzz-new" {
				t.Errorf("why: %s\nlast = %q", tt.why, got)
			}
		})
	}

	t.Run("a log that fits follows", func(t *testing.T) {
		t.Parallel()
		s := logFed(t, report.NoColor, 80, 10, logText(logLines(0, 3)...))
		s, _ = drive(t, s, keyUp)
		s, _ = feed(t, s, logText(logLines(3, 30)...), more)
		if got := last(s); got != "zzz-new" {
			t.Errorf("why: ADR-0473 D9: a log that fits is at its end\nlast = %q", got)
		}
	})

	for _, height := range []int{6, 20} {
		t.Run(fmt.Sprintf("resize to %d keeps following", height), func(t *testing.T) {
			t.Parallel()
			s := sized(t, opened(t), 80, height)
			rows := logRows(s, 80, height)
			if got := rows[len(rows)-1]; got != "l29" {
				t.Errorf("why: ADR-0473 D9: a resize keeps the end on screen\nlast = %q", got)
			}
			s, _ = feed(t, s, more)
			rows = logRows(s, 80, height)
			if got := rows[len(rows)-1]; got != "zzz-new" {
				t.Errorf("why: ADR-0473 D9: a resize keeps following\nlast = %q", got)
			}
		})
	}

	t.Run("resize does not start following", func(t *testing.T) {
		t.Parallel()
		s, _ := drive(t, opened(t), repeat(keyUp, 10)...)
		top := logRows(s, 80, 10)[0]
		s = sized(t, s, 80, 6)
		s, _ = feed(t, s, more)
		if got := logRows(s, 80, 6)[0]; got != top {
			t.Errorf("why: ADR-0473 D9: a reader above the end stays\ntop = %q, want %q", got, top)
		}
	})
}
