package app_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

func treeProfileChecks(t *testing.T) []check.ID {
	t.Helper()

	ids := []check.ID{"job.excluded", "job.needs.excluded", "pipe.empty"}
	t.Logf("checks of group E under tree: %v, from SPEC §4.6", ids)

	return ids
}

func TestTreeSelection(t *testing.T) {
	t.Parallel()

	sel, err := app.TreeSelection(config.Checks{}, app.CheckFlags{})
	if err != nil {
		t.Fatalf("TreeSelection = %v, want nil", err)
	}
	want := check.Selection{
		Groups: []check.Group{check.GroupConfiguration},
		Also:   treeProfileChecks(t),
	}
	if diff := cmp.Diff(want, sel, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("Selection (-want +got):\n%s", diff)
	}
}

func TestTreePlanIsGroupBAndThreeProfileChecks(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	var want []check.ID
	for _, spec := range check.Catalog() {
		if spec.Group == check.GroupConfiguration {
			want = append(want, spec.ID)
		}
	}
	if len(want) == 0 {
		t.Fatal("the catalog holds no check of group B; the plan below would compare nothing of it")
	}
	want = append(want, treeProfileChecks(t)...)

	sel, err := app.TreeSelection(config.Checks{}, app.CheckFlags{})
	if err != nil {
		t.Fatalf("TreeSelection = %v", err)
	}
	var got []check.ID
	for _, st := range reg.Plan(sel) {
		got = append(got, st.ID)
		if st.Skipped {
			t.Errorf("%s is skipped with nothing naming it in checks.skip or --skip-checks", st.ID)
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("plan of tree (-group B and job.excluded, job.needs.excluded, pipe.empty +got):\n%s", diff)
	}
}

func TestTreeSelectionSkips(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		why         string
		config      []string
		flags       []string
		wantSkip    []check.ID
		wantSkipped []check.ID
	}{
		{
			name:        "checks.skip takes a profile check out",
			why:         "SPEC §5.2: checks.skip disables a check; tree honours it although --skip-checks is not implemented for it",
			config:      []string{"job.excluded"},
			wantSkip:    []check.ID{"job.excluded"},
			wantSkipped: []check.ID{"job.excluded"},
		},
		{
			name:        "checks.skip takes a check of group B out",
			why:         "SPEC §5.2: checks.skip disables a check",
			config:      []string{"cfg.crlf"},
			wantSkip:    []check.ID{"cfg.crlf"},
			wantSkipped: []check.ID{"cfg.crlf"},
		},
		{
			name:     "a skipped check outside the plan stays out of it",
			why:      "env.git is group A, which tree does not run; skipping it adds no step",
			config:   []string{"env.git"},
			wantSkip: []check.ID{"env.git"},
		},
		{
			name:        "both sources join",
			why:         "the flag adds to checks.skip rather than replacing it",
			config:      []string{"pipe.empty"},
			flags:       []string{"cfg.bom"},
			wantSkip:    []check.ID{"cfg.bom", "pipe.empty"},
			wantSkipped: []check.ID{"cfg.bom", "pipe.empty"},
		},
	}

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sel, err := app.TreeSelection(config.Checks{Skip: slices.Clone(tc.config)}, app.CheckFlags{SkipChecks: slices.Clone(tc.flags)})
			if err != nil {
				t.Fatalf("why: %s\nTreeSelection = %v", tc.why, err)
			}
			if diff := cmp.Diff(tc.wantSkip, sel.Skip, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\nSkip (-want +got):\n%s", tc.why, diff)
			}
			var skipped []check.ID
			for _, st := range reg.Plan(sel) {
				if st.Skipped {
					skipped = append(skipped, st.ID)
				}
			}
			if diff := cmp.Diff(tc.wantSkipped, skipped, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\nskipped steps of the plan (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestTreeSelectionRefusesAnUnknownID(t *testing.T) {
	t.Parallel()

	sel, err := app.TreeSelection(config.Checks{}, app.CheckFlags{SkipChecks: []string{"zzz.unknown"}})
	checkUsageError(t, err, []string{`unknown check id "zzz.unknown" in --skip-checks`})
	if diff := cmp.Diff(check.Selection{}, sel, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("Selection on error (-want +got):\n%s", diff)
	}
}

func thresholdOutcome(sev check.Severity, st check.Status) check.Outcome {
	return check.Outcome{
		Spec:     check.Spec{ID: "zzz.threshold", Severity: sev},
		Severity: sev,
		Result:   check.Result{Status: st},
	}
}

func TestCrossesThreshold(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		severity check.Severity
		status   check.Status
		block    bool
		warn     bool
	}{
		{
			name: "fail at block", severity: check.SeverityBlock, status: check.StatusFail, block: true, warn: true,
			why: "SPEC §4.3: code 4 on Fail with Severity=Block, under either threshold",
		},
		{
			name: "fail at warn", severity: check.SeverityWarn, status: check.StatusFail, block: false, warn: true,
			why: "SPEC §4.3: under block a Warn prints and leaves the code alone; under warn any Warn gives code 4",
		},
		{
			name: "fail at info", severity: check.SeverityInfo, status: check.StatusFail, block: false, warn: false,
			why: "Severity=Info never gives code 4: job.excluded fails at info whenever a job is excluded, a listing rather than a refusal",
		},
		{
			name: "warn status at block", severity: check.SeverityBlock, status: check.StatusWarn, block: false, warn: true,
			why: "cfg.schema reports Warn under --allow-unknown-keys: only Fail crosses block, any Warn crosses warn (tail 164)",
		},
		{
			name: "warn status at warn", severity: check.SeverityWarn, status: check.StatusWarn, block: false, warn: true,
			why: "SPEC §4.3: under warn any Warn gives code 4",
		},
		{
			name: "warn status at info", severity: check.SeverityInfo, status: check.StatusWarn, block: false, warn: false,
			why: "Severity=Info never gives code 4, whatever its status",
		},
		{
			name: "pass at block", severity: check.SeverityBlock, status: check.StatusPass, block: false, warn: false,
			why: "a passing check crosses nothing",
		},
		{
			name: "pass at warn", severity: check.SeverityWarn, status: check.StatusPass, block: false, warn: false,
			why: "a passing check crosses nothing",
		},
		{
			name: "pass at info", severity: check.SeverityInfo, status: check.StatusPass, block: false, warn: false,
			why: "a passing check crosses nothing",
		},
		{
			name: "skip at block", severity: check.SeverityBlock, status: check.StatusSkip, block: false, warn: false,
			why: "a skipped check did not fail, not even under warn",
		},
		{
			name: "skip at warn", severity: check.SeverityWarn, status: check.StatusSkip, block: false, warn: false,
			why: "a skipped check did not fail, not even under warn",
		},
		{
			name: "skip at info", severity: check.SeverityInfo, status: check.StatusSkip, block: false, warn: false,
			why: "a skipped check did not fail",
		},
		{
			name: "needs input at block", severity: check.SeverityBlock, status: check.StatusNeedsInput, block: false, warn: false,
			why: "NeedsInput collapses into its severity only under --non-interactive (SPEC §5.1), before the threshold reads it",
		},
		{
			name: "needs input at warn", severity: check.SeverityWarn, status: check.StatusNeedsInput, block: false, warn: false,
			why: "NeedsInput collapses into its severity only under --non-interactive (SPEC §5.1), before the threshold reads it",
		},
		{
			name: "needs input at info", severity: check.SeverityInfo, status: check.StatusNeedsInput, block: false, warn: false,
			why: "NeedsInput is no failure, and Info never gives code 4",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			outcomes := []check.Outcome{thresholdOutcome(tc.severity, tc.status)}
			for _, th := range []struct {
				on   config.FailOn
				want bool
			}{
				{on: config.FailOnBlock, want: tc.block},
				{on: config.FailOnWarn, want: tc.warn},
				{on: "", want: tc.block},
			} {
				if got := app.CrossesThreshold(outcomes, th.on); got != th.want {
					t.Errorf("why: %s; an unset threshold is block, the default of SPEC §4.3\nCrossesThreshold(on=%q) = %t, want %t", tc.why, th.on, got, th.want)
				}
			}
		})
	}
}

func TestCrossesThresholdReadsTheWholeList(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		outcomes []check.Outcome
		block    bool
		warn     bool
	}{
		{name: "no outcomes", why: "nothing ran, nothing failed", block: false, warn: false},
		{
			name: "block failure behind others",
			why:  "the whole list is read, not its first entry",
			outcomes: []check.Outcome{
				thresholdOutcome(check.SeverityBlock, check.StatusPass),
				thresholdOutcome(check.SeverityInfo, check.StatusFail),
				thresholdOutcome(check.SeverityBlock, check.StatusFail),
			},
			block: true,
			warn:  true,
		},
		{
			name: "warn failure behind others",
			why:  "under warn the whole list is read as well; under block the same list stays below the threshold",
			outcomes: []check.Outcome{
				thresholdOutcome(check.SeverityBlock, check.StatusPass),
				thresholdOutcome(check.SeverityInfo, check.StatusFail),
				thresholdOutcome(check.SeverityWarn, check.StatusFail),
			},
			block: false,
			warn:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := app.CrossesThreshold(tc.outcomes, config.FailOnBlock); got != tc.block {
				t.Errorf("why: %s\nCrossesThreshold(on=block) = %t, want %t", tc.why, got, tc.block)
			}
			if got := app.CrossesThreshold(tc.outcomes, config.FailOnWarn); got != tc.warn {
				t.Errorf("why: %s\nCrossesThreshold(on=warn) = %t, want %t", tc.why, got, tc.warn)
			}
		})
	}
}
