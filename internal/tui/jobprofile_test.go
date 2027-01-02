package tui

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func jdEvent(group func(string) []events.JobShown) events.Event {
	return events.Event{Data: JobDetails{Group: group}}
}

func jdShown(name string) events.JobShown {
	j := jobFixture(name, 0)
	j.Job, j.Stage = name, "zzz-stage"

	return j
}

// jdGroups answers for the names it was given and fails the test for any other
func jdGroups(t *testing.T, asked *[]string, groups map[string][]events.JobShown) events.Event {
	t.Helper()

	return jdEvent(func(name string) []events.JobShown {
		t.Helper()
		got, ok := groups[name]
		if !ok {
			t.Fatalf("the screen asked for the details of %q", name)
		}
		if asked != nil {
			*asked = append(*asked, name)
		}

		return got
	})
}

func jdPipeline(profile string, names ...string) events.Event {
	r := events.PipelineResolved{Profile: profile, Created: true, Stages: []string{"build"}}
	for _, n := range names {
		r.Jobs = append(r.Jobs, cursorJob(n, "build"))
	}

	return treeEvent(r)
}

func jdJob(t *testing.T, msgs ...tea.Msg) screen {
	t.Helper()
	var s screen = newJobScreen(report.NoColor)
	s = sized(t, s, 160, 20)
	s, _ = drive(t, s, msgs...)

	return s
}

func jdFirst(s screen) string { return linesOf(s.View(160, 20))[0] }

func TestJobScreenSaysWhyItHasNoJob(t *testing.T) {
	t.Parallel()

	ev := func(e events.Event) tea.Msg { return eventMsg{e} }
	choose := profileSelectedMsg{name: "zzz-p"}
	failed := profileSelectedMsg{name: "zzz-p", failed: true}
	open := openJobMsg{name: "zzz-gone"}
	tests := []struct {
		name string
		why  string
		in   []tea.Msg
		want string
	}{
		{"running", "no pipeline yet", []tea.Msg{ev(reRun("check"))}, "waiting for the job"},
		{"running, a job chosen", "no pipeline yet", []tea.Msg{ev(reRun("check")), open}, "waiting for the job"},
		{"running show, no job yet", "the requested job is still to come", []tea.Msg{ev(reRun("show")), ev(jdPipeline("", "zzz-a"))}, "waiting for the job"},
		{"profile failed during the run", "a failed profile is no longer waited for", []tea.Msg{ev(reRun("matrix")), failed}, `profile "zzz-p" failed to resolve`},
		{"profile failed after the run", "it wins over the end of the run", []tea.Msg{ev(reRun("matrix")), failed, ev(reEnd("failed"))}, `profile "zzz-p" failed to resolve`},
		{"failed end without a pipeline", "the text of Tree", []tea.Msg{ev(reRun("check")), ev(reEnd("failed"))}, reNothing},
		{"successful end without a pipeline", "the text of Tree", []tea.Msg{ev(reRun("check")), ev(reEnd("success"))}, reNoPipeline},
		{"show failed without a job", "the pipeline resolved, the job did not come", []tea.Msg{ev(reRun("show")), ev(jdPipeline("", "zzz-a")), ev(reEnd("failed"))}, reNothing},
		{"not created", "no pipeline to pick from", []tea.Msg{ev(treeEvent(events.PipelineResolved{})), ev(reEnd("success")), open}, "the pipeline was not created"},
		{"no job selected", "the hint points at Tree", []tea.Msg{ev(reRun("check")), ev(jdPipeline("", "zzz-a")), ev(reEnd("success"))}, "no job selected: press Enter on a job of the Tree screen"},
		{"no job selected while running", "the pipeline is there already", []tea.Msg{ev(reRun("check")), ev(jdPipeline("", "zzz-a"))}, "no job selected: press Enter on a job of the Tree screen"},
		{"not in the pipeline", "without a profile none is named", []tea.Msg{ev(jdPipeline("", "zzz-a")), open}, `job "zzz-gone" is not in the pipeline`},
		{"not in the pipeline of the profile", "the profile is named", []tea.Msg{ev(jdPipeline("zzz-p", "zzz-a")), choose, open}, `job "zzz-gone" is not in the pipeline of profile "zzz-p"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := jdFirst(jdJob(t, tt.in...)); got != tt.want {
				t.Errorf("why: ADR-0472 D9: %s\nfirst line = %q, want %q", tt.why, got, tt.want)
			}
		})
	}
}

func TestJobScreenNamesTheShowCommandOfAnotherJob(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ profile, want string }{
		{"", `no details of "zzz-other" in this run: glci show "zzz-other" with the same flags has them`},
		{"zzz-p", `no details of "zzz-other" in this run: glci show "zzz-other" --profile "zzz-p" with the same flags has them`},
	} {
		t.Run("profile="+tt.profile, func(t *testing.T) {
			t.Parallel()

			s := jdJob(t, eventMsg{reRun("show")}, eventMsg{jdPipeline(tt.profile, "zzz-asked", "zzz-other")},
				eventMsg{jobShownEvent(jdShown("zzz-asked"))}, eventMsg{reEnd("success")})
			if got, want := jdFirst(s), "zzz-asked  stage: zzz-stage  status: created  instance 1/1"; got != want {
				t.Fatalf("why: ADR-0472 D9: without a choice show has the requested job open\nfirst line = %q, want %q", got, want)
			}
			s, _ = drive(t, s, openJobMsg{name: "zzz-other"})
			if got := jdFirst(s); got != tt.want {
				t.Errorf("why: ADR-0472 D9: show has the details of its job alone\nfirst line = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestJobScreenOpensTheFirstStartedJobOfARun(t *testing.T) {
	t.Parallel()

	s := jdJob(t, eventMsg{reRun("run")}, eventMsg{jdPipeline("", "zzz-a", "zzz-b")},
		eventMsg{jdGroups(t, nil, map[string][]events.JobShown{"zzz-b": {jdShown("zzz-b")}})},
		eventMsg{startedEvent("zzz-b")}, eventMsg{startedEvent("zzz-a")})
	if got, want := jdFirst(s), "zzz-b  stage: zzz-stage  status: running  instance 1/1"; got != want {
		t.Errorf("why: ADR-0472 D9/D10: run opens the first started job, running, with its details\nfirst line = %q, want %q", got, want)
	}
}

func TestJobScreenOfAStartedJobHasItsDetails(t *testing.T) {
	t.Parallel()

	s := jdJob(t, eventMsg{reRun("run")}, eventMsg{jdPipeline("", "zzz-a")},
		eventMsg{jdGroups(t, nil, map[string][]events.JobShown{"zzz-a": {jdShown("zzz-a")}})},
		openJobMsg{name: "zzz-a"})
	if got, want := jdFirst(s), "zzz-a  stage: zzz-stage  status: created  instance 1/1"; got != want {
		t.Fatalf("control: before the start\nfirst line = %q, want %q", got, want)
	}
	s, _ = feed(t, s, startedEvent("zzz-a"))
	if got, want := jdFirst(s), "zzz-a  stage: zzz-stage  status: running  instance 1/1"; got != want {
		t.Errorf("why: ADR-0472 D10: a job known before it started is running\nfirst line = %q, want %q", got, want)
	}
	if got := jobBody(s, 160, 20)[0]; got != "> stage: build" {
		t.Errorf("why: ADR-0472 D10: Config of a started job\nfirst body line = %q", got)
	}
	enabled := false
	for _, b := range s.Keys() {
		if slices.Contains(b.Keys(), "x") {
			enabled = b.Enabled()
		}
	}
	if !enabled {
		t.Error("why: ADR-0472 D10: x explains a key of a started job\nthe x binding is disabled")
	}
	s, _ = drive(t, s, keyRight)
	if got := jobBody(s, 160, 20); !slices.Contains(got, "* #2 matched $B") {
		t.Errorf("why: ADR-0472 D10: Rules of a started job\nbody = %q", got)
	}
}

func jdInstances(stage string) []events.JobShown {
	var out []events.JobShown
	for i, name := range []string{"zzz-m: [a]", "zzz-m: [b]"} {
		j := jdShown(name)
		j.Job, j.Instance, j.Stage = "zzz-m", i, stage
		out = append(out, j)
	}

	return out
}

func TestJobScreenSwitchesOnlyBetweenInstancesOfTheJob(t *testing.T) {
	t.Parallel()

	group := jdInstances("zzz-stage")
	s := jdJob(t, eventMsg{jdPipeline("", "zzz-m: [a]", "zzz-m: [b]", "zzz-z")},
		eventMsg{jdGroups(t, nil, map[string][]events.JobShown{"zzz-m: [a]": group, "zzz-m: [b]": group})},
		openJobMsg{name: "zzz-m: [b]"})
	header := func(n int) string {
		return fmt.Sprintf("zzz-m: [%s]  stage: zzz-stage  status: created  instance %d/2", []string{"a", "b"}[n-1], n)
	}
	for i, st := range []struct {
		key tea.Msg
		n   int
	}{{nil, 2}, {keyNext, 1}, {keyNext, 2}, {keyNext, 1}, {keyPrev, 2}} {
		if st.key != nil {
			s, _ = drive(t, s, st.key)
		}
		if got := jdFirst(s); got != header(st.n) {
			t.Errorf("why: ADR-0472 D9: [ and ] stay among the instances of the job\nstep %d: first line = %q, want %q", i, got, header(st.n))
		}
	}
}

func TestJobScreenFollowsTheProfileAndKeepsJobAndTab(t *testing.T) {
	t.Parallel()

	var asked []string
	group := func(stage string) events.Event {
		g := jdInstances(stage)

		return jdGroups(t, &asked, map[string][]events.JobShown{"zzz-m: [a]": g, "zzz-m: [b]": g})
	}
	names := []string{"zzz-m: [a]", "zzz-m: [b]"}
	s := jdJob(t,
		eventMsg{jdPipeline("zzz-one", names...)}, eventMsg{group("zzz-first")},
		eventMsg{jdPipeline("zzz-two", names...)}, eventMsg{group("zzz-second")},
		profileSelectedMsg{name: "zzz-one"}, openJobMsg{name: "zzz-m: [b]"})
	if got, want := jdFirst(s), "zzz-m: [b]  stage: zzz-first  status: created  instance 2/2"; got != want {
		t.Fatalf("why: ADR-0472 D3: the details belong to the pipeline they followed\nfirst line = %q, want %q", got, want)
	}
	if diff := cmp.Diff("zzz-m: [b]", asked[len(asked)-1]); diff != "" {
		t.Errorf("why: the held name is asked for (-want +got):\n%s", diff)
	}
	s, _ = drive(t, s, keyDown, keyDown)
	if body := jobBody(s, 160, 20); body[0] != "  stage: build" {
		t.Fatalf("control: the cursor left the first line\nfirst body line = %q", body[0])
	}
	s, _ = drive(t, s, profileSelectedMsg{name: "zzz-two"})
	if got, want := jdFirst(s), "zzz-m: [b]  stage: zzz-second  status: created  instance 2/2"; got != want {
		t.Errorf("why: ADR-0472 D9: the same job in the new profile\nfirst line = %q, want %q", got, want)
	}
	if body := jobBody(s, 160, 20); body[0] != "> stage: build" {
		t.Errorf("why: ADR-0472 D9: the cursor starts again\nfirst body line = %q", body[0])
	}
	s, _ = drive(t, s, keyRight, profileSelectedMsg{name: "zzz-one"})
	if got := jobTabOf(t, s); got != tabRules {
		t.Errorf("why: ADR-0472 D9: the tab stays\ntab = %d, want %d", got, tabRules)
	}
}

func TestJobScreenResetsTheScrollOnAProfileChange(t *testing.T) {
	t.Parallel()

	var log []tea.Msg
	for i := range 40 {
		log = append(log, eventMsg{jobLogEvent("zzz-a", fmt.Sprintf("line %02d", i))})
	}
	group := jdGroups(t, nil, map[string][]events.JobShown{"zzz-a": {jdShown("zzz-a")}})
	s := jdJob(t, append([]tea.Msg{eventMsg{jdPipeline("zzz-one", "zzz-a")}, eventMsg{group}, eventMsg{jdPipeline("zzz-two", "zzz-a")}, eventMsg{group},
		profileSelectedMsg{name: "zzz-one"}, openLogMsg{name: "zzz-a"}}, log...)...)
	s, _ = drive(t, s, append(repeat(keyUp, 100), repeat(keyDown, 5)...)...)
	if got := jobBody(s, 160, 20)[0]; got != "line 05" {
		t.Fatalf("control: the log scrolled\nfirst body line = %q", got)
	}
	s, _ = drive(t, s, profileSelectedMsg{name: "zzz-two"})
	rows := jobBody(s, 160, 20)
	if got := rows[len(rows)-1]; got != "line 39" {
		t.Errorf("why: ADR-0472 D9, ADR-0473 D8, D9: the scroll starts again, which for Log is the end\nlast body line = %q", got)
	}
}

// --fixtures resolves one section after another under one run
func TestJobScreenTakesTheDetailsOfTheLastSection(t *testing.T) {
	t.Parallel()

	group := func(stage string) events.Event {
		j := jdShown("zzz-a")
		j.Stage = stage

		return jdGroups(t, nil, map[string][]events.JobShown{"zzz-a": {j}})
	}
	for _, profile := range []string{"", "zzz-p"} {
		s := jdJob(t, eventMsg{jdPipeline(profile, "zzz-a")}, eventMsg{group("zzz-first")}, openJobMsg{name: "zzz-a"},
			eventMsg{jdPipeline(profile, "zzz-a")}, eventMsg{group("zzz-second")})
		if got, want := jdFirst(s), "zzz-a  stage: zzz-second  status: created  instance 1/1"; got != want {
			t.Errorf("why: ADR-0472 D3: the last pipeline_resolved of the profile\nprofile %q: first line = %q, want %q", profile, got, want)
		}
	}
}

func TestJobScreenRerunDropsTheDetailsAndKeepsTheJob(t *testing.T) {
	t.Parallel()

	group := func(stage string) events.Event {
		j := jdShown("zzz-a")
		j.Stage = stage

		return jdGroups(t, nil, map[string][]events.JobShown{"zzz-a": {j}})
	}
	s := jdJob(t, eventMsg{jdPipeline("", "zzz-a")}, eventMsg{group("zzz-old")}, openJobMsg{name: "zzz-a"}, keyRight, rerunMsg{})
	if got := jdFirst(s); got != "waiting for the job" {
		t.Errorf("why: ADR-0472 D7: the details of the run before are gone\nfirst line = %q", got)
	}
	s, _ = drive(t, s, eventMsg{jdPipeline("", "zzz-a")}, eventMsg{group("zzz-new")})
	if got, want := jdFirst(s), "zzz-a  stage: zzz-new  status: created  instance 1/1"; got != want || jobTabOf(t, s) != tabRules {
		t.Errorf("why: ADR-0472 D7: job and tab stay\nfirst line = %q, tab = %d; want %q, %d", got, jobTabOf(t, s), want, tabRules)
	}
}

func TestProfilesFailedWhileTheRunGoesOnIsSaidOnJobAndTree(t *testing.T) {
	t.Parallel()

	a := newApp(Options{Start: ScreenProfiles, Style: report.Symbols, Depth: report.NoColor})
	a = psDeliver(t, a, tea.WindowSizeMsg{Width: 100, Height: 42})
	a = psDeliver(t, a, eventMsg{psStarted("zzz-a")})
	first := func(id ScreenID) string { return linesOf(a.screens[id].View(100, 40))[0] }
	if job, tree := first(ScreenJob), first(ScreenTree); job != "waiting for the job" || tree != "waiting for the pipeline" {
		t.Fatalf("control: while the profile resolves\nJob = %q, Tree = %q", job, tree)
	}
	a = psDeliver(t, a, eventMsg{psStarted("zzz-b")})
	want := `profile "zzz-a" failed to resolve`
	if job, tree := first(ScreenJob), first(ScreenTree); job != want || tree != want {
		t.Errorf("why: ADR-0472 D9: the next profile started, so this one failed, though the run goes on\nJob = %q, Tree = %q, want %q", job, tree, want)
	}
}

func TestChecksScreenKeepsNoJobDetails(t *testing.T) {
	t.Parallel()

	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 100, 20)
	s, _ = feed(t, s, scenario()...)
	before := s.View(100, 20)
	s, _ = feed(t, s, jdEvent(func(string) []events.JobShown { return nil }))
	if diff := cmp.Diff(before, s.View(100, 20)); diff != "" {
		t.Errorf("why: ADR-0472 D2: Checks does not keep the job details\n(-before +after):\n%s", diff)
	}
}

func TestJobScreenPutsOnlyShellSafeNamesIntoTheCommand(t *testing.T) {
	t.Parallel()

	for name, arg := range map[string]string{
		"zzz-unit":        `"zzz-unit"`,
		"zzz: [a b, 1.2]": `"zzz: [a b, 1.2]"`,
		"größe":           `"größe"`,
		"zzz $(id)":       "<job>",
		"zzz `id`":        "<job>",
		"zzz %PATH%":      "<job>",
		"zzz!":            "<job>",
		"zzz\\":           "<job>",
		"zzz\"; id":       "<job>",
		"zzz\u201d; id":   "<job>",
		"zzz\nid":         "<job>",
		"--cwd=/zzz":      "<job>",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := jdJob(t, eventMsg{jdPipeline("", name)}, eventMsg{reEnd("success")}, openJobMsg{name: name})
			want := "no details of " + strconv.Quote(name) + " in this run: glci show " + arg + " with the same flags has them"
			if got := jdFirst(s); got != want {
				t.Errorf("why: ADR-0472 D9: the command is pasted into a shell, the name comes from the YAML\nfirst line = %q\nwant         %q", got, want)
			}
		})
	}
}

func TestJobScreenEscapesTheConfig(t *testing.T) {
	t.Parallel()

	j := jdShown("zzz-a")
	j.Config = "script:\n- \x1b[8mhidden\rzzz\u202e\n"
	s := jdJob(t, eventMsg{jobShownEvent(j)})
	body := jobBody(s, 160, 20)
	if want := "  - " + report.EscapeControl("\x1b[8mhidden\rzzz\u202e"); body[1] != want {
		t.Errorf("why: SPEC §24: glci show escapes the same lines\nline = %q, want %q", body[1], want)
	}
}

func TestJobScreenFindsTheJobInAProfileWithAnotherMatrix(t *testing.T) {
	t.Parallel()

	first := jdInstances("zzz-first")
	other := jdShown("zzz-m: [c]")
	other.Job = "zzz-m"
	s := jdJob(t,
		eventMsg{jdPipeline("zzz-one", "zzz-m: [a]", "zzz-m: [b]")},
		eventMsg{jdGroups(t, nil, map[string][]events.JobShown{"zzz-m: [b]": first})},
		eventMsg{jdPipeline("zzz-two", "zzz-m: [c]")},
		eventMsg{jdGroups(t, nil, map[string][]events.JobShown{"zzz-m: [b]": nil, "zzz-m": {other}})},
		profileSelectedMsg{name: "zzz-one"}, openJobMsg{name: "zzz-m: [b]"}, profileSelectedMsg{name: "zzz-two"})
	if got, want := jdFirst(s), "zzz-m: [c]  stage: zzz-stage  status: created  instance 1/1"; got != want {
		t.Errorf("why: ADR-0472 D9: the profile has the job with other instances\nfirst line = %q, want %q", got, want)
	}
	s, _ = drive(t, s, profileSelectedMsg{name: "zzz-one"})
	if got, want := jdFirst(s), "zzz-m: [b]  stage: zzz-first  status: created  instance 2/2"; got != want {
		t.Errorf("why: ADR-0472 D9: the chosen instance is back with its profile\nfirst line = %q, want %q", got, want)
	}
}
