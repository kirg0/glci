package app_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/app"
)

func gitIn(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+nothing,
		"GIT_CONFIG_SYSTEM="+nothing,
		"GIT_AUTHOR_NAME=Ann Author",
		"GIT_AUTHOR_EMAIL=ann@example.invalid",
		"GIT_COMMITTER_NAME=Cid Committer",
		"GIT_COMMITTER_EMAIL=cid@example.invalid",
	)
	out, err := cmd.CombinedOutput()

	return strings.TrimSpace(string(out)), err
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	if out, err := gitIn(t, dir, args...); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func skipWithoutGit(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}
}

func jobNames(res app.LintResult) []string {
	names := make([]string, 0, len(res.Pipeline.Jobs))
	for name := range res.Pipeline.Jobs {
		names = append(names, name)
	}
	slices.Sort(names)

	return names
}

func TestLintExpandsAnIncludeWithTheRefOfTheRun(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	tests := []struct {
		name    string
		noGit   bool
		hostEnv bool
		environ []string
		want    string
	}{
		{name: "the branch of the repository", want: "from-branch"},
		{name: "--no-git leaves the ref unknown", noGit: true, want: "from-base"},
		{name: "GITLAB_CI=true: the environment answers the row",
			environ: []string{"GITLAB_CI=true", "CI_COMMIT_REF_NAME=from-env"}, want: "from-env"},
		{name: "GITLAB_CI=true under --no-git: the environment still answers",
			noGit: true, environ: []string{"GITLAB_CI=true", "CI_COMMIT_REF_NAME=from-env"}, want: "from-env"},
		{name: "outside CI the environment is not a source",
			environ: []string{"CI_COMMIT_REF_NAME=from-env"}, want: "from-branch"},
		{name: "--host-env lets the environment in above the predefined level",
			hostEnv: true, environ: []string{"CI_COMMIT_REF_NAME=from-env"}, want: "from-env"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml":                 "include:\n  - local: /ci/base$CI_COMMIT_REF_NAME.yml\nroot-job:\n  script: make\n",
				"ci/basefeature-x.yml":           "from-branch:\n  script: make branch\n",
				"ci/base.yml":                    "from-base:\n  script: make base\n",
				"ci/basefrom-env.yml":            "from-env:\n  script: make env\n",
				"ci/base$CI_COMMIT_REF_NAME.yml": "unexpanded:\n  script: make wrong\n",
			})
			mustGit(t, root, "-c", "init.defaultBranch=feature-x", "init")
			mustGit(t, root, "add", "--all")
			mustGit(t, root, "-c", "commit.gpgsign=false", "commit", "-m", "fixture")

			res, err := app.Lint(context.Background(), app.LintOptions{
				File:         ".gitlab-ci.yml",
				Root:         root,
				ProfileInput: app.ProfileInput{Profile: "default"},
				NoGit:        tt.noGit,
				HostEnv:      tt.hostEnv,
				Environ:      tt.environ,
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if got, want := jobNames(res), []string{tt.want, "root-job"}; !slices.Equal(got, want) {
				t.Errorf("jobs = %v, want %v", got, want)
			}
		})
	}
}

func TestLintOutsideARepositoryExpandsToNothingAndSaysNothing(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - local: /ci/base$CI_COMMIT_REF_NAME.yml\nroot-job:\n  script: make\n",
		"ci/base.yml":    "from-base:\n  script: make base\n",
	})
	if out, err := gitIn(t, root, "rev-parse", "--git-dir"); err == nil {
		t.Skipf("the temporary directory %s is inside a git repository (%s): the case needs a directory outside one", root, out)
	}

	res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, ProfileInput: app.ProfileInput{Profile: "default"}, Environ: nil, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	if !res.Warnings.IsEmpty() {
		t.Errorf("warnings = %v, want none: what git could not tell is `glci vars`' to print", res.Warnings.Error())
	}
	if _, ok := res.Pipeline.Jobs["from-base"]; !ok {
		t.Errorf("jobs = %v, want from-base: an unknown ref expands to the empty string", res.Pipeline.Order)
	}
}
