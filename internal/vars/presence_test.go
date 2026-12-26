package vars_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
)

func TestFilterAllowsTheConditionalCells(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		variable string
		source   string
		moment   vars.Moment
		provided bool
		want     bool
	}{
		{"chat defines CHAT_CHANNEL", "CHAT_CHANNEL", "chat", vars.MomentRules, false, true},
		{"chat defines CHAT_INPUT", "CHAT_INPUT", "chat", vars.MomentRules, false, true},
		{"chat defines CHAT_USER_ID at job start", "CHAT_USER_ID", "chat", vars.MomentJob, false, true},
		{"push has no CHAT_CHANNEL", "CHAT_CHANNEL", "push", vars.MomentRules, false, false},
		{"push has no CHAT_CHANNEL even when provided", "CHAT_CHANNEL", "push", vars.MomentRules, true, false},
		{"merge request has no CHAT_INPUT", "CHAT_INPUT", "merge_request_event", vars.MomentJob, false, false},
		{"api has no CHAT_USER_ID", "CHAT_USER_ID", "api", vars.MomentRules, false, false},
		{"trigger has no CHAT_CHANNEL", "CHAT_CHANNEL", "trigger", vars.MomentRules, false, false},

		{"multi-project downstream has CI_UPSTREAM_PIPELINE_ID", "CI_UPSTREAM_PIPELINE_ID", "pipeline", vars.MomentRules, false, true},
		{"child pipeline has CI_UPSTREAM_JOB_ID", "CI_UPSTREAM_JOB_ID", "parent_pipeline", vars.MomentRules, false, true},
		{"child pipeline has CI_UPSTREAM_PROJECT_ID at job start", "CI_UPSTREAM_PROJECT_ID", "parent_pipeline", vars.MomentJob, false, true},
		{"trigger source is not downstream", "CI_UPSTREAM_PIPELINE_ID", "trigger", vars.MomentRules, false, false},
		{"push has no CI_UPSTREAM_JOB_ID", "CI_UPSTREAM_JOB_ID", "push", vars.MomentRules, false, false},
		{"push has no CI_UPSTREAM_JOB_ID even when provided", "CI_UPSTREAM_JOB_ID", "push", vars.MomentJob, true, false},
		{"schedule has no CI_UPSTREAM_PROJECT_ID", "CI_UPSTREAM_PROJECT_ID", "schedule", vars.MomentRules, false, false},

		{"deploy freeze on", "CI_DEPLOY_FREEZE", "push", vars.MomentRules, true, true},
		{"deploy freeze off", "CI_DEPLOY_FREEZE", "push", vars.MomentRules, false, false},
		{"FIPS on in a merge request", "CI_GITLAB_FIPS_MODE", "merge_request_event", vars.MomentRules, true, true},
		{"FIPS off in a merge request", "CI_GITLAB_FIPS_MODE", "merge_request_event", vars.MomentRules, false, false},
		{"kubernetes agent on at job start", "CI_KUBERNETES_ACTIVE", "schedule", vars.MomentJob, true, true},
		{"kubernetes agent off at job start", "CI_KUBERNETES_ACTIVE", "schedule", vars.MomentJob, false, false},
		{"KUBECONFIG without the prefix is a row too", "KUBECONFIG", "api", vars.MomentRules, true, true},

		{"tag with a stated release description", "CI_RELEASE_DESCRIPTION", "tag", vars.MomentRules, true, true},
		{"tag without one", "CI_RELEASE_DESCRIPTION", "tag", vars.MomentJob, false, false},
		{"release description outside a tag", "CI_RELEASE_DESCRIPTION", "push", vars.MomentJob, true, false},

		{"merge request with labels", "CI_MERGE_REQUEST_LABELS", "merge_request_event", vars.MomentRules, true, true},
		{"merge request without labels", "CI_MERGE_REQUEST_LABELS", "merge_request_event", vars.MomentRules, false, false},
		{"labels outside a merge request", "CI_MERGE_REQUEST_LABELS", "push", vars.MomentRules, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := vars.NewFilter(tt.source, false, tt.moment)
			if tt.source == "tag" {
				f = vars.NewFilter("push", true, tt.moment)
			}
			if !f.Listed(tt.variable) {
				t.Fatalf("%s has no row in the matrix", tt.variable)
			}
			if got := f.Allows(tt.variable, tt.provided); got != tt.want {
				t.Errorf("NewFilter(%q).Allows(%s, provided=%v) = %v, want %v",
					tt.source, tt.variable, tt.provided, got, tt.want)
			}
		})
	}
}

func TestUnmeasuredSourcesReadAColumnAndSaySo(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"chat", "container_registry_push", "duo_workflow"} {
		f := vars.NewFilter(source, false, vars.MomentRules)
		if f.Column() != vars.ColumnPush || f.Measured() {
			t.Errorf("NewFilter(%q): column %s, measured %v; want push, not measured", source, f.Column(), f.Measured())
		}
	}
}

type columnAnswer struct {
	Column   vars.Column
	Measured bool
}

func TestColumnOfEverySource(t *testing.T) {
	t.Parallel()

	const (
		branchGolden  = "the matrix of testdata/presence is taken on a branch"
		noGolden      = "no matrix by decision (ADR-0017); the push column stands in"
		tagUnmeasured = "testdata/presence has a tag matrix for push only; a tag ref reads the tag column, unmeasured"
	)
	tests := []struct {
		source string
		tag    bool
		want   columnAnswer
		why    string
	}{
		{source: "push", want: columnAnswer{vars.ColumnPush, true}, why: "testdata/presence/push.json"},
		{source: "push", tag: true, want: columnAnswer{vars.ColumnTag, true}, why: "testdata/presence/tag.json: a tag pipeline reports source push"},
		{source: "merge_request_event", want: columnAnswer{vars.ColumnMR, true}, why: "testdata/presence/mr.json"},
		{source: "merge_request_event", tag: true, want: columnAnswer{vars.ColumnMR, false},
			why: "no matrix of a merge request on a tag ref: mr.json is taken on the source branch; refusing the pair is tail 106"},
		{source: "schedule", want: columnAnswer{vars.ColumnSchedule, true}, why: "testdata/presence/schedule.json"},
		{source: "schedule", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "api", want: columnAnswer{vars.ColumnAPI, true}, why: "testdata/presence/api.json"},
		{source: "api", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "web", want: columnAnswer{vars.ColumnAPI, true}, why: "testdata/presence/web.json equals api.json; " + branchGolden},
		{source: "web", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "trigger", want: columnAnswer{vars.ColumnPush, true}, why: "testdata/presence/trigger.json is push.json and three trigger variables; " + branchGolden},
		{source: "trigger", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "parent_pipeline", want: columnAnswer{vars.ColumnPush, true}, why: "testdata/presence/parent_pipeline.json is push.json and three upstream variables; " + branchGolden},
		{source: "parent_pipeline", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "pipeline", want: columnAnswer{vars.ColumnPush, true}, why: "testdata/presence/pipeline.json is push.json and three upstream variables; " + branchGolden},
		{source: "pipeline", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},

		{source: "external", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "external", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "chat", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "chat", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "webide", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "webide", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "external_pull_request_event", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "external_pull_request_event", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "ondemand_dast_scan", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "ondemand_dast_scan", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "ondemand_dast_validation", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "ondemand_dast_validation", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "security_orchestration_policy", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "security_orchestration_policy", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "container_registry_push", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "container_registry_push", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "duo_workflow", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "duo_workflow", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "pipeline_execution_policy_schedule", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "pipeline_execution_policy_schedule", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
		{source: "dependency_management_security_update", want: columnAnswer{vars.ColumnPush, false}, why: noGolden},
		{source: "dependency_management_security_update", tag: true, want: columnAnswer{vars.ColumnTag, false}, why: tagUnmeasured},
	}

	stated := map[string][]bool{}
	for _, tt := range tests {
		stated[tt.source] = append(stated[tt.source], tt.tag)
	}
	for _, source := range vars.PipelineSources() {
		if diff := cmp.Diff([]bool{false, true}, stated[source]); diff != "" {
			t.Errorf("source %s: the table states the refs (-branch,tag +got):\n%s", source, diff)
		}
		delete(stated, source)
	}
	for source := range stated {
		t.Errorf("the table has rows for %q, which is not in PipelineSources()", source)
	}

	for _, tt := range tests {
		name := tt.source
		if tt.tag {
			name += "/tag"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			column, measured := vars.ColumnOf(tt.source, tt.tag)
			if diff := cmp.Diff(tt.want, columnAnswer{column, measured}); diff != "" {
				t.Errorf("ColumnOf(%q, tag=%v) (-want +got):\n%s\nwhy: %s", tt.source, tt.tag, diff, tt.why)
			}
		})
	}
}

func TestFeatureVariableFollowsTheProfile(t *testing.T) {
	t.Parallel()
	on, _ := vars.Synthesize(vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main",
		Variables: map[string]string{"CI_DEPLOY_FREEZE": "true"}}}, vars.MomentRules)
	if p, _ := on.Lookup("CI_DEPLOY_FREEZE"); !p.Defined || p.Value != "true" {
		t.Errorf("CI_DEPLOY_FREEZE stated by the profile = %q (defined %v), want \"true\"", p.Value, p.Defined)
	}
	off, _ := vars.Synthesize(vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main"}}, vars.MomentRules)
	if p, _ := off.Lookup("CI_DEPLOY_FREEZE"); p.Defined {
		t.Errorf("CI_DEPLOY_FREEZE without the feature is defined (%q), want not defined", p.Value)
	}
}
