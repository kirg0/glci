package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const (
	detailPrefix = "        "
	time500      = 500 * time.Millisecond
)

var cmpEmpty = cmpopts.EquateEmpty()

func ccCheck(id, status, detail, long string, fixes ...events.Fix) events.Event {
	return cpEvent(events.TypeCheckResult, events.CheckResult{
		ID: id, Group: "A", Severity: "block", Status: status, Detail: detail, Long: long, Fixes: fixes,
	})
}

func ccScreen(t *testing.T, width, body int, recheck bool, evs ...events.Event) screen {
	t.Helper()
	var s screen = newChecksScreen(report.Symbols, report.NoColor, recheck)
	s = sized(t, s, width, body)
	s, _ = feed(t, s, evs...)

	return s
}

func ccLines(s screen, width, body int) []string { return linesOf(s.View(width, body)) }

func ccCursor(t *testing.T, lines []string) string {
	t.Helper()
	var at []string
	for _, l := range lines {
		if strings.HasPrefix(l, "> ") {
			at = append(at, l[2:])
		}
	}
	if len(at) != 1 {
		t.Fatalf("the view holds %d cursor rows, want 1: %q", len(at), lines)
	}

	return at[0]
}

func ccDetails(lines []string) []string {
	var out []string
	for _, l := range lines {
		if len(l) > 2 && strings.HasPrefix(l[2:], "      ") {
			out = append(out, l[len(detailPrefix):])
		}
	}

	return out
}

func ccWords(lines []string) []string { return strings.Fields(strings.Join(lines, " ")) }

func TestChecksDetails(t *testing.T) {
	t.Parallel()

	const full = "zzz the full detail of the check which is far too long for a narrow window end"
	manual := func(hint string) events.Fix {
		return events.Fix{Kind: events.FixManual, Label: "Zzz step", Hint: hint}
	}
	tests := []struct {
		name           string
		why            string
		detail, long   string
		fixes          []events.Fix
		width          int
		want           []string
		joinedIsEnough bool
	}{
		{name: "long and a step by hand", width: 200, detail: "zzz short", long: "zzz one\nzzz two\n", fixes: []events.Fix{manual("zzz do this")},
			want: []string{"zzz one", "zzz two", "Zzz step: zzz do this"}, why: "ADR-0471 D5: long, then the manual steps"},
		{name: "nothing to show", width: 200, detail: "zzz short", want: []string{"no more details"}, why: "ADR-0471 D5"},
		{name: "only a fix the form takes", width: 200, detail: "zzz short", fixes: []events.Fix{fieldFix(events.FixPromptValue, "zzz_f", "Zzz field", "session")},
			want: []string{"no more details"}, why: "ADR-0471 D5: only manual steps are repeated here"},
		{name: "a step long already says", width: 200, detail: "zzz short", long: "run this: zzz do this", fixes: []events.Fix{manual("zzz do this")},
			want: []string{"run this: zzz do this"}, why: "ADR-0471 D5: no repeat"},
		{name: "long equal to detail, wide", width: 200, detail: "zzz short", long: "zzz short", want: []string{"no more details"}, why: "ADR-0471 D5: the line shows it"},
		{name: "long equal to detail, narrow", width: 40, detail: full, long: full, want: []string{full}, joinedIsEnough: true, why: "ADR-0471 D5: long is counted empty, the truncated detail stands once"},
		{name: "detail is a line of long, narrow", width: 40, detail: full, long: "zzz head\n" + full + "\nzzz tail",
			want: []string{"zzz head", full, "zzz tail"}, joinedIsEnough: true, why: "ADR-0471 D5: detail is not printed a second time"},
		{name: "detail and another long, narrow", width: 40, detail: full, long: "zzz other", want: []string{full, "zzz other"}, joinedIsEnough: true,
			why: "ADR-0471 D5: a truncated detail comes first"},
		{name: "detail and another long, wide", width: 200, detail: full, long: "zzz other", want: []string{"zzz other"}, why: "ADR-0471 D5: a whole line is not repeated"},
		{name: "control characters", width: 200, detail: "zzz short", long: "a\x1b[31mred\x1b[0m\rb\tc\x07",
			want: []string{`a\x1b[31mred\x1b[0m\rb\tc\a`}, why: "ADR-0471 D2: every line is escaped"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := ccScreen(t, tc.width, 100, false, planned(), ccCheck("zzz.a1", "fail", tc.detail, tc.long, tc.fixes...))
			if got := ccDetails(ccLines(s, tc.width, 100)); got != nil {
				t.Fatalf("control: a folded check shows details: %q", got)
			}
			s, _ = drive(t, s, keyEnter)

			got := ccDetails(ccLines(s, tc.width, 100))
			want := tc.want
			if tc.joinedIsEnough {
				got, want = ccWords(got), ccWords(want)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("why: %s\ndetails (-want +got):\n%s", tc.why, diff)
			}
			for _, l := range ccLines(s, tc.width, 100) {
				if lipgloss.Width(l) > tc.width {
					t.Errorf("why: details wrap at the width\n%d cells: %q", lipgloss.Width(l), l)
				}
			}
		})
	}
}

func TestChecksEnterFoldsAndUnfolds(t *testing.T) {
	t.Parallel()

	s := ccScreen(t, 200, 100, false, planned(), ccCheck("zzz.a1", "fail", "zzz d", "zzz one\nzzz two"))
	folded := ccLines(s, 200, 100)

	s, _ = drive(t, s, keyEnter)
	open := ccLines(s, 200, 100)
	if got := ccCursor(t, open); !strings.Contains(got, "zzz.a1") {
		t.Errorf("why: ADR-0471 D4: unfolding leaves the cursor on the check\ncursor = %q", got)
	}
	s, _ = drive(t, s, keyEnter)
	if diff := cmp.Diff(folded, ccLines(s, 200, 100)); diff != "" {
		t.Errorf("why: a second Enter folds (-want +got):\n%s", diff)
	}

	s, _ = drive(t, s, keyEnter, keyDown, keyDown)
	if got := ccCursor(t, ccLines(s, 200, 100)); !strings.Contains(got, "zzz two") {
		t.Fatalf("why: ADR-0471 D4: the arrows walk the details\ncursor = %q", got)
	}
	s, _ = drive(t, s, keyEnter)
	lines := ccLines(s, 200, 100)
	if got := ccDetails(lines); got != nil {
		t.Errorf("why: ADR-0471 D5: Enter inside the details folds them\ndetails = %q", got)
	}
	if got := ccCursor(t, lines); !strings.Contains(got, "zzz.a1") {
		t.Errorf("why: ADR-0471 D5: the cursor returns to the check\ncursor = %q", got)
	}
}

func TestChecksEnterAwayFromACheckDoesNothing(t *testing.T) {
	t.Parallel()

	s := ccScreen(t, 200, 100, false, planned(), ccCheck("zzz.a1", "fail", "zzz d", "zzz one"), finished())
	control, _ := drive(t, s, keyUp, keyUp, keyEnter)
	if ccDetails(ccLines(control, 200, 100)) == nil {
		t.Fatalf("control: Enter on the check unfolds: %q", ccLines(control, 200, 100))
	}
	for name, msgs := range map[string][]tea.Msg{"summary": nil, "heading": repeat(keyUp, 10)} {
		before, _ := drive(t, s, msgs...)
		after, cmds := drive(t, before, keyEnter)
		if diff := cmp.Diff(ccLines(before, 200, 100), ccLines(after, 200, 100)); diff != "" || cmds[0] != nil {
			t.Errorf("why: ADR-0471 D5: Enter is off on the %s (-before +after):\n%s", name, diff)
		}
	}
}

func TestChecksFollowEndsWhenTheCursorIsNotOnTheLastRow(t *testing.T) {
	t.Parallel()

	s := ccScreen(t, 200, 100, false, planned(), ccCheck("zzz.a1", "fail", "zzz d", "zzz one"))
	s, _ = drive(t, s, keyEnter)
	s, _ = feed(t, s, ccCheck("zzz.a2", "pass", "zzz d", ""))
	if got := ccCursor(t, ccLines(s, 200, 100)); !strings.Contains(got, "zzz.a1") {
		t.Errorf("why: ADR-0471 D4: the cursor is not on the last row under unfolded details\ncursor = %q", got)
	}
	s, _ = drive(t, s, repeat(keyDown, 10)...)
	s, _ = feed(t, s, ccCheck("zzz.a3", "pass", "zzz d", ""))
	if got := ccCursor(t, ccLines(s, 200, 100)); !strings.Contains(got, "zzz.a3") {
		t.Errorf("why: ADR-0471 D4: on the last row the cursor follows\ncursor = %q", got)
	}
}

func TestChecksUnfoldingScrollsTheDetailsIntoView(t *testing.T) {
	t.Parallel()

	const body = 5
	evs := append(numbered(10), ccCheck("zzz.last", "fail", "zzz d", "zzz one\nzzz two"), finished())
	s := ccScreen(t, 200, body, false, evs...)
	s, _ = drive(t, s, keyUp, keyUp)
	if got := ccCursor(t, ccLines(s, 200, body)); !strings.Contains(got, "zzz.last") {
		t.Fatalf("setup: cursor = %q", got)
	}
	s, _ = drive(t, s, keyEnter)
	lines := ccLines(s, 200, body)
	if diff := cmp.Diff([]string{"zzz one", "zzz two"}, ccDetails(lines)); diff != "" {
		t.Errorf("why: the unfolded details are on the screen (-want +got):\n%s\n%q", diff, lines)
	}
}

func TestChecksDetailsWrapAgainOnResize(t *testing.T) {
	t.Parallel()

	var words []string
	for _, r := range "abcdefghijklmnopqrst" {
		words = append(words, "zzz"+string(r))
	}
	long := strings.Join(words, " ") + "\nsecond"
	s := ccScreen(t, 40, 100, false, planned(), ccCheck("zzz.a1", "fail", "zzz d", long))
	s, _ = drive(t, s, keyEnter)
	narrow := ccLines(s, 40, 100)
	if got := ccDetails(narrow); len(got) < 3 {
		t.Fatalf("setup: the long line does not wrap at 40: %q", got)
	}
	if diff := cmp.Diff(ccWords([]string{long}), ccWords(ccDetails(narrow))); diff != "" {
		t.Errorf("why: wrapping loses no word (-want +got):\n%s", diff)
	}

	s = sized(t, s, 300, 100)
	if diff := cmp.Diff(strings.Split(long, "\n"), ccDetails(ccLines(s, 300, 100))); diff != "" {
		t.Errorf("why: a wide window wraps nothing (-want +got):\n%s", diff)
	}
	s = sized(t, s, 40, 100)
	if diff := cmp.Diff(narrow, ccLines(s, 40, 100)); diff != "" {
		t.Errorf("why: ADR-0471 D4: the cursor is a place, not a screen row (-before +after):\n%s", diff)
	}

	s = sized(t, s, 300, 100)
	s, _ = drive(t, s, repeat(keyDown, 30)...)
	s, _ = drive(t, s, keyEnter, keyEnter, keyDown, keyDown)
	if got := ccCursor(t, ccLines(s, 300, 100)); !strings.Contains(got, "second") {
		t.Fatalf("setup: cursor on the second item, got %q", got)
	}
	s = sized(t, s, 40, 100)
	if got := ccCursor(t, ccLines(s, 40, 100)); !strings.Contains(got, "second") {
		t.Errorf("why: ADR-0471 D4: wrapping above does not move the cursor\ncursor = %q", got)
	}
}

func ccFiltered() []events.Event {
	res := result

	return []events.Event{
		planned(),
		res("A", "zzz.a1", "pass", "block"),
		res("A", "zzz.a2", "fail", "block"),
		res("B", "zzz.b1", "pass", "block"),
		res("B", "zzz.b2", "skip", "block"),
		res("C", "zzz.c1", "pass", "block"),
		res("C", "zzz.c2", "fail", "warn"),
		res("D", "zzz.d1", "needs_input", "block"),
		cpEvent(events.TypeChecksFinished, events.ChecksFinished{Pass: 3, Fail: 2, Skip: 1, NeedsInput: 1}),
	}
}

func TestChecksFilterKeepsProblems(t *testing.T) {
	t.Parallel()

	ref := refLines(report.Symbols, report.NoColor, ccFiltered()...)
	b := slices.Index(ref, report.GroupTitle("B"))
	if b < 1 || ref[b-1] != "" {
		t.Fatalf("setup: no group B in %q", ref)
	}
	want := slices.Concat(ref[:b-1], ref[b+3:])
	want = slices.DeleteFunc(want, func(l string) bool { return strings.Contains(l, "zzz.a1") || strings.Contains(l, "zzz.c1") })

	s := ccScreen(t, 200, 100, false, ccFiltered()...)
	s, _ = drive(t, s, letter('f'))
	if diff := cmp.Diff(append(atEnd(want), "problems only: 3 of 7 checks"), ccLines(s, 200, 100)); diff != "" {
		t.Errorf("why: ADR-0471 D6: pass and skip go with emptied groups, a group keeps its heading, the summary is whole (-want +got):\n%s", diff)
	}
	if got := helpLabels(s.Keys()); !slices.Contains(got, "show all") || slices.Contains(got, "problems only") {
		t.Errorf("why: ADR-0471 D6: the hint turns to show all\nkeys = %q", got)
	}
	s, _ = drive(t, s, letter('f'))
	if diff := cmp.Diff(atEnd(ref), ccLines(s, 200, 100)); diff != "" {
		t.Errorf("why: a second f shows all (-want +got):\n%s", diff)
	}
	if got := helpLabels(s.Keys()); !slices.Contains(got, "problems only") || slices.Contains(got, "show all") {
		t.Errorf("keys = %q", got)
	}
}

func helpLabels(keys []key.Binding) []string {
	var out []string
	for _, k := range keys {
		out = append(out, k.Help().Desc)
	}

	return out
}

func TestChecksFilterOverALiveStream(t *testing.T) {
	t.Parallel()

	s := ccScreen(t, 200, 100, false, planned(), result("A", "zzz.a1", "pass", "block"))
	s, _ = drive(t, s, letter('f'))
	lines := ccLines(s, 200, 100)
	if diff := cmp.Diff([]string{"problems only: 0 of 1 checks"}, lines[:len(lines)-1]); diff != "" {
		t.Errorf("why: nothing but passes leaves no row (-want +got):\n%s", diff)
	}

	s, _ = feed(t, s, result("A", "zzz.a2", "fail", "block"), result("B", "zzz.b1", "pass", "block"), result("C", "zzz.c1", "fail", "warn"))
	view := strings.Join(ccLines(s, 200, 100), "\n")
	for _, want := range []string{report.GroupTitle("A"), "zzz.a2", report.GroupTitle("C"), "zzz.c1", "problems only: 2 of 4 checks"} {
		if !strings.Contains(view, want) {
			t.Errorf("why: ADR-0471 D6: arriving results are filtered too\nview lacks %q:\n%s", want, view)
		}
	}
	for _, bad := range []string{report.GroupTitle("B"), "zzz.a1", "zzz.b1"} {
		if strings.Contains(view, bad) {
			t.Errorf("view shows %q:\n%s", bad, view)
		}
	}
	if got := ccCursor(t, ccLines(s, 200, 100)); !strings.Contains(got, "zzz.c1") {
		t.Errorf("why: the filtered list is followed\ncursor = %q", got)
	}
}

func ccProfiles() []events.Event {
	var out []events.Event
	for _, name := range []string{"zzz-a", "zzz-b"} {
		ck := func(id, status string) events.Event {
			return cpEvent(events.TypeCheckResult, events.CheckResult{
				ID: id, Group: "A", Severity: "block", Status: status, Detail: "zzz d", Long: "zzz long of " + name, Profile: name,
			})
		}
		out = append(out, cpStarted(name, events.ResolveRun), ceError(name, "zzz diag of "+name, 1), cpPlanned(name),
			ck("zzz.a1", "fail"), ck("zzz.a2", "pass"), cpChecked(name))
	}

	return out
}

func TestChecksFilterAndDetailsOutliveProfilesAndReruns(t *testing.T) {
	t.Parallel()

	s := ccScreen(t, 200, 100, true, ccProfiles()...)
	s, _ = drive(t, s, letter('f'))
	s, _ = drive(t, s, repeat(keyUp, 10)...)
	s, _ = drive(t, s, keyDown, keyDown, keyDown)
	if got := ccCursor(t, ccLines(s, 200, 100)); !strings.Contains(got, "zzz.a1") {
		t.Fatalf("setup: cursor = %q", got)
	}
	s, _ = drive(t, s, keyEnter)
	first := ccLines(s, 200, 100)

	s, _ = drive(t, s, cpSelect("zzz-b"))
	view := strings.Join(ccLines(s, 200, 100), "\n")
	for _, want := range []string{"Profile zzz-b", "zzz diag of zzz-b", "zzz.a1", "problems only: 1 of 2 checks"} {
		if !strings.Contains(view, want) {
			t.Errorf("why: ADR-0471 D6, D8: the filter stays, headings and diagnostics are not hidden\nview lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "zzz.a2") || strings.Contains(view, "zzz long of") {
		t.Errorf("why: ADR-0471 D8: details are remembered per profile\n%s", view)
	}

	check := func(step string, s screen) {
		t.Helper()
		lines := ccLines(s, 200, 100)
		if diff := cmp.Diff([]string{"zzz long of zzz-a"}, ccDetails(lines)); diff != "" {
			t.Errorf("why: ADR-0471 D8: %s keeps the unfolded check (-want +got):\n%s", step, diff)
		}
		if !slices.Contains(lines, "problems only: 1 of 2 checks") {
			t.Errorf("why: ADR-0471 D8: %s keeps the filter\n%q", step, lines)
		}
		last := lines[len(lines)-2]
		if !strings.HasPrefix(last, "> ") {
			t.Errorf("why: ADR-0471 D8: after %s the cursor stands at the end\n%q", step, lines)
		}
	}
	back, _ := drive(t, s, cpSelect("zzz-a"))
	check("a profile switch", back)
	if slices.Equal(first, ccLines(back, 200, 100)) {
		t.Fatal("setup: the cursor did not leave the end before the switch")
	}
	again, _ := drive(t, back, keyUp, keyUp, rerunMsg{})
	again, _ = feed(t, again, ccProfiles()...)
	check("a rerun", again)
}

func ccRecheck(t *testing.T, cmds []tea.Cmd) int {
	t.Helper()
	n := 0
	for _, c := range cmds {
		for _, m := range collect(c, time500) {
			if _, ok := m.(recheckMsg); ok {
				n++
			}
		}
	}

	return n
}

func TestChecksRerunKey(t *testing.T) {
	t.Parallel()

	s := ccScreen(t, 200, 100, true, runEvent(events.TypeRunStarted, events.RunStarted{}), planned(), result("A", "zzz.a1", "fail", "block"), finished())
	s, cmds := drive(t, s, letter('c'))
	if n := ccRecheck(t, cmds); n != 0 || slices.Contains(enabledKeys(s), "c") {
		t.Errorf("why: ADR-0471 D7: c is off until pipeline_finished\nasked %d times, enabled = %q", n, enabledKeys(s))
	}
	s, _ = feed(t, s, pipelineDoneEvent("failed", 1))
	if !slices.Contains(enabledKeys(s), "c") {
		t.Fatalf("control: c is on after the run, enabled = %q", enabledKeys(s))
	}
	s, cmds = drive(t, s, letter('c'), letter('c'))
	if n := ccRecheck(t, cmds); n != 1 {
		t.Errorf("why: ADR-0471 D7: a second press before the rerun begins adds nothing\nasked %d times", n)
	}
	if slices.Contains(enabledKeys(s), "c") {
		t.Errorf("why: the key is off once asked\nenabled = %q", enabledKeys(s))
	}
	s, _ = drive(t, s, rerunMsg{})
	s, _ = feed(t, s, pipelineDoneEvent("success", 0))
	_, cmds = drive(t, s, letter('c'))
	if n := ccRecheck(t, cmds); n != 1 {
		t.Errorf("why: the next run can be rerun again\nasked %d times", n)
	}
}

func TestChecksWithoutRecheckHasNoRerunKey(t *testing.T) {
	t.Parallel()

	for _, with := range []bool{true, false} {
		opts := Options{Start: ScreenChecks}
		if with {
			opts.Recheck = func([]Answer) <-chan events.Event { return nil }
		}
		a := sizedApp(t, newApp(opts), 200, 30)
		a, _ = send(t, a, eventMsg{pipelineDoneEvent("success", 0)})
		footer := footerOf(a)
		help := strings.Join(helpText(a), "\n")
		if got := strings.Contains(footer, "c rerun checks"); got != with {
			t.Errorf("why: ADR-0471 D7: recheck = %v\nfooter = %q", with, footer)
		}
		if got := strings.Contains(help, "rerun checks"); got != with {
			t.Errorf("why: ADR-0471 D7: recheck = %v\nhelp:\n%s", with, help)
		}
		a, cmd := send(t, a, letter('c'))
		if got := ccRecheck(t, []tea.Cmd{cmd}) == 1; got != with || a.notice != "" {
			t.Errorf("why: ADR-0471 D7: without Recheck the press is silent\nrecheck = %v, asked = %v, notice = %q", with, got, a.notice)
		}
	}
}

func TestChecksRerunSendsTheAnswersOfTheForm(t *testing.T) {
	t.Parallel()

	for _, filled := range []bool{true, false} {
		for _, stillRead := range []bool{false, true} {
			if filled && stillRead {
				continue
			}
			p := newProbe(2)
			opts := Options{Start: ScreenChecks, Recheck: p.recheck}
			if stillRead {
				opts.Events = make(chan events.Event)
			}
			a := sizedApp(t, newApp(opts), 200, 30)
			var want []Answer
			if filled {
				a, _ = send(t, a, eventMsg{valueField("A", "zzz.a1", "block", "zzz")})
				a, _ = send(t, a, keyI)
				a, _ = send(t, a, keyEnter)
				a, _ = send(t, a, letter('v'))
				var cmd tea.Cmd
				a, cmd = send(t, a, keyEsc)
				sent := answersOf(cmd)
				if len(sent) != 1 {
					t.Fatalf("setup: the form sent %d messages", len(sent))
				}
				want = []Answer{{Store: "zzz-store", Field: "f-zzz", Value: "v"}}
				a, _ = send(t, a, sent[0])
				if !stillRead {
					a, _ = send(t, a, streamDoneMsg{})
				}
			}
			before := len(p.calls)
			a, _ = send(t, a, eventMsg{pipelineDoneEvent("success", 0)})
			for a.active != ScreenChecks {
				a, _ = send(t, a, keyTab)
			}
			var asked []tea.Msg
			for range 2 {
				var cmd tea.Cmd
				a, cmd = send(t, a, letter('c'))
				asked = append(asked, collect(cmd, time500)...)
			}
			if len(asked) != 1 {
				t.Fatalf("filled=%v stillRead=%v: two presses asked %d times: %v", filled, stillRead, len(asked), asked)
			}
			a, cmd := send(t, a, asked[0])
			sent := answersOf(cmd)
			if len(sent) != 1 {
				t.Fatalf("why: ADR-0471 D7: the form answers even with nothing changed\nfilled=%v stillRead=%v messages = %d", filled, stillRead, len(sent))
			}
			send(t, a, sent[0])
			if len(p.calls) != before+1 {
				t.Fatalf("filled=%v stillRead=%v: Recheck calls = %d, want %d", filled, stillRead, len(p.calls), before+1)
			}
			if diff := cmp.Diff(want, p.calls[before], cmpEmpty); diff != "" {
				t.Errorf("why: ADR-0471 D7: the current answers go (filled=%v stillRead=%v)\n(-want +got):\n%s", filled, stillRead, diff)
			}
		}
	}
}

func TestChecksRerunAlreadyQueuedIsNotDoubled(t *testing.T) {
	t.Parallel()

	p := newProbe(3)
	a := sizedApp(t, newApp(Options{Start: ScreenInput, Events: make(chan events.Event), Recheck: p.recheck}), 200, 30)
	a, _ = send(t, a, eventMsg{valueField("A", "zzz.a1", "block", "zzz")})
	a, _ = send(t, a, keyEnter)
	a, _ = send(t, a, letter('v'))
	a, cmd := send(t, a, keyEsc)
	sent := answersOf(cmd)
	if len(sent) != 1 {
		t.Fatalf("setup: the form sent %d messages", len(sent))
	}
	a, _ = send(t, a, sent[0])
	a, _ = send(t, a, eventMsg{pipelineDoneEvent("success", 0)})
	if len(p.calls) != 1 || a.active != ScreenChecks {
		t.Fatalf("setup: one rerun queued behind the stream still read, calls = %d, active = %d", len(p.calls), a.active)
	}
	press := func() int {
		t.Helper()
		var cmd tea.Cmd
		a, cmd = send(t, a, letter('c'))
		before := len(p.calls)
		for _, m := range collect(cmd, time500) {
			next, cmd := send(t, a, m)
			a = next
			for _, got := range answersOf(cmd) {
				a, _ = send(t, a, got)
			}
		}

		return len(p.calls) - before
	}
	if n := press(); n != 0 {
		t.Errorf("why: ADR-0471 D7: a rerun already queued is not doubled\nc added %d", n)
	}

	a, _ = send(t, a, streamDoneMsg{})
	a, _ = send(t, a, eventMsg{pipelineDoneEvent("success", 0)})
	a, _ = send(t, a, keyI)
	a, _ = send(t, a, keyEnter)
	a, _ = send(t, a, letter('w'))
	if got := formAnswers(t, a.screens[ScreenInput]); len(got) != 1 || got[0].Value != "vw" {
		t.Fatalf("setup: the current answer is %+v", got)
	}
	a, _ = send(t, a, keyEsc)
	for range len(a.screens) {
		if a.active != ScreenChecks {
			a, _ = send(t, a, keyTab)
		}
	}
	if a.active != ScreenChecks {
		t.Fatalf("setup: active = %d", a.active)
	}
	before := len(p.calls)
	if n := press(); n != 1 {
		t.Fatalf("why: ADR-0471 D7: once the queued rerun has begun, c works again\nc added %d", n)
	}
	want := []Answer{{Store: "zzz-store", Field: "f-zzz", Value: "vw"}}
	if diff := cmp.Diff(want, p.calls[before]); diff != "" {
		t.Errorf("why: ADR-0471 D7: the current answers go (-want +got):\n%s", diff)
	}
}
