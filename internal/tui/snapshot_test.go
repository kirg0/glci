package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/charmbracelet/x/exp/teatest/v2"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const snapshotHeight = 40

var snapshotWidths = []int{80, 120, 200}

type snapshotCase struct {
	name   string
	opts   Options
	events []events.Event
	keys   []tea.Msg
	widths []int
}

func snapshotJob() events.JobShown {
	j := jobFixture("zzz-build", 1)
	j.Name = "zzz-build"

	return j
}

func snapshotWideTree() events.PipelineResolved {
	return events.PipelineResolved{
		Created: true,
		Stages:  []string{"build", "test", "deploy"},
		Jobs: []events.ResolvedJob{
			{Name: "zzz-compile-everything-twice", Stage: "build", When: "on_success", Included: true, Needs: []string{}},
			{Name: "zzz-unit-tests-of-the-core", Stage: "test", When: "on_success", Included: true, Needs: []string{"zzz-compile-everything-twice"}},
			{Name: "zzz-ship-to-production", Stage: "deploy", When: "manual", Included: true, Needs: []string{"zzz-unit-tests-of-the-core"}},
		},
	}
}

func snapshotRunEvents() []events.Event {
	return []events.Event{
		checksDoneEvent(),
		selectedEvent(
			events.SelectedJob{Name: "zzz-compile-everything-twice", Stage: "build"},
			events.SelectedJob{Name: "zzz-unit-tests-of-the-core", Stage: "test"},
			events.SelectedJob{Name: "zzz-lint", Stage: "test"},
			events.SelectedJob{Name: "zzz-notify", Stage: "deploy"},
			events.SelectedJob{Name: "zzz-ship-to-production", Stage: "deploy", AwaitsManual: true},
		),
		startedEvent("zzz-compile-everything-twice"), startedEvent("zzz-unit-tests-of-the-core"), startedEvent("zzz-lint"),
		endedEvent("zzz-unit-tests-of-the-core", "failed", 2, 4200), startedEvent("zzz-unit-tests-of-the-core"),
		endedEvent("zzz-compile-everything-twice", "success", 0, 83500), endedEvent("zzz-lint", "canceled", 130, 900),
	}
}

func snapshotCases() []snapshotCase {
	plain := Options{Style: report.Symbols, Depth: report.NoColor}
	with := func(o Options, f func(*Options)) Options {
		f(&o)

		return o
	}
	treeEvents := []events.Event{treeEvent(snapshotWideTree())}

	return []snapshotCase{
		{name: "checks", opts: with(plain, func(o *Options) { o.Start = ScreenChecks }), events: scenario()},
		{name: "checks-letters", opts: with(plain, func(o *Options) { o.Start = ScreenChecks; o.Style = report.Letters }), events: scenario()},
		{name: "tree-stages", opts: with(plain, func(o *Options) { o.Start = ScreenTree }), events: treeEvents},
		{name: "tree-graph", opts: with(plain, func(o *Options) { o.Start = ScreenTree; o.TreeGraph = true }), events: treeEvents},
		{name: "tree-stages-truecolor", opts: with(plain, func(o *Options) { o.Start = ScreenTree; o.Depth = report.TrueColor }), events: treeEvents, widths: []int{120}},
		{name: "job", opts: with(plain, func(o *Options) { o.Start = ScreenJob }), events: []events.Event{jobShownEvent(snapshotJob())}},
		{name: "run", opts: with(plain, func(o *Options) { o.Start = ScreenRun }), events: snapshotRunEvents()},
		{name: "run-letters", opts: with(plain, func(o *Options) { o.Start = ScreenRun; o.Style = report.Letters }), events: snapshotRunEvents()},
		{name: "run-truecolor", opts: with(plain, func(o *Options) { o.Start = ScreenRun; o.Depth = report.TrueColor }), events: snapshotRunEvents(), widths: []int{120}},
		{name: "run-finished", opts: with(plain, func(o *Options) { o.Start = ScreenRun }), events: append(snapshotRunEvents(),
			endedEvent("zzz-unit-tests-of-the-core", "failed", 2, 4100), pipelineDoneEvent("failed", 1))},
		{name: "profiles", opts: with(plain, func(o *Options) { o.Start = ScreenProfiles }), events: []events.Event{
			psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"), psResolved(psB()), psFinished(),
		}},
		{name: "input", opts: with(plain, func(o *Options) { o.Start = ScreenInput }), events: []events.Event{
			valueField("A", "zzz.a1", "block", "Alpha"), valueField("B", "zzz.b1", "warn", "Beta"),
		}},
		{name: "help", opts: with(plain, func(o *Options) { o.Start = ScreenChecks }), events: scenario(), keys: []tea.Msg{keyHelp}},
	}
}

func snapshotView(t *testing.T, opts Options, evs []events.Event, keys []tea.Msg, width int) string {
	t.Helper()
	var m tea.Model = newApp(opts)
	for _, ev := range evs {
		m, _ = m.Update(eventMsg{ev})
	}
	tm := teatest.NewTestModel(t, m,
		teatest.WithInitialTermSize(width, snapshotHeight),
		teatest.WithProgramOptions(tea.WithColorProfile(colorProfile(opts.Depth))),
	)
	for _, k := range keys {
		tm.Send(k)
	}
	if err := tm.Quit(); err != nil {
		t.Fatalf("quit: %v", err)
	}
	final, ok := tm.FinalModel(t, teatest.WithFinalTimeout(10*time.Second)).(app)
	if !ok {
		t.Fatal("final model is not an app")
	}

	return final.View().Content
}

func TestSnapshots(t *testing.T) {
	t.Parallel()
	for _, c := range snapshotCases() {
		widths := snapshotWidths
		if c.widths != nil {
			widths = c.widths
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for _, w := range widths {
				t.Run(fmt.Sprintf("w%03d", w), func(t *testing.T) {
					t.Parallel()
					first := snapshotView(t, c.opts, c.events, c.keys, w)
					if again := snapshotView(t, c.opts, c.events, c.keys, w); again != first {
						t.Errorf("why: two runs of the same fixture must draw the same text\nfirst:\n%s\nsecond:\n%s", first, again)
					}
					golden.RequireEqual(t, first)
				})
			}
		})
	}
}

func headerRows(view string, words ...string) []int {
	lines := strings.Split(view, "\n")
	rows := make([]int, 0, len(words))
	for _, w := range words {
		row := -1
		for i, l := range lines {
			if strings.Contains(l, " "+w+" ") {
				row = i

				break
			}
		}
		rows = append(rows, row)
	}

	return rows
}

func TestSnapshotTreeIsVerticalBelowOneHundredColumns(t *testing.T) {
	t.Parallel()
	stages := []string{"build", "test", "deploy"}
	evs := []events.Event{treeEvent(snapshotWideTree())}
	for _, graph := range []bool{false, true} {
		for _, w := range []int{80, 99, 100, 120} {
			t.Run(fmt.Sprintf("graph=%v/w%d", graph, w), func(t *testing.T) {
				t.Parallel()
				opts := Options{Start: ScreenTree, Style: report.Symbols, Depth: report.NoColor, TreeGraph: graph}
				rows := headerRows(snapshotView(t, opts, evs, nil, w), stages...)
				if slices.Contains(rows, -1) {
					if graph && w >= 100 {
						return
					}
					t.Fatalf("setup: stage headers not all found, rows %v", rows)
				}
				distinct := rows[0] != rows[1] && rows[1] != rows[2]
				if w < 100 && !distinct {
					t.Errorf("why: SPEC §8.2: below 100 columns the view is a vertical stack\nheader rows at %d columns: %v", w, rows)
				}
				if w >= 100 && !graph && distinct {
					t.Errorf("why: control run, from 100 columns the stages sit side by side\nheader rows at %d columns: %v", w, rows)
				}
			})
		}
	}
}

func TestTreeFrameHoldsDoubleCellRunes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, stage, job string
	}{
		{"cjk stage and job", "构建", "zzz-构建-ok"},
		{"emoji job", "zzz-stage", "zzz-🚀-ship"},
		{"ascii control", "zzz-stage", "zzz-ship"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := events.PipelineResolved{
				Created: true,
				Stages:  []string{c.stage},
				Jobs:    []events.ResolvedJob{{Name: c.job, Stage: c.stage, When: "on_success", Included: true, Needs: []string{}}},
			}
			lines := treeRef(r, false, 120, report.Symbols, report.NoColor)
			if len(lines) != 3 {
				t.Fatalf("setup: want one box of three lines, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
			}
			for _, l := range lines {
				if got, want := lipgloss.Width(l), lipgloss.Width(lines[0]); got != want {
					t.Errorf("why: tails 288, every edge of the frame is as wide as its top edge in cells\nline %q is %d cells, top edge %q is %d", l, got, lines[0], want)
				}
			}
		})
	}
}
