package check_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
)

const templateModeDetail = "--as-template: a template is checked as a fragment, not as a pipeline"

func templateModeRow(id check.ID) outcomeRow {
	return outcomeRow{ID: id, Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonTemplateMode, Detail: templateModeDetail}
}

func TestRunUnderAsTemplate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		asTemplate bool
		plan       func(c *calls) []check.Step
		want       []outcomeRow
		wantRan    []check.ID
		why        string
	}{
		{
			name:       "control: without the mode pipe.empty runs",
			asTemplate: false,
			plan: func(c *calls) []check.Step {
				return []check.Step{step(check.PipeEmpty, block, c.returning(check.PipeEmpty, fail))}
			},
			want:    []outcomeRow{{ID: check.PipeEmpty, Severity: block, Status: check.StatusFail, Detail: "broken"}},
			wantRan: []check.ID{check.PipeEmpty},
			why:     "the same plan with the mode off, so the skip below is the effect of the mode",
		},
		{
			name:       "pipe.empty is decided without running",
			asTemplate: true,
			plan: func(c *calls) []check.Step {
				return []check.Step{step(check.PipeEmpty, block, c.returning(check.PipeEmpty, fail))}
			},
			want: []outcomeRow{templateModeRow(check.PipeEmpty)},
			why:  "SPEC §4.4: a fragment is no pipeline, an empty one included",
		},
		{
			name:       "a user skip outranks the mode",
			asTemplate: true,
			plan: func(c *calls) []check.Step {
				return []check.Step{skipped(step(check.CfgJobs, block, c.returning(check.CfgJobs, pass)))}
			},
			want: []outcomeRow{{ID: check.CfgJobs, Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: userSkippedDetail}},
			why:  "what the user asked for is the reason the user reads",
		},
		{
			name:       "a failed dependency outranks the mode",
			asTemplate: true,
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("zzz.dep", block, c.returning("zzz.dep", fail)),
					step(check.JobNeedsExcluded, block, c.returning(check.JobNeedsExcluded, pass), "zzz.dep"),
				}
			},
			want: []outcomeRow{
				{ID: "zzz.dep", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: check.JobNeedsExcluded, Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on zzz.dep, which failed"},
			},
			wantRan: []check.ID{"zzz.dep"},
			why:     "the order of decide: user skip, failed dependency, template mode",
		},
		{
			name:       "the mode outranks not implemented",
			asTemplate: true,
			plan: func(*calls) []check.Step {
				return []check.Step{step(check.JobNeedsExcluded, block, nil)}
			},
			want: []outcomeRow{templateModeRow(check.JobNeedsExcluded)},
			why:  "a check the mode turns off would not run even if it were written",
		},
		{
			name:       "control: without the mode an unwritten check is not implemented",
			asTemplate: false,
			plan: func(*calls) []check.Step {
				return []check.Step{step(check.JobNeedsExcluded, block, nil)}
			},
			want: []outcomeRow{notImplementedRow(check.JobNeedsExcluded)},
			why:  "the row above differs from this one by the mode alone",
		},
		{
			name:       "a skip of the mode does not gate its dependants",
			asTemplate: true,
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step(check.CfgJobs, block, c.returning(check.CfgJobs, fail)),
					step("zzz.user", block, c.returning("zzz.user", pass), check.CfgJobs),
				}
			},
			want:    []outcomeRow{templateModeRow(check.CfgJobs), passRow("zzz.user")},
			wantRan: []check.ID{"zzz.user"},
			why:     "SPEC §5.2: only a blocking failure silences the dependants, and a skip is none",
		},
		{
			name:       "a check the bridge decides is left to run",
			asTemplate: true,
			plan: func(c *calls) []check.Step {
				return []check.Step{step(check.CfgStages, block, c.returning(check.CfgStages, pass))}
			},
			want:    []outcomeRow{passRow(check.CfgStages)},
			wantRan: []check.ID{check.CfgStages},
			why:     "cfg.stages still reports duplicates in a fragment (ADR-0192), so the scheduler does not skip it",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := &calls{}
			env := check.NewEnv(check.EnvOptions{AsTemplate: tc.asTemplate})
			out, err := check.Run(context.Background(), tc.plan(c), env, check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
			if diff := cmp.Diff(tc.want, rows(out)); diff != "" {
				t.Errorf("why: %s\noutcomes (-want +got):\n%s", tc.why, diff)
			}
			wantRan := slices.Clone(tc.wantRan)
			slices.Sort(wantRan)
			if diff := cmp.Diff(wantRan, c.sorted()); diff != "" {
				t.Errorf("why: %s\nchecks that ran (-want +got):\n%s", tc.why, diff)
			}
			for _, o := range out {
				if o.Result.Reason == check.SkipReasonTemplateMode && o.Result.Duration != 0 {
					t.Errorf("%s decided without running has duration %v, want 0", o.Spec.ID, o.Result.Duration)
				}
			}
		})
	}
}

func TestRunUnderAsTemplateSkipsExactlyItsChecks(t *testing.T) {
	t.Parallel()

	t.Log("expected set from SPEC §4.4: pipe.empty, job.needs.excluded, cfg.duplicatepipelines, cfg.jobs; cfg.stages, cfg.needs and cfg.dependencies are decided by the bridge")
	want := []check.ID{check.CfgDuplicatepipelines, check.CfgJobs, check.JobNeedsExcluded, check.PipeEmpty}

	c := &calls{}
	var plan []check.Step
	for _, id := range check.IDs() {
		plan = append(plan, step(id, block, c.returning(id, pass)))
	}
	if len(plan) == 0 {
		t.Fatal("check.IDs is empty; the sweep below would prove nothing")
	}

	out, err := check.Run(context.Background(), plan, check.NewEnv(check.EnvOptions{AsTemplate: true}), check.RunOptions{})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	var got []check.ID
	for _, o := range out {
		switch {
		case o.Result.Reason == check.SkipReasonTemplateMode:
			got = append(got, o.Spec.ID)
		case o.Result.Status != check.StatusPass:
			t.Errorf("%s = %s/%s, want pass or template_mode", o.Spec.ID, o.Result.Status, o.Result.Reason)
		}
	}
	slices.Sort(got)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("checks the scheduler skips under --as-template, out of %d (-want +got):\n%s", len(plan), diff)
	}

	control, err := check.Run(context.Background(), plan, check.NewEnv(check.EnvOptions{}), check.RunOptions{})
	if err != nil {
		t.Fatalf("control Run = %v, want nil", err)
	}
	for _, o := range control {
		if o.Result.Reason == check.SkipReasonTemplateMode {
			t.Errorf("control: %s is template_mode without the mode", o.Spec.ID)
		}
	}
}

func TestConfigCheckBridgeUnderAsTemplate(t *testing.T) {
	t.Parallel()

	own := func(id check.ID, line int) errs.Error {
		return diag(id.String(), line, "a finding", "Fix it")
	}
	type want struct {
		status check.Status
		reason check.SkipReason
	}
	templ := want{status: check.StatusSkip, reason: check.SkipReasonTemplateMode}
	silent := []check.ID{check.CfgStages, check.CfgNeeds, check.CfgDependencies}

	tests := []struct {
		name       string
		asTemplate bool
		report     *check.ResolveReport
		want       map[check.ID]want
		why        string
	}{
		{
			name:       "control: silent and resolved without the mode",
			asTemplate: false,
			report:     &check.ResolveReport{Reached: 12},
			want:       map[check.ID]want{check.CfgStages: {status: check.StatusPass}, check.CfgNeeds: {status: check.StatusPass}, check.CfgDependencies: {status: check.StatusPass}},
			why:        "the row below differs by the mode alone",
		},
		{
			name:       "silent and resolved under the mode",
			asTemplate: true,
			report:     &check.ResolveReport{Reached: 12},
			want:       map[check.ID]want{check.CfgStages: templ, check.CfgNeeds: templ, check.CfgDependencies: templ},
			why:        "nothing found in a fragment says nothing of the pipeline it ends up in",
		},
		{
			name:       "a note of cfg.stages under the mode is the usual outcome",
			asTemplate: true,
			report:     &check.ResolveReport{Reached: 12, Warnings: errs.List{Errs: []errs.Error{own(check.CfgStages, 1)}}},
			want:       map[check.ID]want{check.CfgStages: {status: check.StatusPass}, check.CfgNeeds: templ, check.CfgDependencies: templ},
			why:        "a duplicate in stages: is a fact of the fragment itself (ADR-0192 D3)",
		},
		{
			name:       "a blocking finding under the mode fails",
			asTemplate: true,
			report:     &check.ResolveReport{Reached: 12, Diags: errs.List{Errs: []errs.Error{own(check.CfgNeeds, 2), own(check.CfgDependencies, 3)}}},
			want:       map[check.ID]want{check.CfgStages: templ, check.CfgNeeds: {status: check.StatusFail}, check.CfgDependencies: {status: check.StatusFail}},
			why:        "a need or a dependency the fragment breaks by itself is broken in every consumer",
		},
		{
			name:       "silent under the mode before phase 8",
			asTemplate: true,
			report:     &check.ResolveReport{Reached: 3},
			want:       map[check.ID]want{check.CfgStages: templ, check.CfgNeeds: templ, check.CfgDependencies: templ},
			why:        "the mode is decided before whether the resolver got there",
		},
		{
			name:       "control: silent before phase 8 without the mode",
			asTemplate: false,
			report:     &check.ResolveReport{Reached: 3},
			want: map[check.ID]want{
				check.CfgStages:       {status: check.StatusSkip, reason: check.SkipReasonNotApplicable},
				check.CfgNeeds:        {status: check.StatusSkip, reason: check.SkipReasonNotApplicable},
				check.CfgDependencies: {status: check.StatusSkip, reason: check.SkipReasonNotApplicable},
			},
			why: "the row above differs by the mode alone",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{Resolve: tc.report, AsTemplate: tc.asTemplate})
			for _, id := range silent {
				r := configCheck(t, id).Run(t.Context(), env)
				w := tc.want[id]
				if r.Status != w.status || r.Reason != w.reason {
					t.Errorf("why: %s\n%s = %s/%s (%q), want %s/%s", tc.why, id, r.Status, r.Reason, r.Detail, w.status, w.reason)
				}
				if r.Reason == check.SkipReasonTemplateMode && r.Detail != templateModeDetail {
					t.Errorf("%s: Detail = %q, want %q", id, r.Detail, templateModeDetail)
				}
			}
		})
	}
}
