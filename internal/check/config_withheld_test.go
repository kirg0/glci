package check_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
)

func TestJobChecksWithheldByTheServerAreNotApplicableWithTheirOwnReason(t *testing.T) {
	t.Parallel()

	const (
		first   = "GitLab reports only the first error of its job checks (cfg.stages, cfg.dependencies, cfg.needs); this check reports once that error is fixed"
		refusal = "GitLab does not run its job checks while a key of the configuration is refused; this check reports once that is fixed"
		stopped = "the resolver stopped before phase 8"
	)
	own := diag("cfg.needs", 4, "a job: undefined need: ghost", "")

	tests := []struct {
		name   string
		report *check.ResolveReport
		want   map[check.ID]string
		status map[check.ID]check.Status
	}{
		{
			name:   "withheld by the first error: its own reason, the others pass",
			report: &check.ResolveReport{Reached: 8, Withheld: []string{"cfg.needs"}, Diags: errs.List{Errs: []errs.Error{diag("cfg.stages", 2, "a job: chosen stage nope does not exist", "")}}},
			want:   map[check.ID]string{check.CfgNeeds: first},
			status: map[check.ID]check.Status{check.CfgNeeds: check.StatusSkip, check.CfgDependencies: check.StatusPass, check.CfgStages: check.StatusFail},
		},
		{
			name:   "withheld by the refusal of a key: its own reason",
			report: &check.ResolveReport{Reached: 8, WithheldByRefusal: []string{"cfg.stages", "cfg.dependencies", "cfg.needs"}, Diags: errs.List{Errs: []errs.Error{diag("cfg.schema", 2, "unknown key", "")}}},
			want:   map[check.ID]string{check.CfgNeeds: refusal, check.CfgDependencies: refusal, check.CfgStages: refusal},
			status: map[check.ID]check.Status{check.CfgNeeds: check.StatusSkip, check.CfgDependencies: check.StatusSkip, check.CfgStages: check.StatusSkip},
		},
		{
			name:   "two checks withheld by the first error",
			report: &check.ResolveReport{Reached: 8, Withheld: []string{"cfg.dependencies", "cfg.needs"}, Diags: errs.List{Errs: []errs.Error{diag("cfg.stages", 2, "a job: chosen stage nope does not exist", "")}}},
			want:   map[check.ID]string{check.CfgNeeds: first, check.CfgDependencies: first},
			status: map[check.ID]check.Status{check.CfgNeeds: check.StatusSkip, check.CfgDependencies: check.StatusSkip, check.CfgStages: check.StatusFail},
		},
		{
			name:   "a diagnostic of its own wins over the list",
			report: &check.ResolveReport{Reached: 8, Withheld: []string{"cfg.needs"}, WithheldByRefusal: []string{"cfg.needs"}, Diags: errs.List{Errs: []errs.Error{own}}},
			status: map[check.ID]check.Status{check.CfgNeeds: check.StatusFail, check.CfgDependencies: check.StatusPass, check.CfgStages: check.StatusPass},
		},
		{
			name:   "nothing withheld: the checks pass",
			report: &check.ResolveReport{Reached: 8},
			status: map[check.ID]check.Status{check.CfgNeeds: check.StatusPass, check.CfgDependencies: check.StatusPass, check.CfgStages: check.StatusPass},
		},
		{
			name:   "a withholding is said before the phase a run stopped at",
			report: &check.ResolveReport{Reached: 7, Withheld: []string{"cfg.needs"}, WithheldByRefusal: []string{"cfg.stages"}},
			want:   map[check.ID]string{check.CfgNeeds: first, check.CfgStages: refusal, check.CfgDependencies: stopped},
			status: map[check.ID]check.Status{check.CfgNeeds: check.StatusSkip, check.CfgDependencies: check.StatusSkip, check.CfgStages: check.StatusSkip},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{Resolve: tc.report})
			for id, wantStatus := range tc.status {
				r := configCheck(t, id).Run(t.Context(), env)
				if r.Status != wantStatus {
					t.Errorf("%s = %s/%s (%q), want %s", id, r.Status, r.Reason, r.Detail, wantStatus)

					continue
				}
				if wantStatus == check.StatusSkip && r.Reason != check.SkipReasonNotApplicable {
					t.Errorf("%s skipped with reason %s, want not_applicable", id, r.Reason)
				}
				if want, ok := tc.want[id]; ok && r.Detail != want {
					t.Errorf("%s: Detail = %q, want %q", id, r.Detail, want)
				}
			}
		})
	}
}

func TestAWithheldCheckKeepsTheNoteItOwns(t *testing.T) {
	t.Parallel()

	note := diag("cfg.stages", 1, "stages: stage build is declared but no job uses it", "")
	report := &check.ResolveReport{
		Reached:  8,
		Withheld: []string{"cfg.stages"},
		Warnings: errs.List{Errs: []errs.Error{note}},
	}

	r := configCheck(t, check.CfgStages).Run(t.Context(), check.NewEnv(check.EnvOptions{Resolve: report}))
	if r.Status != check.StatusSkip || r.Reason != check.SkipReasonNotApplicable {
		t.Fatalf("cfg.stages = %s/%s (%q), want skip/not_applicable: the error is withheld and the note does not change that", r.Status, r.Reason, r.Detail)
	}
	if !strings.Contains(r.Long, "stage build is declared but no job uses it") {
		t.Errorf("Long = %q, want the text of the note", r.Long)
	}

	control := &check.ResolveReport{Reached: 8, Warnings: errs.List{Errs: []errs.Error{note}}}
	c := configCheck(t, check.CfgStages).Run(t.Context(), check.NewEnv(check.EnvOptions{Resolve: control}))
	if c.Status == check.StatusSkip {
		t.Errorf("control run without the withholding = %s/%s, want the note reported as a status of its own", c.Status, c.Reason)
	}
}
