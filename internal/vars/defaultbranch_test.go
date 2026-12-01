package vars_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/vars"
)

func TestDefaultBranchNamerWalksEnvOriginHeadLocal(t *testing.T) {
	t.Parallel()

	const (
		headReason   = "refs/remotes/origin/HEAD is not set"
		brokenReason = "fatal: broken ref"
	)
	inCI := map[string]string{"GITLAB_CI": "true", "CI_DEFAULT_BRANCH": "trunk"}
	set := gitctx.Present("main")
	unset := gitctx.Absent(headReason)
	broken := gitctx.Unknown(brokenReason)

	tests := []struct {
		name  string
		env   map[string]string
		head  gitctx.Value
		local string
		want  gitctx.Value
		why   string
	}{
		{name: "environment_first_under_gitlab_ci", env: inCI, head: set, local: "develop",
			want: gitctx.Present("trunk"),
			why:  "a runner states CI_DEFAULT_BRANCH; under GITLAB_CI=true it outranks origin/HEAD and local.yml"},
		{name: "environment_over_an_unreadable_origin_head", env: inCI, head: broken, local: "",
			want: gitctx.Present("trunk"),
			why:  "once the environment names the branch, what git failed to say about origin/HEAD does not matter"},
		{name: "gitlab_ci_other_than_true_leaves_the_environment_out", env: map[string]string{"GITLAB_CI": "1", "CI_DEFAULT_BRANCH": "trunk"}, head: set, local: "",
			want: gitctx.Present("main"),
			why:  "the environment is read only under GITLAB_CI=true, the test env.ci makes"},
		{name: "ci_default_branch_without_gitlab_ci_is_not_a_source", env: map[string]string{"CI_DEFAULT_BRANCH": "trunk"}, head: unset, local: "",
			want: gitctx.Absent("no source names the default branch: CI_DEFAULT_BRANCH is read only under GITLAB_CI=true; " +
				headReason + "; local.yml sets no default_branch"),
			why: "a stray CI_DEFAULT_BRANCH in a developer's shell names nothing; the reason lists every source passed over"},
		{name: "gitlab_ci_without_ci_default_branch_goes_on_to_origin_head", env: map[string]string{"GITLAB_CI": "true"}, head: set, local: "develop",
			want: gitctx.Present("main"),
			why:  "an unset variable is not an answer; the chain goes on"},
		{name: "origin_head_over_local", head: set, local: "develop",
			want: gitctx.Present("main"),
			why:  "origin/HEAD is the second source, local.yml the third"},
		{name: "local_when_origin_head_is_not_set", head: unset, local: "develop",
			want: gitctx.Present("develop"),
			why:  "local.yml is the last source"},
		{name: "local_when_origin_head_could_not_be_read", head: broken, local: "develop",
			want: gitctx.Present("develop"),
			why:  "local.yml names the branch even when git could not say where origin/HEAD points"},
		{name: "unreadable_origin_head_and_nothing_else_stays_unknown", head: broken, local: "",
			want: broken,
			why:  "unknown is not absent: the name stays unknown, with git's own reason"},
		{name: "unreadable_origin_head_inside_ci_without_the_variable", env: map[string]string{"GITLAB_CI": "true"}, head: broken, local: "",
			want: broken,
			why:  "the missing variable does not turn an unknown origin/HEAD into an absent name"},
		{name: "nothing_names_the_branch_inside_ci", env: map[string]string{"GITLAB_CI": "true"}, head: unset, local: "",
			want: gitctx.Absent("no source names the default branch: CI_DEFAULT_BRANCH is unset or empty; " +
				headReason + "; local.yml sets no default_branch"),
			why: "absent, never main: the name is not guessed"},
		{name: "empty_ci_default_branch_goes_on_to_origin_head", env: map[string]string{"GITLAB_CI": "true", "CI_DEFAULT_BRANCH": ""}, head: set, local: "develop",
			want: gitctx.Present("main"),
			why:  "an empty CI_DEFAULT_BRANCH names no branch; the chain goes on to origin/HEAD"},
		{name: "empty_ci_default_branch_goes_on_to_local", env: map[string]string{"GITLAB_CI": "true", "CI_DEFAULT_BRANCH": ""}, head: unset, local: "develop",
			want: gitctx.Present("develop"),
			why:  "with origin/HEAD unset as well, local.yml names the branch"},
		{name: "empty_ci_default_branch_and_nothing_else", env: map[string]string{"GITLAB_CI": "true", "CI_DEFAULT_BRANCH": ""}, head: unset, local: "",
			want: gitctx.Absent("no source names the default branch: CI_DEFAULT_BRANCH is unset or empty; " +
				headReason + "; local.yml sets no default_branch"),
			why: "control: the empty value counts as unset, and the reason says so"},
		{name: "nil_environment", head: set, local: "",
			want: gitctx.Present("main"),
			why:  "no environment at all is the environment outside CI"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var lookup vars.Environ
			if tt.env != nil {
				lookup = env(tt.env)
			}
			name := vars.DefaultBranchNamer(lookup, tt.local)
			if diff := cmp.Diff(tt.want, name(tt.head)); diff != "" {
				t.Errorf("name (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}
