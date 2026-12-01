package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/model"
)

func bridgeJob(name string, trig *model.Trigger) model.ResolvedJob {
	return model.ResolvedJob{
		Job:           &model.Job{Name: name, Stage: "test", Trigger: trig},
		Name:          name,
		Included:      true,
		EffectiveWhen: model.WhenOnSuccess,
		Decision:      model.RuleDecision{Index: -1},
	}
}

func TestJobTriggerDownstreamLines(t *testing.T) {
	t.Parallel()

	local := &model.Trigger{Include: []model.TriggerInclude{{Local: "child.yml"}}}
	tests := []struct {
		name string
		jobs []model.ResolvedJob
		down []check.Downstream
		why  string
		want string
	}{
		{
			name: "summary follows the target",
			jobs: []model.ResolvedJob{bridgeJob("down", local)},
			down: []check.Downstream{{Job: "down", Trigger: local, Summary: "2 jobs in 1 stages, not run"}},
			why:  "SPEC 13.4: line is name: target: summary",
			want: "down: child pipeline of local child.yml: 2 jobs in 1 stages, not run",
		},
		{
			name: "empty summary leaves no trailing separator",
			jobs: []model.ResolvedJob{bridgeJob("down", local)},
			down: []check.Downstream{{Job: "down", Trigger: local}},
			why:  "a downstream entry without a summary prints the target only",
			want: "down: child pipeline of local child.yml",
		},
		{
			name: "every include form is named",
			jobs: []model.ResolvedJob{bridgeJob("down", &model.Trigger{})},
			down: []check.Downstream{{Job: "down", Trigger: &model.Trigger{Include: []model.TriggerInclude{
				{Local: "a.yml"},
				{Project: "g/p", File: []string{"x.yml", "y.yml"}},
				{Remote: "https://example.test/c.yml"},
				{Template: "T.gitlab-ci.yml"},
				{Component: "example.test/g/p/c@1"},
				{Artifact: "gen.yml", Job: "make"},
			}}}},
			why:  "triggerTarget lists each trigger:include form with its key",
			want: "down: child pipeline of local a.yml, project g/p file x.yml, y.yml, remote https://example.test/c.yml, template T.gitlab-ci.yml, component example.test/g/p/c@1, artifact gen.yml of job make",
		},
		{
			name: "trigger without include stays child pipeline",
			jobs: []model.ResolvedJob{bridgeJob("down", &model.Trigger{})},
			down: []check.Downstream{{Job: "down", Trigger: &model.Trigger{}, Summary: "no jobs"}},
			why:  "the former wording is kept when there is no include",
			want: "down: child pipeline: no jobs",
		},
		{
			name: "multi-project reference only",
			jobs: []model.ResolvedJob{bridgeJob("mp", &model.Trigger{Project: "g/p", Branch: "stable"})},
			down: []check.Downstream{{Job: "mp", Trigger: &model.Trigger{Project: "g/p", Branch: "stable"}, Summary: "reference only"}},
			why:  "trigger:project is never resolved",
			want: "mp: multi-project pipeline of g/p on stable: reference only",
		},
		{
			name: "descendants are indented by two spaces per level",
			jobs: []model.ResolvedJob{bridgeJob("down", local)},
			down: []check.Downstream{{
				Job: "down", Trigger: local, Summary: "1 jobs in 1 stages, not run",
				Children: []check.Downstream{{
					Job: "nested", Trigger: local, Summary: "1 jobs in 1 stages, not run",
					Children: []check.Downstream{{Job: "deep", Trigger: local, Summary: "reached_max_descendant_pipelines_depth"}},
				}},
			}},
			why: "nesting is shown by indentation",
			want: "down: child pipeline of local child.yml: 1 jobs in 1 stages, not run\n" +
				"  nested: child pipeline of local child.yml: 1 jobs in 1 stages, not run\n" +
				"    deep: child pipeline of local child.yml: reached_max_descendant_pipelines_depth",
		},
		{
			name: "job without downstream entry keeps the plain line",
			jobs: []model.ResolvedJob{bridgeJob("a", local), bridgeJob("b", local)},
			down: []check.Downstream{{Job: "b", Trigger: local, Summary: "no jobs"}},
			why:  "entries are matched by job name; a miss falls back",
			want: "a: child pipeline of local child.yml\nb: child pipeline of local child.yml: no jobs",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := jobCheck(t, check.JobTrigger)
			in := &check.JobsInput{Created: true, Jobs: tc.jobs, Downstream: tc.down}
			got := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Jobs: in}))
			const head = "glci resolves the downstream configuration of trigger: jobs and does not run it. Job and downstream pipeline:\n"
			if got.Status != check.StatusFail {
				t.Errorf("Status = %v, want fail", got.Status)
			}
			if diff := cmp.Diff(head+tc.want, got.Long); diff != "" {
				t.Errorf("Long (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestJobTriggerSkipsWithoutResolvedJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		in     *check.JobsInput
		status check.Status
		detail string
	}{
		{"jobs not resolved", nil, check.StatusSkip, "the jobs of the profile were not resolved in this run"},
		{"pipeline not created", &check.JobsInput{Downstream: []check.Downstream{{Job: "x"}}}, check.StatusSkip, "workflow:rules create no pipeline in this profile, so it has no jobs"},
		{"created without trigger jobs", &check.JobsInput{Created: true}, check.StatusPass, "no job of the profile triggers a pipeline"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := jobCheck(t, check.JobTrigger).Run(t.Context(), check.NewEnv(check.EnvOptions{Jobs: tc.in}))
			if got.Status != tc.status || got.Detail != tc.detail {
				t.Errorf("got %v %q, want %v %q", got.Status, got.Detail, tc.status, tc.detail)
			}
		})
	}
}
