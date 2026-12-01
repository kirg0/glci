package app_test

import (
	"context"
	"slices"
	"testing"

	"github.com/kiril/glci/internal/app"
)

func TestLintIncludeSeesTheSourceOfTheRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		source string
		jobs   []string
		diag   string
	}{
		{name: "no --source is push", jobs: []string{"on-push"}},
		{name: "--source push", source: "push", jobs: []string{"on-push"}},
		{name: "--source merge_request_event", source: "merge_request_event", jobs: []string{"on-mr"}},
		{name: "--source schedule", source: "schedule", jobs: []string{"on-schedule"}},
		{name: "--source web has no file", source: "web", diag: "inc.local"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml":          "include:\n  - local: \"/$CI_PIPELINE_SOURCE.yml\"\n",
				"push.yml":                "on-push:\n  script: make push\n",
				"merge_request_event.yml": "on-mr:\n  script: make mr\n",
				"schedule.yml":            "on-schedule:\n  script: make schedule\n",
			})
			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: true,
				ProfileInput: app.ProfileInput{Profile: "default", Source: tt.source},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if tt.diag != "" {
				if got := codesOf(res.Diags); !slices.Contains(got, tt.diag) {
					t.Errorf("diagnostics = %v, want %s among them", got, tt.diag)
				}

				return
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if got := jobNames(res); !slices.Equal(got, tt.jobs) {
				t.Errorf("jobs = %v, want %v", got, tt.jobs)
			}
		})
	}
}

func TestLintIncludeSeesTheRefOfTheCommandLine(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	tests := []struct {
		name    string
		noGit   bool
		ref     string
		tag     bool
		environ []string
		jobs    []string
	}{
		{name: "git alone answers", jobs: []string{"on-feature-x", "tag-none"}},
		{name: "--ref over git", ref: "main", jobs: []string{"on-main", "tag-none"}},
		{name: "--ref under --no-git", noGit: true, ref: "main", jobs: []string{"on-main", "tag-none"}},
		{name: "--ref over the environment inside CI", ref: "main",
			environ: []string{"GITLAB_CI=true", "CI_COMMIT_REF_NAME=from-env"}, jobs: []string{"on-main", "tag-none"}},
		{name: "the environment inside CI without --ref",
			environ: []string{"GITLAB_CI=true", "CI_COMMIT_REF_NAME=from-env"}, jobs: []string{"on-from-env", "tag-none"}},
		{name: "a tag is the ref and CI_COMMIT_TAG", noGit: true, ref: "v1", tag: true, jobs: []string{"on-v1", "tag-v1"}},
		{name: "the same name as a branch is no tag", noGit: true, ref: "v1", jobs: []string{"on-v1", "tag-none"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml": "include:\n" +
					"  - local: /ci/on-$CI_COMMIT_REF_NAME.yml\n" +
					"  - local: /ci/tag-${CI_COMMIT_TAG}none.yml\n",
				"ci/on-feature-x.yml": "on-feature-x:\n  script: make\n",
				"ci/on-main.yml":      "on-main:\n  script: make\n",
				"ci/on-from-env.yml":  "on-from-env:\n  script: make\n",
				"ci/on-v1.yml":        "on-v1:\n  script: make\n",
				"ci/tag-none.yml":     "tag-none:\n  script: make\n",
				"ci/tag-v1none.yml":   "tag-v1:\n  script: make\n",
			})
			mustGit(t, root, "-c", "init.defaultBranch=feature-x", "init")
			mustGit(t, root, "add", "--all")
			mustGit(t, root, "-c", "commit.gpgsign=false", "commit", "-m", "fixture")

			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: tt.noGit, Environ: tt.environ,
				ProfileInput: app.ProfileInput{Profile: "default", Ref: tt.ref, RefTag: tt.tag},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if got := jobNames(res); !slices.Equal(got, tt.jobs) {
				t.Errorf("jobs = %v, want %v", got, tt.jobs)
			}
		})
	}
}
