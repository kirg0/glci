package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

var (
	keyH    = tea.KeyPressMsg{Code: 'h', Text: "h"}
	keyL    = tea.KeyPressMsg{Code: 'l', Text: "l"}
	keyO    = tea.KeyPressMsg{Code: 'o', Text: "o"}
	keyPrev = tea.KeyPressMsg{Code: '[', Text: "["}
	keyNext = tea.KeyPressMsg{Code: ']', Text: "]"}
)

var colourSGR = regexp.MustCompile(`\x1b\[(?:[0-9;]*;)?(?:3[0-9]|4[0-9]|9[0-9]|10[0-9]|38|48)[0-9;]*m`)

func jobShownEvent(j events.JobShown) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeJobShown, TS: fixedTS, Data: j}
}

func jobLogEvent(name, text string) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeJobLog, TS: fixedTS, Data: events.JobLog{Name: name, Stream: "stdout", Text: text}}
}

func jobFinishedEvent(name, status string, code int) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeJobFinished, TS: fixedTS, Data: events.JobFinished{Name: name, Status: status, ExitCode: code}}
}

func jobFixture(name string, instance int) events.JobShown {
	return events.JobShown{
		Name:     name,
		Job:      "build",
		Instance: instance,
		Total:    2,
		Stage:    "build",
		Included: true,
		When:     "on_success",
		Config:   "stage: build\nimage:\n  name: alpine:3.20\nscript:\n- make\n- test\n",
		Origins: []events.ShownOrigin{
			{Path: "image.name", Line: 3, Kind: "default", Where: ".gitlab-ci.yml:2"},
			{Path: "script[0]", Line: 5, Kind: "extends", Where: "base.yml:9"},
			{Path: "script[1][0]", Line: 0, Kind: "!reference", Where: "base.yml:12"},
		},
		RuleDecision: events.ShownDecision{
			Kind: events.DecisionRules, Matched: true, Index: 1,
			Rules: []events.ShownRule{
				{Index: 0, Evaluated: true, Condition: "$A == \"1\""},
				{Index: 1, Evaluated: true, Satisfied: true, Condition: "$B"},
				{Index: 2},
			},
		},
	}
}

func jobFed(t *testing.T, depth report.ColorDepth, width, body int, evs ...events.Event) screen {
	t.Helper()
	var s screen = newJobScreen(depth)
	s = sized(t, s, width, body)
	s, _ = feed(t, s, evs...)

	return s
}

func jobTabOf(t *testing.T, s screen) jobTab {
	t.Helper()
	js, ok := s.(jobScreen)
	if !ok {
		t.Fatalf("screen is %T, want jobScreen", s)
	}

	return js.tab
}

func jobBody(s screen, width, height int) []string {
	return strings.Split(s.View(width, height), "\n")[2:]
}

func TestJobScreenWaitsForTheEvent(t *testing.T) {
	t.Parallel()
	s := jobFed(t, report.NoColor, 80, 20)
	view := s.View(80, 20)
	if !strings.Contains(view, "waiting for the job") {
		t.Errorf("why: ADR-0285 D5, nothing to show before job_shown\nView = %q, want the waiting line", view)
	}
	s, _ = drive(t, s, keyX, keyO, keyNext, keyDown)
	if got := s.View(80, 20); got != view {
		t.Errorf("why: keys before the first job_shown change nothing\nView (-before +after):\n%s", cmp.Diff(view, got))
	}
}

func TestJobScreenTabKeys(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		keys []tea.Msg
		want jobTab
		why  string
	}{
		{"start", nil, tabConfig, "Config is the first tab"},
		{"right", []tea.Msg{keyRight}, tabRules, "right goes to the next tab"},
		{"l", []tea.Msg{keyL}, tabRules, "l is right"},
		{"right twice", []tea.Msg{keyRight, keyRight}, tabLog, "right twice reaches Log"},
		{"right wraps", []tea.Msg{keyRight, keyRight, keyRight}, tabConfig, "the tab bar is a ring: right on Log returns to Config"},
		{"left wraps", []tea.Msg{keyLeft}, tabLog, "left on Config goes to Log"},
		{"h", []tea.Msg{keyH}, tabLog, "h is left"},
		{"left back", []tea.Msg{keyRight, keyLeft}, tabConfig, "left undoes right"},
		{"o", []tea.Msg{keyO}, tabLog, "ADR-0285 D3: o opens Log"},
		{"o on Log", []tea.Msg{keyO, keyO}, tabLog, "o is not a toggle"},
		{"o from Rules", []tea.Msg{keyRight, keyO}, tabLog, "o opens Log from any tab"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := jobFed(t, report.NoColor, 80, 20, jobShownEvent(jobFixture("build", 0)))
			s, _ = drive(t, s, tt.keys...)
			if got := jobTabOf(t, s); got != tt.want {
				t.Errorf("why: SPEC §8.3, ADR-0285 D3: %s\ntab = %d, want %d", tt.why, got, tt.want)
			}
		})
	}
}

func TestJobScreenTabBodies(t *testing.T) {
	t.Parallel()
	s := jobFed(t, report.NoColor, 100, 20, jobShownEvent(jobFixture("build", 0)))
	tests := []struct {
		name string
		keys []tea.Msg
		has  string
		not  string
	}{
		{"Config", nil, "alpine:3.20", "job has not run"},
		{"Rules", []tea.Msg{keyRight}, "#2 matched", "alpine:3.20"},
		{"Log", []tea.Msg{keyO}, "job has not run", "alpine:3.20"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, _ := drive(t, s, tt.keys...)
			view := got.View(100, 20)
			if !strings.Contains(view, tt.has) {
				t.Errorf("why: each tab draws its own body\nView lacks %q:\n%s", tt.has, view)
			}
			if strings.Contains(view, tt.not) {
				t.Errorf("why: only the active tab is drawn\nView holds %q:\n%s", tt.not, view)
			}
			for _, title := range []string{"Config", "Rules", "Log"} {
				if !strings.Contains(view, title) {
					t.Errorf("why: the tab bar lists all three tabs\nView lacks %q", title)
				}
			}
		})
	}
}

func TestJobScreenInstanceKeys(t *testing.T) {
	t.Parallel()
	first, second := jobFixture("build: [1]", 0), jobFixture("build: [2]", 1)
	second.Config = "stage: test\nscript:\n- other\n"
	second.Origins = nil

	t.Run("two instances", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.NoColor, 80, 20, jobShownEvent(first), jobShownEvent(second))
		header := func() string { return strings.Split(s.View(80, 20), "\n")[0] }
		if h := header(); !strings.Contains(h, "build: [1]") || !strings.Contains(h, "instance 1/2") {
			t.Fatalf("setup: header = %q", h)
		}
		steps := []struct {
			key  tea.Msg
			head string
			num  string
			body string
			why  string
		}{
			{keyNext, "build: [2]", "instance 2/2", "other", "] goes to the next instance"},
			{keyNext, "build: [1]", "instance 1/2", "alpine:3.20", "] wraps to the first"},
			{keyPrev, "build: [2]", "instance 2/2", "other", "[ wraps back to the last"},
			{keyPrev, "build: [1]", "instance 1/2", "alpine:3.20", "[ goes to the previous"},
		}
		for _, st := range steps {
			s, _ = drive(t, s, st.key)
			view := s.View(80, 20)
			if h := header(); !strings.Contains(h, st.head) || !strings.Contains(h, st.num) || !strings.Contains(view, st.body) {
				t.Errorf("why: ADR-0285 D3: %s\nView:\n%s", st.why, view)
			}
		}
	})

	t.Run("one instance", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.NoColor, 80, 20, jobShownEvent(first))
		before := s.View(80, 20)
		s, _ = drive(t, s, keyNext, keyPrev)
		if got := s.View(80, 20); got != before {
			t.Errorf("why: [ and ] are off with one instance\nView (-before +after):\n%s", cmp.Diff(before, got))
		}
	})

	t.Run("bindings", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			evs     []events.Event
			enabled bool
		}{
			{"none", nil, false},
			{"one", []events.Event{jobShownEvent(first)}, false},
			{"two", []events.Event{jobShownEvent(first), jobShownEvent(second)}, true},
		} {
			s := jobFed(t, report.NoColor, 80, 20, tc.evs...)
			seen := 0
			for _, b := range s.Keys() {
				if slices.Contains(b.Keys(), "[") || slices.Contains(b.Keys(), "]") {
					seen++
					if b.Enabled() != tc.enabled {
						t.Errorf("why: ADR-0285 D3\n%s instances: binding %v enabled = %v, want %v", tc.name, b.Keys(), b.Enabled(), tc.enabled)
					}
				}
			}
			if seen != 2 {
				t.Errorf("setup: %s instances: %d instance bindings, want 2", tc.name, seen)
			}
		}
	})

	t.Run("instance switch resets the cursor", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.NoColor, 80, 20, jobShownEvent(first), jobShownEvent(second))
		s, _ = drive(t, s, keyDown, keyDown, keyNext)
		if body := jobBody(s, 80, 20); !strings.HasPrefix(body[0], "> ") {
			t.Errorf("why: a new instance starts at its first line\nfirst body line = %q", body[0])
		}
	})
}

func TestJobScreenConfigGutter(t *testing.T) {
	t.Parallel()
	s := jobFed(t, report.NoColor, 100, 20, jobShownEvent(jobFixture("build", 0)))
	body := jobBody(s, 100, 20)

	tests := []struct {
		line   int
		suffix string
		why    string
	}{
		{1, "", "stage: has no origin, so no label"},
		{3, "← default", "image.name sits on config line 3"},
		{5, "← extends", "script[0] sits on config line 5"},
		{6, "", "script[1][0] has line 0 and gets no gutter"},
	}
	for _, tt := range tests {
		got := body[tt.line-1]
		if tt.suffix == "" {
			if strings.Contains(got, "←") {
				t.Errorf("why: %s\nline %d = %q", tt.why, tt.line, got)
			}

			continue
		}
		if !strings.HasSuffix(strings.TrimRight(got, " "), tt.suffix) {
			t.Errorf("why: ADR-0285 D4: %s\nline %d = %q, want it to end with %q", tt.why, tt.line, got, tt.suffix)
		}
	}
	if !strings.HasPrefix(body[0], "> ") || !strings.HasPrefix(body[1], "  ") {
		t.Errorf("why: the cursor starts on the first line\nbody = %q", body[:2])
	}
}

func TestJobScreenExplainKey(t *testing.T) {
	t.Parallel()
	footer := func(s screen) string {
		lines := strings.Split(s.View(100, 20), "\n")

		return lines[len(lines)-1]
	}

	t.Run("trace of the cursor line", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.NoColor, 100, 20, jobShownEvent(jobFixture("build", 0)))
		linesBefore := len(strings.Split(s.View(100, 20), "\n"))

		s, _ = drive(t, s, keyX)
		if got := footer(s); !strings.HasPrefix(got, "nothing to explain:") {
			t.Errorf("why: ADR-0285 D4: the cursor is on stage:, which no origin names\nfooter = %q", got)
		}

		s, _ = drive(t, s, keyDown, keyDown)
		if got, want := footer(s), "image.name ← default .gitlab-ci.yml:2"; got != want {
			t.Errorf("why: SPEC §16.2 form <path> ← <kind> <where>\nfooter = %q, want %q", got, want)
		}

		s, _ = drive(t, s, keyDown, keyDown)
		if got, want := footer(s), "script[0] ← extends base.yml:9"; got != want {
			t.Errorf("why: SPEC §16.2 form\nfooter = %q, want %q", got, want)
		}

		s, _ = drive(t, s, keyX)
		if got := len(strings.Split(s.View(100, 20), "\n")); got != linesBefore {
			t.Errorf("why: the second x hides the trace\nView has %d lines, want %d as before x", got, linesBefore)
		}
	})

	t.Run("x outside Config", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.NoColor, 100, 20, jobShownEvent(jobFixture("build", 0)))
		control := jobFed(t, report.NoColor, 100, 20, jobShownEvent(jobFixture("build", 0)))
		control, _ = drive(t, control, keyRight)
		s, _ = drive(t, s, keyRight, keyX)
		if diff := cmp.Diff(control.View(100, 20), s.View(100, 20)); diff != "" {
			t.Errorf("why: x explains a Config key only\nView (-before +after):\n%s", diff)
		}
		s, _ = drive(t, s, keyLeft)
		if got := footer(s); strings.Contains(got, "nothing to explain") || strings.Contains(got, "← default") {
			t.Errorf("why: x pressed on Rules does not arm the footer for Config\nfooter = %q", got)
		}
	})

	t.Run("two origins on one line", func(t *testing.T) {
		t.Parallel()
		j := jobFixture("build", 0)
		j.Origins = []events.ShownOrigin{
			{Path: "script[0]", Line: 5, Kind: "extends", Where: "base.yml:9"},
			{Path: "script[1]", Line: 5, Kind: "global", Where: "a.yml:1"},
		}
		s := jobFed(t, report.NoColor, 100, 20, jobShownEvent(j))
		s, _ = drive(t, s, keyDown, keyDown, keyDown, keyDown, keyX)
		got := footer(s)
		for _, want := range []string{"script[0] ← extends base.yml:9", "script[1] ← global a.yml:1"} {
			if !strings.Contains(got, want) {
				t.Errorf("why: every origin on the line is traced\nfooter = %q lacks %q", got, want)
			}
		}
	})
}

func TestJobScreenRulesMarksTheFirstMatch(t *testing.T) {
	t.Parallel()
	s := jobFed(t, report.NoColor, 100, 20, jobShownEvent(jobFixture("build", 0)))
	s, _ = drive(t, s, keyRight)
	body := jobBody(s, 100, 20)

	var marked []string
	for _, l := range body {
		if strings.HasPrefix(l, "* ") {
			marked = append(marked, l)
		}
	}
	if diff := cmp.Diff([]string{"* #2 matched $B"}, marked); diff != "" {
		t.Errorf("why: ADR-0285 D5: the first rule that fired is marked, once\nmarked lines (-want +got):\n%s", diff)
	}
	for _, want := range []string{"  #1 false $A == \"1\"", "  #3 not evaluated -"} {
		if !slices.Contains(body, want) {
			t.Errorf("why: plain-render lines of the other rules\nbody lacks %q:\n%q", want, body)
		}
	}

	colored := jobFed(t, report.Color256, 100, 20, jobShownEvent(jobFixture("build", 0)))
	colored, _ = drive(t, colored, keyRight)
	var withSGR []string
	for _, l := range jobBody(colored, 100, 20) {
		if strings.Contains(l, "\x1b[") {
			withSGR = append(withSGR, l)
		}
	}
	if len(withSGR) != 1 || !strings.Contains(withSGR[0], "#2 matched") {
		t.Errorf("why: with colour only the matched rule is highlighted\nlines with SGR: %q", withSGR)
	}
}

func TestJobScreenLog(t *testing.T) {
	t.Parallel()
	shown := jobShownEvent(jobFixture("build", 0))
	tests := []struct {
		name string
		evs  []events.Event
		want []string
		why  string
	}{
		{"not run", []events.Event{shown}, []string{"job has not run"}, "ADR-0285 D5: no lines, no finish"},
		{
			"lines", []events.Event{shown, jobLogEvent("build", "one\ntwo\n"), jobLogEvent("build", "three")},
			[]string{"one", "two", "three"}, "job_log text is split into lines, a trailing newline adds none",
		},
		{
			"another job's lines", []events.Event{shown, jobLogEvent("other", "alien")},
			[]string{"job has not run"}, "the log is kept by job name",
		},
		{
			"finished", []events.Event{shown, jobLogEvent("build", "one"), jobFinishedEvent("build", "failed", 3)},
			[]string{"one", "finished: failed, exit code 3"}, "job_finished closes the log with the status and the code",
		},
		{
			"finished without lines", []events.Event{shown, jobFinishedEvent("build", "success", 0)},
			[]string{"finished: success, exit code 0"}, "a job that ran silent is not 'has not run'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := jobFed(t, report.NoColor, 80, 20, tt.evs...)
			s, _ = drive(t, s, keyO)
			if diff := cmp.Diff(tt.want, jobBody(s, 80, 20)); diff != "" {
				t.Errorf("why: %s\nLog body (-want +got):\n%s", tt.why, diff)
			}
		})
	}

	t.Run("lines arrive while Log is open", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.NoColor, 80, 20, shown)
		s, _ = drive(t, s, keyO)
		s, _ = feed(t, s, jobLogEvent("build", "late"))
		if view := s.View(80, 20); !strings.Contains(view, "late") || strings.Contains(view, "job has not run") {
			t.Errorf("why: ADR-0285 D5: the screen accumulates job_log\nView:\n%s", view)
		}
	})
}

func TestJobScreenScrolling(t *testing.T) {
	t.Parallel()
	var log strings.Builder
	for i := range 30 {
		fmt.Fprintf(&log, "line %02d\n", i)
	}
	s := jobFed(t, report.NoColor, 80, 10, jobShownEvent(jobFixture("build", 0)), jobLogEvent("build", log.String()))
	s, _ = drive(t, s, keyO)
	first := func() string { return jobBody(s, 80, 10)[0] }
	atEnd := func(why string) {
		t.Helper()
		body := jobBody(s, 80, 10)
		if got := body[len(body)-1]; got != "line 29" {
			t.Errorf("why: %s\nlast line = %q, want line 29", why, got)
		}
	}
	atEnd("ADR-0473 D9: the Log tab opens at the end")
	s, _ = drive(t, s, repeat(keyUp, 100)...)
	s, _ = drive(t, s, keyDown, keyJ)
	if got := first(); got != "line 02" {
		t.Errorf("why: ADR-0285 D3: down/j scroll Log\nfirst line = %q, want line 02", got)
	}
	s, _ = drive(t, s, repeat(keyJ, 100)...)
	atEnd("scrolling stops at the last line")
	s, _ = drive(t, s, repeat(keyUp, 100)...)
	if got := first(); got != "line 00" {
		t.Errorf("why: scrolling stops at the first line\nfirst line = %q", got)
	}
	s, _ = drive(t, s, keyRight, keyLeft)
	atEnd("ADR-0473 D9: coming back to the tab shows the end")
}

func TestJobScreenCursorFollowsInConfig(t *testing.T) {
	t.Parallel()
	j := jobFixture("build", 0)
	var cfg strings.Builder
	for i := range 30 {
		fmt.Fprintf(&cfg, "key%02d: v\n", i)
	}
	j.Config, j.Origins = cfg.String(), nil
	s := jobFed(t, report.NoColor, 80, 10, jobShownEvent(j))
	s, _ = drive(t, s, repeat(keyJ, 12)...)
	body := jobBody(s, 80, 10)
	var marked []string
	for _, l := range body {
		if strings.HasPrefix(l, "> ") {
			marked = append(marked, l)
		}
	}
	if diff := cmp.Diff([]string{"> key12: v"}, marked); diff != "" {
		t.Errorf("why: the cursor stays inside the window\nmarked (-want +got):\n%s\nbody: %q", diff, body)
	}
	s, _ = drive(t, s, repeat(keyK, 100)...)
	if first := jobBody(s, 80, 10)[0]; first != "> key00: v" {
		t.Errorf("why: the cursor stops at the first line\nfirst body line = %q", first)
	}
}

func TestJobScreenColour(t *testing.T) {
	t.Parallel()
	evs := []events.Event{jobShownEvent(jobFixture("build", 0)), jobLogEvent("build", "out")}
	for _, tab := range []struct {
		name string
		keys []tea.Msg
	}{{"Config", nil}, {"Rules", []tea.Msg{keyRight}}, {"Log", []tea.Msg{keyO}}} {
		t.Run(tab.name, func(t *testing.T) {
			t.Parallel()
			none := jobFed(t, report.NoColor, 100, 20, evs...)
			some := jobFed(t, report.Color256, 100, 20, evs...)
			none, _ = drive(t, none, tab.keys...)
			some, _ = drive(t, some, tab.keys...)
			view := none.View(100, 20)
			if body := strings.Join(strings.Split(view, "\n")[2:], "\n"); strings.Contains(body, "\x1b[") {
				t.Errorf("why: ADR-0285 D4: without colour the body carries no escape sequence\nbody = %q", body)
			}
			if bad := colourSGR.FindString(view); bad != "" {
				t.Errorf("why: NO_COLOR forbids colour; reverse video of the active tab is an attribute, as in the app tab bar\nView holds the colour sequence %q: %q", bad, view)
			}
			if got := some.View(100, 20); !strings.Contains(got, "\x1b[") {
				t.Errorf("setup: the coloured control draws no SGR at all\nView = %q", got)
			}
		})
	}

	t.Run("gutter colour follows the kind", func(t *testing.T) {
		t.Parallel()
		s := jobFed(t, report.Color256, 100, 20, jobShownEvent(jobFixture("build", 0)))
		body := jobBody(s, 100, 20)
		if body[2] == body[4] || !strings.Contains(body[2], "\x1b[") || !strings.Contains(body[4], "\x1b[") {
			t.Errorf("why: ADR-0285 D4: default and extends are painted differently\nlines: %q, %q", body[2], body[4])
		}
		if strings.Contains(body[0], "\x1b[") {
			t.Errorf("why: a line with no origin is not painted\nline = %q", body[0])
		}
	})
}

func TestJobScreenFitsTheWidth(t *testing.T) {
	t.Parallel()
	j := jobFixture("build", 0)
	j.Config += "long: " + strings.Repeat("x", 200) + "\n"
	j.RuleDecision.Rules[0].Condition = strings.Repeat("$VAR == 1 && ", 30)
	evs := []events.Event{jobShownEvent(j), jobLogEvent("build", strings.Repeat("y", 300))}
	for _, width := range []int{80, 120} {
		for _, depth := range []report.ColorDepth{report.NoColor, report.Color256} {
			for _, tab := range []struct {
				name string
				keys []tea.Msg
			}{{"Config", nil}, {"Config x", []tea.Msg{keyX}}, {"Rules", []tea.Msg{keyRight}}, {"Log", []tea.Msg{keyO}}} {
				t.Run(fmt.Sprintf("%d/%d/%s", width, depth, tab.name), func(t *testing.T) {
					t.Parallel()
					s := jobFed(t, depth, width, 20, evs...)
					s, _ = drive(t, s, tab.keys...)
					for i, l := range strings.Split(s.View(width, 20), "\n") {
						if w := lipgloss.Width(l); w > width {
							t.Errorf("why: SPEC §8.1 lines fit the terminal width\nline %d is %d columns, want at most %d: %q", i+1, w, width, l)
						}
					}
				})
			}
		}
	}
}

func TestJobScreenKeys(t *testing.T) {
	t.Parallel()
	s := newJobScreen(report.NoColor)
	if got := s.Title(); got != "Job" {
		t.Errorf("Title = %q, want Job", got)
	}
	var got []string
	for _, b := range s.Keys() {
		got = append(got, b.Keys()...)
	}
	want := []string{"left", "h", "right", "l", "o", "[", "]", "up", "k", "down", "j", "x", "/", "n", "N", "E"}
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("why: ADR-0285 D3, D4: the keys of the screen\nkeys (-want +got):\n%s", diff)
	}
	if s.Capturing() {
		t.Error("why: ADR-0473 D5: the screen captures the keyboard only while the search field is open\nCapturing() = true")
	}
	a := newApp(Options{})
	if dup := duplicateKeys(a.globalKeys(), s.Keys()); len(dup) != 0 {
		t.Errorf("why: SPEC §8.4 gives no key two meanings\nkeys bound twice, against the global ones too: %v", dup)
	}
	if dup := duplicateKeys(nil, s.Keys()); len(dup) != 0 {
		t.Errorf("why: SPEC §8.4\nkeys bound twice inside the screen: %v", dup)
	}
}

func TestJobScreenInsideTheApp(t *testing.T) {
	t.Parallel()
	a := newApp(Options{Start: ScreenJob})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 100, Height: 24})
	a, _ = send(t, a, eventMsg{jobShownEvent(jobFixture("build", 0))})
	if view := a.View().Content; !strings.Contains(view, "alpine:3.20") {
		t.Errorf("why: Options.Start opens the Job screen and events reach it\nView:\n%s", view)
	}
	a, _ = send(t, a, keyO)
	if view := a.View().Content; !strings.Contains(view, "job has not run") {
		t.Errorf("why: o is forwarded to the active Job screen\nView:\n%s", view)
	}

	c := newApp(Options{})
	c, _ = send(t, c, tea.WindowSizeMsg{Width: 100, Height: 24})
	c, _ = send(t, c, eventMsg{jobShownEvent(jobFixture("build", 0))})
	if view := c.View().Content; strings.Contains(view, "alpine:3.20") {
		t.Errorf("why: ADR-0285: the Checks screen ignores job_shown\nView:\n%s", view)
	}
}
