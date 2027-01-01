package app_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
)

func outcome(id check.ID, g check.Group, specSev, effSev check.Severity, r check.Result) check.Outcome {
	return check.Outcome{
		Spec:     check.Spec{ID: id, Title: string(id), Group: g, Severity: specSev, Scope: check.ScopeResolve},
		Severity: effSev,
		Result:   r,
	}
}

func TestEmitChecksStreamsResultsThenCounters(t *testing.T) {
	t.Parallel()

	outcomes := []check.Outcome{
		outcome("env.git", check.GroupEnvironment, check.SeverityBlock, check.SeverityBlock,
			check.Result{Status: check.StatusPass, Duration: 1500 * time.Microsecond}),
		outcome("cfg.yaml", check.GroupConfiguration, check.SeverityBlock, check.SeverityWarn,
			check.Result{Status: check.StatusFail, Detail: "line 3: bad indent", Long: "line 3\n  the indent", Duration: 2 * time.Second}),
		outcome("cfg.schema", check.GroupConfiguration, check.SeverityBlock, check.SeverityBlock,
			check.Result{Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on cfg.yaml, which failed"}),
		outcome("conn.include", check.GroupConnections, check.SeverityWarn, check.SeverityWarn,
			check.Result{Status: check.StatusWarn, Detail: "slow", Duration: 999 * time.Microsecond}),
		outcome("data.vars", check.GroupData, check.SeverityInfo, check.SeverityInfo,
			check.Result{Status: check.StatusNeedsInput, Detail: "1 variable has no value"}),
		outcome("run.images", check.GroupRunnable, check.SeverityWarn, check.SeverityWarn, check.NotImplemented()),
		outcome("run.cache", check.GroupRunnable, check.SeverityInfo, check.SeverityInfo,
			check.Result{Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: "skipped by --skip-checks or checks.skip"}),
	}

	rec := &recorder{}
	app.EmitMaskedChecks(emitter(rec), outcomes, nil)

	wantTypes := make([]events.Type, 0, len(outcomes)+1)
	for range outcomes {
		wantTypes = append(wantTypes, events.TypeCheckResult)
	}
	wantTypes = append(wantTypes, events.TypeChecksFinished)
	if diff := cmp.Diff(wantTypes, rec.types()); diff != "" {
		t.Fatalf("event types (-want +got):\n%s", diff)
	}

	wantResults := []events.CheckResult{
		{ID: "env.git", Group: "A", Severity: "block", Status: "pass", Reason: "", DurationMS: 1, Fixes: []events.Fix{}},
		{ID: "cfg.yaml", Group: "B", Severity: "warn", Status: "fail", Detail: "line 3: bad indent", Long: "line 3\n  the indent", DurationMS: 2000, Fixes: []events.Fix{}},
		{ID: "cfg.schema", Group: "B", Severity: "block", Status: "skip", Reason: "depends_failed", Detail: "depends on cfg.yaml, which failed", Fixes: []events.Fix{}},
		{ID: "conn.include", Group: "C", Severity: "warn", Status: "warn", Detail: "slow", DurationMS: 0, Fixes: []events.Fix{}},
		{ID: "data.vars", Group: "D", Severity: "info", Status: "needs_input", Detail: "1 variable has no value", Fixes: []events.Fix{}},
		{ID: "run.images", Group: "E", Severity: "warn", Status: "skip", Reason: "not_implemented", Detail: "not implemented in this release", Fixes: []events.Fix{}},
		{ID: "run.cache", Group: "E", Severity: "info", Status: "skip", Reason: "user_skipped", Detail: "skipped by --skip-checks or checks.skip", Fixes: []events.Fix{}},
	}
	gotResults := make([]events.CheckResult, 0, len(outcomes))
	for _, ev := range rec.got[:len(outcomes)] {
		cr, ok := ev.Data.(events.CheckResult)
		if !ok {
			t.Fatalf("check_result carries %T, want events.CheckResult", ev.Data)
		}
		gotResults = append(gotResults, cr)
	}
	if diff := cmp.Diff(wantResults, gotResults); diff != "" {
		t.Errorf("check_result payloads (-want +got):\n%s", diff)
	}

	fin, ok := rec.got[len(outcomes)].Data.(events.ChecksFinished)
	if !ok {
		t.Fatalf("checks_finished carries %T, want events.ChecksFinished", rec.got[len(outcomes)].Data)
	}
	wantFin := events.ChecksFinished{Pass: 1, Fail: 1, Warn: 1, Skip: 3, NeedsInput: 1, Unverified: []events.UnverifiedCheck{
		{ID: "cfg.schema", Reason: "depends_failed"},
		{ID: "run.images", Reason: "not_implemented"},
		{ID: "run.cache", Reason: "user_skipped"},
	}}
	if diff := cmp.Diff(wantFin, fin); diff != "" {
		t.Errorf("checks_finished (-want +got):\n%s", diff)
	}
	if total := fin.Pass + fin.Fail + fin.Warn + fin.Skip + fin.NeedsInput; total != len(outcomes) {
		t.Errorf("counters add up to %d, want %d (one per check_result)", total, len(outcomes))
	}
}

func TestEmitChecksWithoutOutcomes(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	app.EmitMaskedChecks(emitter(rec), nil, nil)

	if diff := cmp.Diff([]events.Type{events.TypeChecksFinished}, rec.types()); diff != "" {
		t.Fatalf("event types (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(events.ChecksFinished{}, rec.got[0].Data); diff != "" {
		t.Errorf("checks_finished (-want +got):\n%s", diff)
	}
}

func TestEmitChecksWithoutOutcomesWritesAnEmptyUnverifiedArray(t *testing.T) {
	t.Parallel()

	var buf strings.Builder
	app.EmitMaskedChecks(emitter(events.NewNDJSON(&buf)), nil, nil)

	want := `{"schema":"glci.v1","event":"checks_finished","ts":"2026-07-27T10:00:00Z","data":{"pass":0,"fail":0,"warn":0,"skip":0,"needs_input":0,"unverified":[]}}` + "\n"
	if got := buf.String(); got != want {
		t.Errorf("stream =\n%s\nwant\n%s", got, want)
	}
}

func TestEmitChecksOverTheRegistryWritesNDJSON(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConfiguration}})
	outcomes, err := check.Run(t.Context(), plan, &check.Env{}, check.RunOptions{})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}

	for i := range outcomes {
		outcomes[i].Result.Duration = 0
	}

	var buf strings.Builder
	app.EmitMaskedChecks(emitter(events.NewNDJSON(&buf)), outcomes, nil)
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != len(plan)+1 {
		t.Fatalf("wrote %d lines, want %d check_result and one checks_finished", len(lines), len(plan))
	}

	first := plan[0].Spec
	if first.ID != check.CfgFile {
		t.Fatalf("first check of group B = %s, want %s (catalog order)", first.ID, check.CfgFile)
	}
	wantFirst := `{"schema":"glci.v1","event":"check_result","ts":"2026-07-27T10:00:00Z","data":{"id":"` + string(first.ID) +
		`","group":"B","severity":"` + first.Severity.String() +
		`","status":"skip","reason":"not_applicable","detail":"the configuration was not resolved in this run","duration_ms":0,"fixes":[]}}`
	if lines[0] != wantFirst {
		t.Errorf("first line =\n%s\nwant\n%s", lines[0], wantFirst)
	}
	implemented := 0
	for i, line := range lines[:len(plan)] {
		if !strings.Contains(line, `"id":"`+string(plan[i].ID)+`"`) {
			t.Errorf("line %d = %s, want the check %s of plan position %d", i+1, line, plan[i].ID, i)
		}
		reason := `"reason":"not_implemented"`
		if plan[i].Implemented {
			implemented++
			reason = `"reason":"not_applicable"`
		}
		if !strings.Contains(line, `"status":"skip",`+reason) {
			t.Errorf("line %d = %s, want skip with %s", i+1, line, reason)
		}
	}

	wantLast := `{"schema":"glci.v1","event":"checks_finished","ts":"2026-07-27T10:00:00Z","data":{"pass":0,"fail":0,"warn":0,"skip":` +
		strconv.Itoa(len(plan)) + `,"needs_input":0,"unverified":` + unverifiedJSON(plan) + `}}`
	if got := lines[len(lines)-1]; got != wantLast {
		t.Errorf("last line =\n%s\nwant\n%s", got, wantLast)
	}
	t.Logf("%d check_result lines for group B: %d skip/not_applicable (implemented, nothing resolved), %d skip/not_implemented",
		len(plan), implemented, len(plan)-implemented)
}

func TestEmitPlanPrecedesTheChecklist(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConnections}})
	env := check.NewEnv(check.EnvOptions{})
	resources := []check.ResourceKey{"image:alpine", "runtime:ping", "url:https://example.com/ci.yml"}

	rec := &recorder{}
	em := emitter(rec)
	app.EmitPlan(em, resources)
	outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	app.EmitMaskedChecks(em, outcomes, nil)

	types := rec.types()
	if len(types) != len(plan)+2 {
		t.Fatalf("emitted %d events, want checks_planned, %d check_result and checks_finished", len(types), len(plan))
	}
	if types[0] != events.TypeChecksPlanned {
		t.Errorf("first event = %s, want %s", types[0], events.TypeChecksPlanned)
	}
	for i, typ := range types[1:] {
		if typ == events.TypeChecksPlanned {
			t.Errorf("event %d is a second %s", i+2, typ)
		}
	}

	payload, ok := rec.got[0].Data.(events.ChecksPlanned)
	if !ok {
		t.Fatalf("checks_planned carries %T, want events.ChecksPlanned", rec.got[0].Data)
	}
	want := events.ChecksPlanned{Resources: []string{"image:alpine", "runtime:ping", "url:https://example.com/ci.yml"}}
	if diff := cmp.Diff(want, payload); diff != "" {
		t.Errorf("checks_planned payload (-want +got):\n%s", diff)
	}
}

func TestEmitPlanWithoutResourcesWritesAnArray(t *testing.T) {
	t.Parallel()

	var buf strings.Builder
	app.EmitPlan(emitter(events.NewNDJSON(&buf)), nil)
	want := `{"schema":"glci.v1","event":"checks_planned","ts":"2026-07-27T10:00:00Z","data":{"resources":[]}}` + "\n"
	if got := buf.String(); got != want {
		t.Errorf("stream =\n%s\nwant\n%s", got, want)
	}
}

func TestNewCheckEnvReadsTheConfiguration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		ttl     string
		wantTTL time.Duration
	}{
		{name: "network_ttl 1h", ttl: "1h", wantTTL: time.Hour},
		{name: "network_ttl 90s", ttl: "90s", wantTTL: 90 * time.Second},
		{name: "network_ttl unset", ttl: "", wantTTL: 15 * time.Minute},
		{name: "network_ttl mistyped", ttl: "15min", wantTTL: 15 * time.Minute},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := app.NewCheckEnv(config.Checks{NetworkTTL: tc.ttl}, false)
			if env.Offline() {
				t.Error("Offline() = true, want false")
			}
			got, err := env.Resource(t.Context(), "url:https://example.com/ci.yml", func(context.Context) (check.Probe, error) {
				return check.Probe{Status: check.StatusPass}, nil
			})
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if got.TTL != tc.wantTTL {
				t.Errorf("TTL = %s, want %s", got.TTL, tc.wantTTL)
			}
		})
	}

	t.Run("offline", func(t *testing.T) {
		t.Parallel()

		env := app.NewCheckEnv(config.Checks{NetworkTTL: "1h"}, true)
		if !env.Offline() {
			t.Fatal("Offline() = false, want true")
		}
		conn, err := env.Dialer().DialContext(t.Context(), "tcp", "example.com:443")
		if conn != nil {
			_ = conn.Close()
			t.Error("the offline dialer returned a connection")
		}
		if !errors.Is(err, check.ErrOffline) {
			t.Errorf("DialContext = %v, want %v", err, check.ErrOffline)
		}
		probed := false
		if _, err := env.Resource(t.Context(), "url:https://example.com/ci.yml", func(context.Context) (check.Probe, error) {
			probed = true

			return check.Probe{}, nil
		}); !errors.Is(err, check.ErrOffline) {
			t.Errorf("Resource = %v, want %v", err, check.ErrOffline)
		}
		if probed {
			t.Error("a network probe ran under --offline")
		}
	})
}

func unverifiedJSON(plan []check.Step) string {
	items := []string{}
	for _, e := range plan {
		if !e.Implemented {
			items = append(items, `{"id":"`+string(e.ID)+`","reason":"not_implemented"}`)
		}
	}

	return "[" + strings.Join(items, ",") + "]"
}
