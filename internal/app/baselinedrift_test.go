package app_test

import (
	"testing"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/events"
)

func TestBaselineDiffDriftsReadsThePairOfTheEvent(t *testing.T) {
	t.Parallel()

	job := []events.BaselineItem{{Job: "build", Field: "job"}}
	change := []events.BaselineChange{{Job: "unit", Field: "when", From: "on_success", To: "manual"}}
	tests := []struct {
		name     string
		why      string
		disjoint bool
		diff     events.BaselineDiff
		want     bool
	}{
		{name: "both with a job added", why: "SPEC §4.5: a difference in the intersection is code 6", diff: events.BaselineDiff{Pair: "both", Added: job}, want: true},
		{name: "both with a job removed", why: "a removal alone is a difference", diff: events.BaselineDiff{Pair: "both", Removed: job}, want: true},
		{name: "both with a change", why: "a change alone is a difference", diff: events.BaselineDiff{Pair: "both", Changed: change}, want: true},
		{name: "both with nil lists", why: "nothing different, nothing fails", diff: events.BaselineDiff{Pair: "both"}, want: false},
		{name: "both with empty lists", why: "an empty list is no difference either", diff: events.BaselineDiff{Pair: "both", Added: []events.BaselineItem{}, Removed: []events.BaselineItem{}, Changed: []events.BaselineChange{}}, want: false},
		{name: "run_only beside a compared pair", why: "SPEC §4.5: a pair the baseline lacks does not drift", diff: events.BaselineDiff{Pair: "run_only"}, want: false},
		{name: "run_only of a disjoint run", why: "SPEC §4.5: an empty intersection with a non-empty run is code 6", disjoint: true, diff: events.BaselineDiff{Pair: "run_only"}, want: true},
		{name: "baseline_only of a disjoint run", why: "ADR-0248 D3: baseline_only never fails", disjoint: true, diff: events.BaselineDiff{Pair: "baseline_only", Removed: job}, want: false},
		{name: "baseline_only beside a compared pair", why: "SPEC §4.5: a pair the run did not reach does not drift", diff: events.BaselineDiff{Pair: "baseline_only"}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			drifting := app.BaselineDiffDrifts(app.BaselineVerdict{Compared: true, Disjoint: tc.disjoint})
			if got := drifting(tc.diff); got != tc.want {
				t.Errorf("why: %s\ndrifting(%+v) with disjoint %t = %t, want %t", tc.why, tc.diff, tc.disjoint, got, tc.want)
			}
		})
	}
}
