package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const (
	pvHint          = "glci matrix builds the table of jobs, glci diff A B compares two profiles"
	pvOneProfile    = "this run has one profile: glci diff A B compares two"
	pvByFixtures    = "this run goes by fixtures: their sections are on the Checks screen"
	pvNotCreated    = "the pipeline was not created"
	pvWaitingDiffs  = "waiting for the comparison"
	pvNoDifferences = `no differences from baseline "zzz.json"`
	pvNotCompared   = `not compared with baseline "zzz.json": the diagnostics are on the Checks screen`
	pvBaselineTitle = `baseline "zzz.json"`
)

func pvRun(command, profile string) events.Event {
	return cpEvent(events.TypeRunStarted, events.RunStarted{Command: command, Profile: profile})
}

func pvListed(name, source, ref string, unset int) events.Event {
	return cpEvent(events.TypeProfileListed, events.ProfileListed{Name: name, Source: source, Ref: ref, Unset: unset})
}

func pvEnd(status string, counters map[string]int) events.Event {
	return cpEvent(events.TypePipelineFinished, events.PipelineFinished{Status: status, Counters: counters})
}

func pvPair(profile, pair string) events.Event {
	return cpEvent(events.TypeBaselineDiff, events.BaselineDiff{Baseline: "zzz.json", Profile: profile, Pair: pair})
}

func pvList() []events.Event {
	return []events.Event{pvRun("profiles", ""), pvListed("alpha", "api", "main", 0), pvListed("zzz-long-name", "", "", 12), pvEnd("success", nil)}
}

func pvPlain(evs []events.Event) []string {
	var out, errOut strings.Builder
	sink := report.NewPretty(&out, &errOut, report.Symbols, report.NoColor)
	for _, ev := range evs {
		sink.Emit(ev)
	}

	return psLines(out.String())
}

func pvEnabled(s screen) []string {
	var out []string
	for _, b := range s.Keys() {
		if b.Enabled() {
			out = append(out, b.Keys()[0])
		}
	}

	return out
}

func pvView(s screen) []string { return linesOf(s.View(120, 20)) }

func pvScreen(t *testing.T, s profilesScreen, evs ...events.Event) screen {
	t.Helper()
	fed := sized(t, s, 120, 20)
	fed, _ = feed(t, fed, evs...)

	return fed
}

func pvPlainScreen() profilesScreen { return newProfilesScreen(nil, report.Symbols, report.NoColor) }

func pvBaselineScreen() profilesScreen {
	s := pvPlainScreen()
	s.compareWith("zzz.json")

	return s
}

func TestProfilesListIsThePlainTable(t *testing.T) {
	t.Parallel()

	s := pvScreen(t, pvPlainScreen(), pvList()...)

	table := []string{
		"NAME           SOURCE  REF   UNSET",
		"alpha          api     main  0",
		"zzz-long-name  -       -     12",
	}
	if diff := cmp.Diff(append(slices.Clone(table), "glci: success"), pvPlain(pvList())); diff != "" {
		t.Fatalf("control: the plain output of the same events (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(append(slices.Clone(table), "", pvHint), pvView(s)); diff != "" {
		t.Errorf("why: the list is the plain table with a hint under it\nView (-want +got):\n%s", diff)
	}
}

func TestProfilesListIgnoresTheColumnKeys(t *testing.T) {
	t.Parallel()

	s := pvScreen(t, pvPlainScreen(), pvList()...)
	before := pvView(s)
	if diff := cmp.Diff([]string{"up", "down"}, pvEnabled(s)); diff != "" {
		t.Errorf("why: a list has no pipelines to switch between or to compare\nenabled keys (-want +got):\n%s", diff)
	}
	if got := len(s.Keys()); got != 7 {
		t.Errorf("why: disabled keys stay listed for the help\nKeys holds %d bindings, want 7", got)
	}
	after, cmds := drive(t, s, keyRight, keyLeft, keyH, keyL, keyP, keyM, keyD)
	if diff := cmp.Diff(before, pvView(after)); diff != "" {
		t.Errorf("why: the list view does not change\nView (-before +after):\n%s", diff)
	}
	if got := psSelected(cmds); len(got) != 0 {
		t.Errorf("why: a list selects no profile\nprofileSelectedMsg = %+v", got)
	}
}

func TestProfilesListScrollsUnderItsHeading(t *testing.T) {
	t.Parallel()

	evs := []events.Event{pvRun("profiles", "")}
	for i := range 20 {
		evs = append(evs, pvListed(fmt.Sprintf("zzz-%02d", i), "web", "main", 0))
	}
	evs = append(evs, pvEnd("success", nil))
	s := sized(t, pvPlainScreen(), 120, 5)
	s, _ = feed(t, s, evs...)
	view := func(s screen) []string { return linesOf(s.View(120, 5)) }

	const heading = "NAME    SOURCE  REF   UNSET"
	row := func(i int) string { return fmt.Sprintf("zzz-%02d  web     main  0", i) }
	for _, step := range []struct {
		why  string
		keys []tea.Msg
		want []string
	}{
		{why: "the top", want: []string{heading, row(0), row(1), row(2), row(3)}},
		{why: "up at the top", keys: []tea.Msg{keyUp, keyK}, want: []string{heading, row(0), row(1), row(2), row(3)}},
		{why: "down moves the rows only", keys: []tea.Msg{keyDown, keyJ}, want: []string{heading, row(2), row(3), row(4), row(5)}},
		{why: "the end holds the hint", keys: slices.Repeat([]tea.Msg{keyDown}, 40), want: []string{heading, row(18), row(19), "", pvHint}},
	} {
		s, _ = drive(t, s, step.keys...)
		if diff := cmp.Diff(step.want, view(s)); diff != "" {
			t.Errorf("why: %s\nView (-want +got):\n%s", step.why, diff)
		}
	}
}

func TestProfilesListBeforeItsFirstRowAndAfterAFailure(t *testing.T) {
	t.Parallel()

	diag := cpEvent(events.TypeError, events.Error{Message: "zzz broken profiles"})
	tests := []struct {
		name string
		why  string
		evs  []events.Event
		want []string
	}{
		{name: "running", why: "no row yet", evs: []events.Event{pvRun("profiles", "")}, want: []string{"waiting for profiles…"}},
		{name: "failed", why: "the diagnostics are elsewhere", evs: []events.Event{pvRun("profiles", ""), diag, pvEnd("failed", nil)}, want: []string{reNothing}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := pvScreen(t, pvPlainScreen(), tt.evs...)
			if diff := cmp.Diff(tt.want, pvView(s)); diff != "" {
				t.Errorf("why: %s\nView (-want +got):\n%s", tt.why, diff)
			}
			if diff := cmp.Diff([]string{"up", "down"}, pvEnabled(s)); diff != "" {
				t.Errorf("why: the command alone makes it a list\nenabled keys (-want +got):\n%s", diff)
			}
		})
	}
}

func pvApp(t *testing.T, opts Options, evs ...events.Event) app {
	t.Helper()
	opts.Style = report.Symbols
	a := newApp(opts)
	a = psDeliver(t, a, tea.WindowSizeMsg{Width: 120, Height: 22})
	for _, ev := range evs {
		a = psDeliver(t, a, eventMsg{ev})
	}

	return a
}

func pvTab(a app, id ScreenID) []string { return linesOf(a.screens[id].View(120, 20)) }

func TestOtherScreensOfTheProfilesList(t *testing.T) {
	t.Parallel()

	a := pvApp(t, Options{Start: ScreenProfiles}, pvList()...)

	if got := pvTab(a, ScreenTree); got[0] != reNoPipeline {
		t.Errorf("why: the command resolves no pipeline\nTree = %q", got)
	}
	want := "no job details in this run: glci show <job> has them"
	if got := pvTab(a, ScreenJob); got[0] != want {
		t.Errorf("why: no profile is active, the hint names none\nJob = %q, want %q", got[0], want)
	}
	checks := strings.Join(pvTab(a, ScreenChecks), "\n")
	for _, line := range pvPlain(pvList()) {
		if !strings.Contains(checks, line) {
			t.Errorf("why: Checks carries what plain prints\nChecks lacks %q:\n%s", line, checks)
		}
	}
}

func TestBrokenConfigurationLeavesTheDiagnosticsOnChecks(t *testing.T) {
	t.Parallel()

	a := pvApp(t, Options{Start: ScreenProfiles},
		pvRun("profiles", ""),
		cpEvent(events.TypeError, events.Error{Message: "zzz broken profiles"}),
		pvEnd("failed", nil))

	if diff := cmp.Diff([]string{reNothing}, pvTab(a, ScreenProfiles)); diff != "" {
		t.Errorf("Profiles (-want +got):\n%s", diff)
	}
	if got := strings.Join(pvTab(a, ScreenChecks), "\n"); !strings.Contains(got, "zzz broken profiles") {
		t.Errorf("why: the diagnostic is on Checks\nChecks:\n%s", got)
	}
}

func TestBaselineViewStates(t *testing.T) {
	t.Parallel()

	single := []events.Event{pvRun("diff", "default"), psResolved(psPipeline("", psJob("build", true)))}
	tests := []struct {
		name string
		why  string
		evs  []events.Event
		want []string
	}{
		{name: "before any event", why: "no end yet", want: []string{pvBaselineTitle, pvWaitingDiffs}},
		{name: "resolved, not finished", why: "the comparison follows the resolve", evs: single, want: []string{pvBaselineTitle, pvWaitingDiffs}},
		{name: "compared, no pairs", why: "the counter says it was compared", evs: append(slices.Clone(single), pvEnd("success", map[string]int{"baseline_diffs": 0})), want: []string{pvBaselineTitle, pvNoDifferences}},
		{name: "no counter", why: "nothing was compared", evs: []events.Event{pvRun("diff", ""), pvEnd("failed", map[string]int{"errors": 1})}, want: []string{pvBaselineTitle, pvNotCompared}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := pvScreen(t, pvBaselineScreen(), tt.evs...)
			if diff := cmp.Diff(tt.want, pvView(s)); diff != "" {
				t.Errorf("why: %s\nView (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func pvBaselineStream() []events.Event {
	return []events.Event{
		pvRun("diff", ""),
		psStarted("zzz-a"), psResolved(psA()),
		psStarted("zzz-b"), psResolved(psB()),
		pvPair("zzz-a", "run_only"),
		pvPair("zzz-gone", "baseline_only"),
		pvEnd("success", map[string]int{"baseline_diffs": 2}),
	}
}

func TestBaselineViewShowsEveryPairAsPlain(t *testing.T) {
	t.Parallel()

	plain := pvPlain(pvBaselineStream()[5:7])
	joined := strings.Join(plain, "\n")
	for _, name := range []string{"zzz-a", "zzz-gone"} {
		if !strings.Contains(joined, name) {
			t.Fatalf("control: the plain output lacks the pair of %s:\n%s", name, joined)
		}
	}
	s := pvScreen(t, pvBaselineScreen(), pvBaselineStream()...)
	want := append([]string{pvBaselineTitle}, plain...)
	if diff := cmp.Diff(want, pvView(s)); diff != "" {
		t.Errorf("why: the pairs are the lines of plain, in order of arrival\nView (-want +got):\n%s", diff)
	}
}

func TestBaselineViewWrapsAndScrollsToTheEnd(t *testing.T) {
	t.Parallel()

	const width = 40
	plain := strings.Join(pvPlain(pvBaselineStream()[5:7]), " ")
	tall, _ := feed(t, sized(t, pvBaselineScreen(), width, 60), pvBaselineStream()...)
	lines := linesOf(tall.View(width, 60))
	for _, l := range lines {
		if got := lipgloss.Width(l); got > width {
			t.Errorf("line of %d columns, want at most %d: %q", got, width, l)
		}
	}
	if diff := cmp.Diff(strings.Fields(plain), strings.Fields(strings.Join(lines[1:], " "))); diff != "" {
		t.Errorf("why: a narrow window loses no word of the difference (-want +got):\n%s", diff)
	}

	const height = 5
	low, _ := feed(t, sized(t, pvBaselineScreen(), width, height), pvBaselineStream()...)
	low, _ = drive(t, low, slices.Repeat([]tea.Msg{keyDown}, 2*len(lines))...)
	got := linesOf(low.View(width, height))
	if got[len(got)-1] != lines[len(lines)-1] {
		t.Errorf("last line after scrolling = %q, want %q", got[len(got)-1], lines[len(lines)-1])
	}
}

func TestBaselineViewAndTheMatrix(t *testing.T) {
	t.Parallel()

	s := pvScreen(t, pvBaselineScreen(), pvBaselineStream()...)
	baseline := pvView(s)

	if diff := cmp.Diff([]string{"m", "d", "up", "down"}, pvEnabled(s)); diff != "" {
		t.Errorf("why: columns are not on the screen\nenabled keys (-want +got):\n%s", diff)
	}
	ignored, cmds := drive(t, s, keyRight, keyLeft, keyP)
	if diff := cmp.Diff(baseline, pvView(ignored)); diff != "" {
		t.Errorf("why: left, right and p do nothing here\nView (-before +after):\n%s", diff)
	}
	if got := psSelected(cmds); len(got) != 0 {
		t.Errorf("profileSelectedMsg = %+v", got)
	}

	matrix, _ := drive(t, ignored, keyM)
	if got := pvView(matrix)[0]; got != "[* zzz-a]  zzz-b" {
		t.Fatalf("why: m shows the matrix, the cursor never moved\nheader = %q", got)
	}
	if diff := cmp.Diff([]string{"left", "right", "p", "m", "d", "up", "down"}, pvEnabled(matrix)); diff != "" {
		t.Errorf("why: the matrix has columns\nenabled keys (-want +got):\n%s", diff)
	}
	picked, cmds := drive(t, matrix, keyRight, keyP)
	if got := pvView(picked)[0]; got != "zzz-a  [* zzz-b]" {
		t.Errorf("why: right and p work in the matrix\nheader = %q", got)
	}
	if got := psSelected(cmds); len(got) != 1 || got[0].name != "zzz-b" {
		t.Errorf("why: the other screens follow the pick\nprofileSelectedMsg = %+v", got)
	}

	back, _ := drive(t, picked, keyD)
	if diff := cmp.Diff(baseline, pvView(back)); diff != "" {
		t.Errorf("why: d returns to the baseline, whatever profile is active\nView (-want +got):\n%s", diff)
	}
}

func TestAppWithABaselineOptionStartsInTheBaselineView(t *testing.T) {
	t.Parallel()

	a := pvApp(t, Options{Start: ScreenProfiles, Baseline: "zzz.json"})
	if diff := cmp.Diff([]string{pvBaselineTitle, pvWaitingDiffs}, pvTab(a, ScreenProfiles)); diff != "" {
		t.Errorf("Profiles (-want +got):\n%s", diff)
	}
}

func pvSingle(r events.PipelineResolved, command string) []events.Event {
	r.Profile = ""

	return []events.Event{pvRun(command, "default"), psResolved(r), psFinished()}
}

func TestImplicitColumnOfARunWithoutProfiles(t *testing.T) {
	t.Parallel()

	evs := pvSingle(psA(), "check")
	s := pvScreen(t, pvPlainScreen(), evs[:2]...)
	if got := pvView(s)[0]; got != "[* default]" {
		t.Fatalf("why: one column named after run_started.profile\nheader = %q", got)
	}
	if !strings.Contains(strings.Join(pvView(s), "\n"), "build") {
		t.Errorf("why: the column holds the matrix\nView = %q", pvView(s))
	}
	open, _ := drive(t, s, keyD)
	want := `pick another profile with ←/→ to diff against "default"`
	if got := pvView(open)[1]; got != want {
		t.Errorf("why: before the end the text is as before\nbody = %q, want %q", got, want)
	}
	done, _ := feed(t, open, evs[2])
	if diff := cmp.Diff([]string{"[* default]", pvOneProfile}, pvView(done)); diff != "" {
		t.Errorf("why: after the end a run of one profile has nothing to compare\nView (-want +got):\n%s", diff)
	}
}

func TestImplicitColumnIsNotSelected(t *testing.T) {
	t.Parallel()

	evs := pvSingle(psA(), "check")
	evs = append(evs[:2], cpEvent(events.TypeCheckResult, events.CheckResult{ID: "zzz.check", Group: "A", Severity: "block", Status: "fail", Detail: "zzz detail"}), psFinished())

	_, cmds := drive(t, sized(t, pvPlainScreen(), 120, 20), eventMsg{evs[0]}, eventMsg{evs[1]}, eventMsg{evs[2]}, eventMsg{evs[3]}, keyRight, keyP, keyD, keyM)
	if got := psSelected(cmds); len(got) != 0 {
		t.Errorf("why: the events name no profile, so none is selected\nprofileSelectedMsg = %+v", got)
	}

	a := pvApp(t, Options{Start: ScreenProfiles}, evs...)
	alone := map[ScreenID]screen{
		ScreenChecks: newChecksScreen(report.Symbols, report.NoColor, false),
		ScreenTree:   newTreeScreen(false, report.Symbols, report.NoColor),
		ScreenJob:    newJobScreen(report.NoColor),
	}
	for id, s := range alone {
		s = sized(t, s, 120, 20)
		s, _ = feed(t, s, evs...)
		if diff := cmp.Diff(linesOf(s.View(120, 20)), pvTab(a, id)); diff != "" {
			t.Errorf("why: the implicit column does not reach screen %d\n(-without +with):\n%s", id, diff)
		}
	}
}

func TestImplicitColumnOfAPipelineNotCreated(t *testing.T) {
	t.Parallel()

	s := pvScreen(t, pvPlainScreen(), pvSingle(events.PipelineResolved{}, "check")...)
	if diff := cmp.Diff([]string{"[* default]", pvNotCreated}, pvView(s)); diff != "" {
		t.Errorf("why: an empty table would say nothing\nView (-want +got):\n%s", diff)
	}

	named := pvScreen(t, pvPlainScreen(), psStarted("zzz-a"), psResolved(events.PipelineResolved{Profile: "zzz-a"}), psFinished())
	if got := strings.Join(pvView(named), "\n"); strings.Contains(got, pvNotCreated) {
		t.Errorf("why: the matrix of a named profile is unchanged\nView = %q", got)
	}
}

func TestSuccessWithoutAnyPipeline(t *testing.T) {
	t.Parallel()

	s := pvScreen(t, pvPlainScreen(), pvRun("check", "default"), pvEnd("success", nil))
	if diff := cmp.Diff([]string{reNoPipeline}, pvView(s)); diff != "" {
		t.Errorf("View (-want +got):\n%s", diff)
	}
}

func TestFixtureStreamGivesNoColumns(t *testing.T) {
	t.Parallel()

	r := psA()
	r.Profile = ""
	evs := []events.Event{
		pvRun("check", "default"),
		cpEvent(events.TypeFixtureStarted, events.FixtureStarted{Path: "zzz/a.yml", Profile: "default"}),
		psResolved(r),
	}
	s := pvScreen(t, pvPlainScreen(), evs...)
	if diff := cmp.Diff([]string{"waiting for profiles…"}, pvView(s)); diff != "" {
		t.Errorf("why: a fixture is not a profile\nView (-want +got):\n%s", diff)
	}
	for _, status := range []string{"success", "failed"} {
		done, _ := feed(t, s, pvEnd(status, nil))
		if diff := cmp.Diff([]string{pvByFixtures}, pvView(done)); diff != "" {
			t.Errorf("why: the sections are on Checks (%s)\nView (-want +got):\n%s", status, diff)
		}
	}
}

func TestRerunRebuildsTheColumns(t *testing.T) {
	t.Parallel()

	fixtures := []events.Event{
		pvRun("check", "default"),
		cpEvent(events.TypeFixtureStarted, events.FixtureStarted{Path: "zzz/a.yml", Profile: "default"}),
		psFinished(),
	}
	named := []events.Event{pvRun("check", ""), psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"), psResolved(psB()), psFinished()}
	single := pvSingle(psA(), "check")

	tests := []struct {
		name   string
		why    string
		before []events.Event
		keys   []tea.Msg
		after  []events.Event
		header string
	}{
		{name: "named, then one profile", why: "the named columns leave with the run", before: named, keys: []tea.Msg{keyRight, keyP}, after: single, header: "[* default]"},
		{name: "one profile, then named", why: "the implicit column leaves with the run", before: single, after: named, header: "[* zzz-a]  zzz-b"},
		{name: "fixtures, then one profile", why: "the fixtures of the run before do not hold", before: fixtures, after: single, header: "[* default]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := pvScreen(t, pvPlainScreen(), tt.before...)
			s, _ = drive(t, s, tt.keys...)
			s, _ = drive(t, s, rerunMsg{})
			if diff := cmp.Diff([]string{"waiting for profiles…"}, pvView(s)); diff != "" {
				t.Errorf("why: %s\nafter rerun (-want +got):\n%s", tt.why, diff)
			}
			s, _ = feed(t, s, tt.after...)
			if got := pvView(s)[0]; got != tt.header {
				t.Errorf("why: %s\nheader = %q, want %q", tt.why, got, tt.header)
			}
		})
	}
}

func TestProfilesHeaderEscapesControlCharacters(t *testing.T) {
	t.Parallel()

	const name = "zzz\x1b[31m\nred"
	r := psA()
	for _, tt := range []struct {
		name string
		evs  []events.Event
	}{
		{name: "named", evs: []events.Event{psStarted(name)}},
		{name: "implicit", evs: []events.Event{pvRun("check", name), psResolved(events.PipelineResolved{Created: true, Stages: r.Stages, Jobs: r.Jobs})}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := pvScreen(t, pvPlainScreen(), tt.evs...)
			got := pvView(s)[0]
			if want := `[* zzz\x1b[31m\nred]`; got != want {
				t.Errorf("header = %q, want %q", got, want)
			}
		})
	}
}
