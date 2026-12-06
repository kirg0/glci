package app

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
)

func TestRunJobFinishedStatusesMeetTheBriefFilter(t *testing.T) {
	t.Parallel()

	block := func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} }
	tests := []struct {
		name   string
		setup  jobSetup
		status string
		passes bool
	}{
		{name: "script exits 0", setup: jobSetup{}, status: "success", passes: false},
		{name: "script exits 3", setup: jobSetup{session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 3} }}, status: "failed", passes: true},
		{
			name: "run is cancelled",
			setup: jobSetup{session: block, ctx: func(t *testing.T) (context.Context, context.CancelFunc) {
				return context.WithTimeout(t.Context(), 0)
			}},
			status: "canceled", passes: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &eventRecorder{}
			prev := tc.setup.rc
			tc.setup.rc = func(rc *jobRunContext) {
				if prev != nil {
					prev(rc)
				}
				rc.events = events.NewEmitter(events.Brief(rec), nil)
			}
			runFake(t, tc.setup)

			var finished []events.JobFinished
			for _, ev := range rec.events() {
				switch d := ev.Data.(type) {
				case events.JobFinished:
					finished = append(finished, d)
				case events.JobStarted, events.JobLog:
					t.Errorf("%s passed json-brief", ev.Type)
				}
			}
			var want []string
			if tc.passes {
				want = []string{tc.status}
			}
			var got []string
			for _, f := range finished {
				got = append(got, f.Status)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("job_finished statuses past json-brief (-want +got):\n%s", diff)
			}
		})
	}
}
