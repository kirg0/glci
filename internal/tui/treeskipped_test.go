package tui

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
)

func errorEvent(code, message string) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeError, TS: fixedTS, Data: events.Error{Code: code, Message: message}}
}

func runStartedEvent() events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeRunStarted, TS: fixedTS, Data: events.RunStarted{Command: "check"}}
}

func TestTreeScreenNamesTheSkippedIncludesBelowThePipeline(t *testing.T) {
	t.Parallel()

	const (
		first  = `remote file "https://zzz.example/a.yml" is skipped by strategy skip: zzz one`
		second = `project file "g/p@main:ci/a.yml" is skipped by strategy skip`
	)
	r := treePipeline()
	note := []string{
		"incomplete pipeline: the jobs of these includes are missing",
		"  " + first,
		"  " + second,
	}
	tests := []struct {
		name   string
		why    string
		events []events.Event
		note   []string
	}{
		{
			name: "errors before the pipeline", why: "ADR-0349 D8: the stream carries inc.skipped as an error event",
			events: []events.Event{errorEvent("inc.skipped", first), errorEvent("inc.skipped", second), treeEvent(r)}, note: note,
		},
		{
			name: "errors after the pipeline", why: "the note is drawn from what was kept, not at the moment of the event",
			events: []events.Event{treeEvent(r), errorEvent("inc.skipped", first), errorEvent("inc.skipped", second)}, note: note,
		},
		{
			name: "an error of another code is not a skip", why: "only inc.skipped marks the pipeline incomplete",
			events: []events.Event{errorEvent("inc.remote", first), errorEvent("inc.strategy", second), treeEvent(r)}, note: nil,
		},
		{
			name: "a new run forgets the skips of the last", why: "the reset comes with run_started",
			events: []events.Event{errorEvent("inc.skipped", first), runStartedEvent(), errorEvent("inc.skipped", second), treeEvent(r)},
			note:   []string{note[0], note[2]},
		},
		{
			name: "a run that skipped nothing", why: "control: no skip, no note", events: []events.Event{runStartedEvent(), treeEvent(r)}, note: nil,
		},
	}
	for _, graph := range []bool{false, true} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("graph=%v/%s", graph, tt.name), func(t *testing.T) {
				t.Parallel()

				var s screen = newTreeScreen(graph, report.Symbols, report.NoColor)
				s, _ = feed(t, s, tt.events...)

				want := append(treeRef(r, graph, 200, report.Symbols, report.NoColor), tt.note...)
				if diff := cmp.Diff(want, linesOf(s.View(200, 100))); diff != "" {
					t.Errorf("%s\nlines (-want +got):\n%s", tt.why, diff)
				}
			})
		}
	}
}
