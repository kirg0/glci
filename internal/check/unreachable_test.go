package check_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/model"
)

func unrJob(name, stage string, included bool) model.ResolvedJob {
	return model.ResolvedJob{Job: &model.Job{Name: name, Stage: stage}, Name: name, Included: included}
}

func unrProfile(name string, created bool, jobs ...model.ResolvedJob) check.ProfileJobs {
	return check.ProfileJobs{Profile: name, Jobs: &check.JobsInput{Created: created, Jobs: jobs}}
}

func TestCfgUnreachableRun(t *testing.T) {
	t.Parallel()

	ghost := model.ResolvedJob{Name: "ghost", Included: false}

	tests := []struct {
		name       string
		why        string
		set        *check.SetInput
		asTemplate bool
		status     check.Status
		reason     check.SkipReason
		detail     string
		long       string
	}{
		{
			name:   "no set",
			why:    "every command but matrix leaves the set out",
			status: check.StatusSkip,
			reason: check.SkipReasonNotApplicable,
			detail: "needs a profile set: run glci matrix",
		},
		{
			name:       "template mode",
			why:        "a template is a fragment: the set says nothing about it",
			set:        &check.SetInput{Profiles: []check.ProfileJobs{unrProfile("a", true, unrJob("build", "build", true))}},
			asTemplate: true,
			status:     check.StatusSkip,
			reason:     check.SkipReasonTemplateMode,
			detail:     "--as-template: a template is checked as a fragment, not as a pipeline",
		},
		{
			name: "a profile that did not resolve",
			why:  "the unresolved column leaves the set unknown",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true, unrJob("build", "build", true)),
				{Profile: "b"},
			}},
			status: check.StatusSkip,
			reason: check.SkipReasonDependsFailed,
			detail: "depends on 1 profile that did not resolve: b",
		},
		{
			name: "a set of one profile",
			why:  "one profile is job.excluded, not a set",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true, unrJob("build", "build", true), unrJob("lint", "test", false)),
			}},
			status: check.StatusSkip,
			reason: check.SkipReasonNotApplicable,
			detail: "a set of one profile is job.excluded",
		},
		{
			name: "no profile creates a pipeline",
			why:  "without a created pipeline nothing is reachable and nothing is dead code",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", false, unrJob("build", "build", true)),
				unrProfile("b", false, unrJob("build", "build", true)),
			}},
			status: check.StatusSkip,
			reason: check.SkipReasonNotApplicable,
			detail: "no profile of the set creates a pipeline",
		},
		{
			name: "every job reached",
			why:  "each instance is included under a profile that creates a pipeline",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true, unrJob("build", "build", true), unrJob("lint", "test", false)),
				unrProfile("b", true, unrJob("build", "build", false), unrJob("lint", "test", true)),
			}},
			status: check.StatusPass,
			detail: "every one of 2 jobs is created under at least one of 2 profiles",
		},
		{
			name: "unreachable in order of first appearance",
			why:  "rows follow glci matrix: first appearance, profiles left to right; hidden jobs and Job == nil are not instances",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true,
					unrJob("zeta", "build", false), unrJob("build", "build", true), ghost, unrJob(".tpl", "build", false)),
				unrProfile("b", true,
					unrJob("alpha", "test", false), unrJob("zeta", "build", false), unrJob(".tpl", "build", false)),
			}},
			status: check.StatusFail,
			detail: "2 jobs unreachable under every profile: zeta, alpha",
			long:   "zeta\nalpha",
		},
		{
			name: "one unreachable job",
			why:  "the singular form",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true, unrJob("build", "build", true), unrJob("soak", "test", false)),
				unrProfile("b", true, unrJob("build", "build", true), unrJob("soak", "test", false)),
			}},
			status: check.StatusFail,
			detail: "1 job unreachable under every profile: soak",
			long:   "soak",
		},
		{
			name: "a job included where the pipeline is not created",
			why:  "Created false makes the profile reach nothing",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true, unrJob("build", "build", true), unrJob("nightly", "test", false)),
				unrProfile("b", false, unrJob("build", "build", false), unrJob("nightly", "test", true)),
			}},
			status: check.StatusFail,
			detail: "1 job unreachable under every profile: nightly",
			long:   "nightly",
		},
		{
			name: "a job alive only where .pre and .post survive",
			why:  "profile b creates no pipeline, so clean is unreachable while prepare is reached through profile a",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true, unrJob("build", "build", true), unrJob("prepare", ".pre", true)),
				unrProfile("b", true, unrJob("build", "build", false), unrJob("prepare", ".pre", true), unrJob("clean", ".post", true)),
			}},
			status: check.StatusFail,
			detail: "1 job unreachable under every profile: clean",
			long:   "clean",
		},
		{
			name: "only .pre and .post survive in every profile",
			why:  "control of the row above: with no profile creating a pipeline, prepare and clean are not reached",
			set: &check.SetInput{Profiles: []check.ProfileJobs{
				unrProfile("a", true, unrJob("build", "build", false), unrJob("prepare", ".pre", true)),
				unrProfile("b", true, unrJob("build", "build", false), unrJob("clean", ".post", true)),
			}},
			status: check.StatusSkip,
			reason: check.SkipReasonNotApplicable,
			detail: "no profile of the set creates a pipeline",
		},
	}

	var c check.Check
	found := false
	for _, sc := range check.SetChecks() {
		if sc.ID == check.CfgUnreachable {
			c, found = sc, true
		}
	}
	if !found {
		t.Fatal("SetChecks holds no cfg.unreachable")
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := func() check.Result {
				return c.Run(t.Context(), check.NewEnv(check.EnvOptions{Set: tc.set, AsTemplate: tc.asTemplate}))
			}
			got := run()
			if again := run(); !cmp.Equal(got, again) {
				t.Errorf("a second run differs (-first +second):\n%s", cmp.Diff(got, again))
			}
			want := check.Result{Status: tc.status, Reason: tc.reason, Detail: tc.detail, Long: tc.long}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("why: %s\nRun (-want +got):\n%s", tc.why, diff)
			}
			if strings.Contains(got.Detail+got.Long, "ghost") || strings.Contains(got.Detail+got.Long, ".tpl") {
				t.Errorf("why: %s\nthe result names a skipped job: %+v", tc.why, got)
			}
		})
	}
}
