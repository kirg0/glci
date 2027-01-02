package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

const (
	reNothing    = "nothing to show: the diagnostics are on the Checks screen"
	reNoPipeline = "this command resolves no pipeline"
)

func reEnd(status string) events.Event {
	return cpEvent(events.TypePipelineFinished, events.PipelineFinished{Status: status})
}

func reRun(command string) events.Event {
	return cpEvent(events.TypeRunStarted, events.RunStarted{Command: command})
}

func TestScreensSayWhyNothingCame(t *testing.T) {
	t.Parallel()

	screens := map[string]func() screen{
		"tree":     func() screen { return newTreeScreen(false, report.Symbols, report.NoColor) },
		"job":      func() screen { return newJobScreen(report.NoColor) },
		"profiles": func() screen { return newProfilesScreen(nil, report.Symbols, report.NoColor) },
	}
	waiting := map[string]string{"tree": "waiting for the pipeline", "job": "waiting for the job", "profiles": "waiting for profiles…"}

	tests := []struct {
		name   string
		why    string
		screen string
		events []events.Event
		want   string
	}{
		{name: "tree, running", screen: "tree", events: []events.Event{reRun("check")}, want: waiting["tree"], why: "no end yet"},
		{name: "tree, failed", screen: "tree", events: []events.Event{reRun("tree"), reEnd("failed")}, want: reNothing, why: "ADR-0466"},
		{name: "tree, success", screen: "tree", events: []events.Event{reRun("run"), reEnd("success")}, want: reNoPipeline, why: "ADR-0466"},
		{name: "tree, a pointer payload", screen: "tree", events: []events.Event{cpEvent(events.TypePipelineFinished, &events.PipelineFinished{Status: "failed"})}, want: reNothing, why: "both forms of the payload"},
		{name: "tree, the next run", screen: "tree", events: []events.Event{reEnd("failed"), reRun("check")}, want: waiting["tree"], why: "run_started brings the waiting back"},

		{name: "profiles, failed", screen: "profiles", events: []events.Event{reRun("matrix"), reEnd("failed")}, want: reNothing, why: "ADR-0466"},
		{name: "profiles, success", screen: "profiles", events: []events.Event{reRun("check"), reEnd("success")}, want: reNoPipeline, why: "no pipeline, no profile and no fixture"},
		{name: "profiles, the next run", screen: "profiles", events: []events.Event{reEnd("failed"), reRun("matrix")}, want: waiting["profiles"], why: "run_started brings the waiting back"},

		{name: "job, running", screen: "job", events: []events.Event{reRun("show")}, want: waiting["job"], why: "no end yet"},
		{name: "job, show failed", screen: "job", events: []events.Event{reRun("show"), reEnd("failed")}, want: reNothing, why: "ADR-0466"},
		{name: "job, show failed, pointer payload", screen: "job", events: []events.Event{cpEvent(events.TypeRunStarted, &events.RunStarted{Command: "show"}), reEnd("failed")}, want: reNothing, why: "both forms of the payload"},
		{name: "job, check failed", screen: "job", events: []events.Event{reRun("check"), reEnd("failed")}, want: reNothing, why: "ADR-0472 D9: no pipeline and a failed end"},
		{name: "job, show success", screen: "job", events: []events.Event{reRun("show"), reEnd("success")}, want: reNoPipeline, why: "ADR-0472 D9"},
		{name: "job, the next run", screen: "job", events: []events.Event{reRun("show"), reEnd("failed"), reRun("show")}, want: waiting["job"], why: "run_started brings the waiting back"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := sized(t, screens[tt.screen](), 120, 20)
			if first := linesOf(s.View(120, 20))[0]; first != waiting[tt.screen] {
				t.Fatalf("control: before any event the screen says %q, want %q", first, waiting[tt.screen])
			}
			s, _ = feed(t, s, tt.events...)
			if got := linesOf(s.View(120, 20))[0]; got != tt.want {
				t.Errorf("why: %s\nfirst line = %q, want %q", tt.why, got, tt.want)
			}
		})
	}
}

func TestJobScreenNamesTheActiveProfileAtTheEnd(t *testing.T) {
	t.Parallel()

	r := treePipeline()
	r.Profile = `zzz "q"`
	a := newApp(Options{Start: ScreenJob, Style: report.Symbols})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 160, Height: 22})
	for _, ev := range []events.Event{reRun("matrix"), cpStarted(`zzz "q"`, events.ResolveRun), treeEvent(r), reEnd("success")} {
		a = psDeliver(t, a, eventMsg{ev})
	}
	a = psDeliver(t, a, openJobMsg{name: "zzz-unit"})

	want := `no details of "zzz-unit" in this run: glci show "zzz-unit" --profile <profile> with the same flags has them`
	if got := linesOf(a.screens[ScreenJob].View(160, 20))[0]; got != want {
		t.Errorf("why: ADR-0472 D9\nfirst line = %q, want %q", got, want)
	}
}

func reHidden(name string) events.Event {
	return cpEvent(events.TypeHiddenJobListed, events.HiddenJobListed{Name: name})
}

func TestTreeScreenDrawsTheHiddenJobs(t *testing.T) {
	t.Parallel()

	r := treePipeline()
	hidden := []string{".zzz-base", ".zzz-other"}
	first := r.Jobs[0].Name
	stages := treeSelected(psLines(tree.RenderStagesColored(r, hidden, 200, false, report.NoColor)), first, report.NoColor)
	graph := treeSelected(psLines(tree.RenderGraphColored(r, false, report.NoColor)+"\n"+tree.RenderHidden(hidden, false, report.NoColor)), first, report.NoColor)
	narrow := treeSelected(psLines(tree.RenderStagesColored(r, hidden, 60, false, report.NoColor)), first, report.NoColor)
	none := events.PipelineResolved{Created: true, Stages: []string{"build"}, Jobs: []events.ResolvedJob{}}
	only := psLines(tree.RenderHidden(hidden, false, report.NoColor))

	tests := []struct {
		name  string
		graph bool
		width int
		r     events.PipelineResolved
		want  []string
	}{
		{name: "stages", width: 200, r: r, want: stages},
		{name: "graph", graph: true, width: 200, r: r, want: graph},
		{name: "graph below the narrow width is stages", graph: true, width: 60, r: r, want: narrow},
		{name: "a graph without jobs is the hidden row alone", graph: true, width: 200, r: none, want: only},
		{name: "a pipeline that was not created", width: 200, r: events.PipelineResolved{}, want: []string{"the pipeline was not created"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var s screen = newTreeScreen(tt.graph, report.Symbols, report.NoColor)
			s = sized(t, s, tt.width, 100)
			s, _ = feed(t, s, treeEvent(tt.r), reHidden(hidden[0]), reHidden(hidden[1]))

			got := linesOf(s.View(tt.width, 100))
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("why: ADR-0466: the screen draws the rows of the static tree\nlines (-want +got):\n%s", diff)
			}
			if tt.r.Created && !strings.Contains(strings.Join(got, "\n"), ".zzz-base") {
				t.Errorf("no hidden job on the screen:\n%q", got)
			}
		})
	}
}

func TestTreeScreenNextPipelineDropsTheHiddenJobs(t *testing.T) {
	t.Parallel()

	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s = sized(t, s, 200, 100)
	s, _ = feed(t, s, treeEvent(treePipeline()), reHidden(".zzz-base"))
	if !slices.ContainsFunc(linesOf(s.View(200, 100)), func(l string) bool { return strings.Contains(l, ".zzz-base") }) {
		t.Fatal("control: the hidden job is on the screen")
	}
	s, _ = feed(t, s, treeEvent(treeOther()))

	if diff := cmp.Diff(treeRef(treeOther(), false, 200, report.Symbols, report.NoColor), linesOf(s.View(200, 100))); diff != "" {
		t.Errorf("why: ADR-0466: the hidden row belongs to the pipeline before it\nlines (-want +got):\n%s", diff)
	}
}
