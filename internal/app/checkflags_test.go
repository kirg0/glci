package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/errs"
)

func errorLines(err error) []string {
	if err == nil {
		return nil
	}

	return strings.Split(err.Error(), "\n")
}

func checkUsageError(t *testing.T, err error, want []string) {
	t.Helper()

	if diff := cmp.Diff(want, errorLines(err)); diff != "" {
		t.Errorf("error lines (-want +got):\n%s", diff)
	}
	var list errs.List
	if err != nil && errors.As(err, &list) {
		t.Errorf("error is an errs.List, which the CLI maps to exit code 2; a bad flag is a usage error, exit code 3")
	}
}

func TestCheckFlagsValidateAccepts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		flags app.CheckFlags
	}{
		{name: "zero flags", flags: app.CheckFlags{}},
		{name: "--recheck alone", flags: app.CheckFlags{Recheck: true}},
		{name: "known ids and patterns", flags: app.CheckFlags{
			SkipChecks: []string{"env.git", "var.undefined", "env.git"},
			IgnoreVars: []string{"BASH_*", "npm_config_*"},
		}},
		{name: "--fail-on block", flags: app.CheckFlags{FailOn: "block"}},
		{name: "--fail-on warn", flags: app.CheckFlags{FailOn: "warn"}},
		{name: "--fail-on unset", flags: app.CheckFlags{FailOn: ""}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if err := tc.flags.Validate(); err != nil {
				t.Errorf("Validate = %v, want nil", err)
			}
		})
	}
}

func TestCheckFlagsValidateReportsEveryProblem(t *testing.T) {
	t.Parallel()

	flags := app.CheckFlags{
		SkipChecks: []string{"zzz.unknown", "env.git", "", "zzz.unknown"},
		Recheck:    true,
		IgnoreVars: []string{"", "BASH_*", ""},
		FailOn:     "bogus",
	}
	checkUsageError(t, flags.Validate(), []string{
		`unknown check id "zzz.unknown" in --skip-checks`,
		`--skip-checks must not hold an empty check id`,
		`unknown check id "zzz.unknown" in --skip-checks`,
		`--ignore-var must not hold an empty pattern`,
		`--ignore-var must not hold an empty pattern`,
		`unknown value "bogus" for --fail-on, expected one of block, warn`,
	})
}

func TestCheckFlagsValidateRefusesAnUnknownFailOn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		value config.FailOn
		want  string
	}{
		{
			name:  "garbage",
			why:   "SPEC §4.3: the threshold is block or warn",
			value: "bogus",
			want:  `unknown value "bogus" for --fail-on, expected one of block, warn`,
		},
		{
			name:  "another case",
			why:   "the values are compared as written, the way checks.fail_on is",
			value: "Warn",
			want:  `unknown value "Warn" for --fail-on, expected one of block, warn`,
		},
		{
			name:  "a severity that is no threshold",
			why:   "info is a severity, and no threshold: Severity=Info never gives code 4",
			value: "info",
			want:  `unknown value "info" for --fail-on, expected one of block, warn`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := app.CheckFlags{FailOn: tc.value}.Validate()
			if err == nil {
				t.Fatalf("why: %s\nValidate = nil, want a usage error", tc.why)
			}
			checkUsageError(t, err, []string{tc.want})
		})
	}
}

func TestFailOnForLadder(t *testing.T) {
	t.Parallel()

	rungs := []struct {
		name   string
		why    string
		config config.Checks
		flags  app.CheckFlags
		want   config.FailOn
	}{
		{
			name: "default",
			why:  "SPEC §4.3: block when nothing names a threshold",
			want: "block",
		},
		{
			name:   "checks.fail_on over the default",
			why:    "SPEC §6.1: checks.fail_on is the default of the flag",
			config: config.Checks{FailOn: "warn"},
			want:   "warn",
		},
		{
			name:   "--fail-on over checks.fail_on",
			why:    "an explicit flag outranks the configuration",
			config: config.Checks{FailOn: "warn"},
			flags:  app.CheckFlags{FailOn: "block"},
			want:   "block",
		},
		{
			name:   "--fail-on warn over checks.fail_on block",
			why:    "the flag wins in both directions, not only towards block",
			config: config.Checks{FailOn: "block"},
			flags:  app.CheckFlags{FailOn: "warn"},
			want:   "warn",
		},
	}

	for _, r := range rungs {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()

			if got := app.FailOnFor(r.config, r.flags); got != r.want {
				t.Errorf("why: %s\nFailOnFor = %q, want %q", r.why, got, r.want)
			}
		})
	}
}

func TestSelectionFor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		why       string
		config    []string
		flags     []string
		want      []check.ID
		wantError []string
	}{
		{
			name: "nothing skipped",
			why:  "no source names a check",
		},
		{
			name:   "checks.skip alone",
			why:    "SPEC §5.2: checks.skip disables a check",
			config: []string{"var.undefined", "env.git"},
			want:   []check.ID{"env.git", "var.undefined"},
		},
		{
			name:  "--skip-checks alone",
			why:   "SPEC §5.2: --skip-checks disables a check",
			flags: []string{"var.undefined", "env.git"},
			want:  []check.ID{"env.git", "var.undefined"},
		},
		{
			name:   "union of both sources, sorted",
			why:    "the flag adds to checks.skip rather than replacing it",
			config: []string{"var.undefined", "env.ci"},
			flags:  []string{"job.tags", "env.git"},
			want:   []check.ID{"env.ci", "env.git", "job.tags", "var.undefined"},
		},
		{
			name:   "duplicates within and across sources collapse",
			why:    "a check is skipped once however many times it is named",
			config: []string{"env.git", "env.ci", "env.git"},
			flags:  []string{"env.ci", "var.undefined", "var.undefined", "env.git"},
			want:   []check.ID{"env.ci", "env.git", "var.undefined"},
		},
		{
			name:      "unknown id in the flag",
			why:       "SPEC §5.2: check ids are public API, an unknown one is a usage error",
			config:    []string{"env.git"},
			flags:     []string{"env.ci", "zzz.unknown"},
			wantError: []string{`unknown check id "zzz.unknown" in --skip-checks`},
		},
		{
			name:      "empty id in the flag",
			why:       "an empty id names no check",
			flags:     []string{""},
			wantError: []string{`--skip-checks must not hold an empty check id`},
		},
		{
			name:  "every flag problem at once",
			why:   "all problems are reported in one run",
			flags: []string{"zzz.unknown", "", "env.git", "zzz.other"},
			wantError: []string{
				`unknown check id "zzz.unknown" in --skip-checks`,
				`--skip-checks must not hold an empty check id`,
				`unknown check id "zzz.other" in --skip-checks`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := app.SelectionFor(config.Checks{Skip: slices.Clone(tc.config)}, app.CheckFlags{SkipChecks: slices.Clone(tc.flags)})
			if tc.wantError != nil {
				checkUsageError(t, err, tc.wantError)
				if diff := cmp.Diff(check.Selection{}, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("why: %s\nSelection on error (-want +got):\n%s", tc.why, diff)
				}

				return
			}
			if err != nil {
				t.Fatalf("why: %s\nSelectionFor = %v, want nil", tc.why, err)
			}
			if diff := cmp.Diff(check.Selection{Skip: tc.want}, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\nSelection (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestSelectionForDoesNotTouchItsInputs(t *testing.T) {
	t.Parallel()

	cfg := config.Checks{Skip: []string{"var.undefined", "env.git"}}
	flags := app.CheckFlags{SkipChecks: []string{"env.git", "env.ci"}}
	if _, err := app.SelectionFor(cfg, flags); err != nil {
		t.Fatalf("SelectionFor = %v", err)
	}
	if diff := cmp.Diff([]string{"var.undefined", "env.git"}, cfg.Skip); diff != "" {
		t.Errorf("checks.skip after SelectionFor (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"env.git", "env.ci"}, flags.SkipChecks); diff != "" {
		t.Errorf("--skip-checks after SelectionFor (-want +got):\n%s", diff)
	}
}

func TestSkippedCheckDoesNotSilenceItsDependent(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}

	type row struct {
		ID     check.ID
		Status check.Status
		Reason check.SkipReason
		Detail string
	}
	userSkipped := row{ID: "env.git", Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: "skipped by --skip-checks or checks.skip"}
	tests := []struct {
		name    string
		config  []string
		flags   []string
		want    []row
		wantRan []check.ID
	}{
		{
			name:    "control: a failing env.git silences env.git.head",
			want:    []row{{ID: "env.git", Status: check.StatusFail, Detail: "broken"}, {ID: "env.git.head", Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on env.git, which failed"}},
			wantRan: []check.ID{"env.git"},
		},
		{
			name:    "checks.skip",
			config:  []string{"env.git"},
			want:    []row{userSkipped, {ID: "env.git.head", Status: check.StatusPass}},
			wantRan: []check.ID{"env.git.head"},
		},
		{
			name:    "--skip-checks",
			flags:   []string{"env.git"},
			want:    []row{userSkipped, {ID: "env.git.head", Status: check.StatusPass}},
			wantRan: []check.ID{"env.git.head"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sel, err := app.SelectionFor(config.Checks{Skip: tc.config}, app.CheckFlags{SkipChecks: tc.flags})
			if err != nil {
				t.Fatalf("SelectionFor = %v", err)
			}
			c := &ranChecks{}
			var plan []check.Step
			for _, st := range reg.Plan(sel) {
				switch st.ID {
				case "env.git":
					st.Run = c.returning(st.ID, check.Result{Status: check.StatusFail, Detail: "broken"})
				case "env.git.head":
					if !slices.Contains(st.DependsOn, "env.git") {
						t.Fatalf("env.git.head depends on %v, want env.git among them: the case has no edge to test", st.DependsOn)
					}
					st.Run = c.returning(st.ID, check.Result{Status: check.StatusPass})
				default:
					continue
				}
				plan = append(plan, st)
			}

			out, err := check.Run(t.Context(), plan, &check.Env{}, check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			got := make([]row, len(out))
			for i, o := range out {
				got[i] = row{ID: o.Spec.ID, Status: o.Result.Status, Reason: o.Result.Reason, Detail: o.Result.Detail}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("outcomes (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantRan, c.list()); diff != "" {
				t.Errorf("checks that ran (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRunOptionsFor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		flags app.CheckFlags
		want  check.RunOptions
	}{
		{
			name: "no flags",
			why:  "an interactive run keeps NeedsInput as it is",
		},
		{
			name:  "--non-interactive",
			why:   "ADR-0049: --non-interactive collapses NeedsInput into its severity",
			flags: app.CheckFlags{NonInteractive: true},
			want:  check.RunOptions{NonInteractive: true},
		},
		{
			name:  "--non-interactive among the other check flags",
			why:   "skip, recheck and ignore-var reach the selection and the env, not the run options",
			flags: app.CheckFlags{SkipChecks: []string{"env.git"}, Recheck: true, IgnoreVars: []string{"FOO_*"}, NonInteractive: true},
			want:  check.RunOptions{NonInteractive: true},
		},
		{
			name:  "the other check flags alone",
			why:   "none of skip, recheck and ignore-var turns the run non-interactive",
			flags: app.CheckFlags{SkipChecks: []string{"env.git"}, Recheck: true, IgnoreVars: []string{"FOO_*"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, app.RunOptionsFor(tc.flags)); diff != "" {
				t.Errorf("why: %s\nRunOptions (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestNonInteractiveNeedsInputSilencesItsDependent(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}

	type row struct {
		ID       check.ID
		Severity check.Severity
		Status   check.Status
		Reason   check.SkipReason
		Detail   string
	}
	tests := []struct {
		name    string
		flags   app.CheckFlags
		want    []row
		wantRan []check.ID
	}{
		{
			name: "control: interactively a NeedsInput env.git does not silence env.git.head",
			want: []row{
				{ID: "env.git", Severity: check.SeverityBlock, Status: check.StatusNeedsInput, Detail: "which repository"},
				{ID: "env.git.head", Severity: check.SeverityBlock, Status: check.StatusPass},
			},
			wantRan: []check.ID{"env.git", "env.git.head"},
		},
		{
			name:  "--non-interactive",
			flags: app.CheckFlags{NonInteractive: true},
			want: []row{
				{ID: "env.git", Severity: check.SeverityBlock, Status: check.StatusFail, Detail: "which repository"},
				{ID: "env.git.head", Severity: check.SeverityBlock, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on env.git, which failed"},
			},
			wantRan: []check.ID{"env.git"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sel, err := app.SelectionFor(config.Checks{}, tc.flags)
			if err != nil {
				t.Fatalf("SelectionFor = %v", err)
			}
			c := &ranChecks{}
			var plan []check.Step
			for _, st := range reg.Plan(sel) {
				switch st.ID {
				case "env.git":
					if st.Severity != check.SeverityBlock {
						t.Fatalf("env.git has severity %v, want Block: the case has no silencing to test", st.Severity)
					}
					st.Run = c.returning(st.ID, check.Result{Status: check.StatusNeedsInput, Detail: "which repository"})
				case "env.git.head":
					if !slices.Contains(st.DependsOn, "env.git") {
						t.Fatalf("env.git.head depends on %v, want env.git among them: the case has no edge to test", st.DependsOn)
					}
					st.Run = c.returning(st.ID, check.Result{Status: check.StatusPass})
				default:
					continue
				}
				plan = append(plan, st)
			}

			out, err := check.Run(t.Context(), plan, &check.Env{}, app.RunOptionsFor(tc.flags))
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			got := make([]row, len(out))
			for i, o := range out {
				got[i] = row{ID: o.Spec.ID, Severity: o.Severity, Status: o.Result.Status, Reason: o.Result.Reason, Detail: o.Result.Detail}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("outcomes (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantRan, c.list()); diff != "" {
				t.Errorf("checks that ran (-want +got):\n%s", diff)
			}
		})
	}
}

type ranChecks struct {
	mu  sync.Mutex
	ran []check.ID
}

func (c *ranChecks) returning(id check.ID, r check.Result) func(context.Context, *check.Env) check.Result {
	return func(context.Context, *check.Env) check.Result {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.ran = append(c.ran, id)

		return r
	}
}

func (c *ranChecks) list() []check.ID {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.ran)
}

func TestCheckEnvWithStateUnderRecheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		recheck    bool
		wantProbes int64
		wantDetail string
	}{
		{name: "control: the kept record is served", recheck: false, wantProbes: 0, wantDetail: "kept"},
		{name: "--recheck probes again", recheck: true, wantProbes: 1, wantDetail: "200, 4.2 KB"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			paths := config.ResolveCachePaths(stateTempDir(t), "")
			err := config.StateFile{Paths: paths}.Save(t.Context(), map[string]config.StateRecord{string(stateKey): {
				Status:    "pass",
				Detail:    "kept",
				CheckedAt: time.Now().Add(-time.Minute),
				TTL:       15 * time.Minute,
			}})
			if err != nil {
				t.Fatalf("seed state.json: %v", err)
			}

			env := app.NewCheckEnvWithState(config.Checks{}, false, app.CheckFlags{Recheck: tc.recheck}, paths)
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			p := &stateProbe{}
			got, err := env.Resource(t.Context(), stateKey, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if n := p.calls.Load(); n != tc.wantProbes {
				t.Errorf("probe called %d times, want %d", n, tc.wantProbes)
			}
			if got.Detail != tc.wantDetail {
				t.Errorf("served detail %q, want %q", got.Detail, tc.wantDetail)
			}
			if err := env.Persist(t.Context()); err != nil {
				t.Fatalf("Persist = %v", err)
			}

			next := app.NewCheckEnvWithState(config.Checks{}, false, app.CheckFlags{}, paths)
			if err := next.Restore(t.Context()); err != nil {
				t.Fatalf("Restore of the next run = %v", err)
			}
			again := &stateProbe{}
			kept, err := next.Resource(t.Context(), stateKey, again.fn)
			if err != nil {
				t.Fatalf("Resource of the next run = %v", err)
			}
			if n := again.calls.Load(); n != 0 || kept.Detail != tc.wantDetail {
				t.Errorf("next run probed %d times and served %q, want 0 and %q: the run is written to state.json", n, kept.Detail, tc.wantDetail)
			}
		})
	}
}

func TestVarsInputForIgnoreOrder(t *testing.T) {
	t.Parallel()

	const ignoreVars = "ignore_vars:\n  - \"BASH_*\"\n"
	if !strings.HasSuffix(varsConfig, ignoreVars) {
		t.Fatalf("varsConfig no longer ends with %q", ignoreVars)
	}
	withoutIgnore := strings.TrimSuffix(varsConfig, ignoreVars)

	tests := []struct {
		name   string
		config string
		flags  []string
		want   []string
	}{
		{name: "ignore_vars alone", config: varsConfig, want: []string{"BASH_*"}},
		{name: "flags alone keep their order", config: withoutIgnore, flags: []string{"Z_*", "A_*"}, want: []string{"Z_*", "A_*"}},
		{name: "ignore_vars, then the flags in their order", config: varsConfig, flags: []string{"Z_*", "A_*"}, want: []string{"BASH_*", "Z_*", "A_*"}},
		{name: "neither", config: withoutIgnore},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := writeVarsRepo(t, map[string]string{
				varsConfigFile: tc.config,
				"first.env":    "STEP_CLI=first\n",
				"second.yml":   "STEP_SECOND: second\n",
			})
			in, diags := app.VarsInputFor(context.Background(), root, varsLadderOptions(root), loadVarsConfig(t, root), app.CheckFlags{IgnoreVars: tc.flags})
			if !diags.IsEmpty() {
				t.Fatalf("VarsInputFor diagnostics: %v", diags)
			}
			if diff := cmp.Diff(tc.want, in.Ignore, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("Ignore (-want +got):\n%s", diff)
			}
		})
	}
}

func TestVarsInputForDoesNotShareIgnoreVars(t *testing.T) {
	t.Parallel()

	root := writeVarsRepo(t, map[string]string{
		varsConfigFile: varsConfig,
		"first.env":    "STEP_CLI=first\n",
		"second.yml":   "STEP_SECOND: second\n",
	})
	loaded := loadVarsConfig(t, root)
	roomy := make([]string, 1, 8)
	roomy[0] = "BASH_*"
	loaded.Config.IgnoreVars = roomy

	first, diags := app.VarsInputFor(context.Background(), root, varsLadderOptions(root), loaded, app.CheckFlags{IgnoreVars: []string{"FIRST_*"}})
	if !diags.IsEmpty() {
		t.Fatalf("VarsInputFor diagnostics: %v", diags)
	}
	second, diags := app.VarsInputFor(context.Background(), root, varsLadderOptions(root), loaded, app.CheckFlags{IgnoreVars: []string{"SECOND_*"}})
	if !diags.IsEmpty() {
		t.Fatalf("VarsInputFor diagnostics: %v", diags)
	}

	if diff := cmp.Diff([]string{"BASH_*", "FIRST_*"}, first.Ignore); diff != "" {
		t.Errorf("Ignore of the first run after the second (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"BASH_*", "SECOND_*"}, second.Ignore); diff != "" {
		t.Errorf("Ignore of the second run (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"BASH_*", "", ""}, roomy[:3]); diff != "" {
		t.Errorf("backing array of ignore_vars (-want +got):\n%s", diff)
	}
}

func TestParseFailOn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		value   string
		want    config.FailOn
		wantErr string
	}{
		{name: "block", why: "SPEC §4.3: a threshold", value: "block", want: "block"},
		{name: "warn", why: "SPEC §4.3: a threshold", value: "warn", want: "warn"},
		{
			name:    "garbage",
			why:     "SPEC §4.3: the threshold is block or warn",
			value:   "bogus",
			wantErr: `unknown value "bogus" for --fail-on, expected one of block, warn`,
		},
		{
			name:    "an explicit empty value",
			why:     "--fail-on= names a value, and the empty one is no threshold; unset is told apart by the command line, not by the string",
			value:   "",
			wantErr: `unknown value "" for --fail-on, expected one of block, warn`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := app.ParseFailOn(tc.value)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("why: %s\nParseFailOn = %v, want nil", tc.why, err)
				}
			} else {
				checkUsageError(t, err, []string{tc.wantErr})
			}
			if got != tc.want {
				t.Errorf("why: %s\nParseFailOn = %q, want %q", tc.why, got, tc.want)
			}
		})
	}
}
