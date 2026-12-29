package events_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

func TestForFixtureStampsTheEventsOfTheSection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		typ  events.Type
		data any
		want string
	}{
		{
			name: "checks_planned",
			typ:  events.TypeChecksPlanned,
			data: events.ChecksPlanned{Resources: []string{"git"}},
			want: `{"resources":["git"],"fixture":"fx/a.yml"}`,
		},
		{
			name: "check_started",
			typ:  events.TypeCheckStarted,
			data: events.CheckStarted{ID: "cfg.yaml", Group: "B"},
			want: `{"id":"cfg.yaml","group":"B","fixture":"fx/a.yml"}`,
		},
		{
			name: "hidden_job_listed",
			typ:  events.TypeHiddenJobListed,
			data: events.HiddenJobListed{Name: ".zzz", Pos: events.Pos{File: "a.yml", Line: 3, Col: 1}},
			want: `{"name":".zzz","pos":{"file":"a.yml","line":3,"col":1},"fixture":"fx/a.yml"}`,
		},
		{
			name: "check_result",
			typ:  events.TypeCheckResult,
			data: events.CheckResult{ID: "cfg.yaml", Group: "B", Severity: "block", Status: "pass"},
			want: `{"id":"cfg.yaml","group":"B","severity":"block","status":"pass","reason":"","detail":"","duration_ms":0,"fixes":[],"fixture":"fx/a.yml"}`,
		},
		{
			name: "checks_finished",
			typ:  events.TypeChecksFinished,
			data: events.ChecksFinished{Pass: 2, Fail: 1},
			want: `{"pass":2,"fail":1,"warn":0,"skip":0,"needs_input":0,"unverified":[],"fixture":"fx/a.yml"}`,
		},
		{
			name: "pipeline_resolved",
			typ:  events.TypePipelineResolved,
			data: events.PipelineResolved{Created: true, Stages: []string{"build"}, Jobs: []events.ResolvedJob{}},
			want: `{"created":true,"stages":["build"],"jobs":[],"fixture":"fx/a.yml"}`,
		},
		{
			name: "error",
			typ:  events.TypeError,
			data: events.Error{Code: "cfg.yaml", Message: "zzz broken"},
			want: `{"code":"cfg.yaml","message":"zzz broken","fixture":"fx/a.yml"}`,
		},
		{
			name: "fixture_started passes as it is",
			typ:  events.TypeFixtureStarted,
			data: events.FixtureStarted{Path: "fx/a.yml", Profile: "default"},
			want: `{"path":"fx/a.yml","profile":"default"}`,
		},
		{
			name: "pipeline_finished passes as it is",
			typ:  events.TypePipelineFinished,
			data: events.PipelineFinished{Status: "success", Counters: map[string]int{"errors": 0}},
			want: `{"status":"success","exit_code":0,"duration_ms":0,"counters":{"errors":0}}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			parent := events.NewEmitter(rec, func() time.Time { return stamp })
			parent.ForFixture("fx/a.yml").Emit(tc.typ, tc.data)
			parent.Emit(tc.typ, tc.data)

			if len(rec.got) != 2 {
				t.Fatalf("the sink got %d events, want 2", len(rec.got))
			}
			section, run := rec.got[0], rec.got[1]
			if section.Type != tc.typ || !section.TS.Equal(stamp) || section.Schema != events.Schema {
				t.Errorf("envelope = %s at %v of %q, want %s at %v of %q", section.Type, section.TS, section.Schema, tc.typ, stamp, events.Schema)
			}
			if got := marshal(t, section.Data); got != tc.want {
				t.Errorf("data under the fixture:\n got %s\nwant %s", got, tc.want)
			}
			if diff := cmp.Diff(marshal(t, tc.data), marshal(t, run.Data)); diff != "" {
				t.Errorf("the parent emitter changed the event (-given +emitted):\n%s", diff)
			}
		})
	}
}

func TestForFixtureLeavesRunStartedToTheRun(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	parent := events.NewEmitter(rec, func() time.Time { return stamp })
	started := events.RunStarted{Command: "check", Profile: "default"}

	parent.ForFixture("fx/a.yml").Emit(events.TypeRunStarted, started)
	if len(rec.got) != 0 {
		t.Errorf("the section emitter passed %d events for run_started, want none: the run has one, ahead of every section", len(rec.got))
	}

	parent.Emit(events.TypeRunStarted, started)
	if len(rec.got) != 1 || rec.got[0].Type != events.TypeRunStarted {
		t.Errorf("control: the parent emitter passed %v, want run_started once", rec.got)
	}
}

func TestForFixtureOfASilentEmitterStaysSilent(t *testing.T) {
	t.Parallel()

	var none *events.Emitter
	none.ForFixture("fx/a.yml").Emit(events.TypeCheckResult, events.CheckResult{})
	events.NewEmitter(nil, nil).ForFixture("fx/a.yml").Emit(events.TypeCheckResult, events.CheckResult{})
}

func marshal(t *testing.T, data any) string {
	t.Helper()

	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal %T: %v", data, err)
	}

	return string(raw)
}
