package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

const (
	pipelineBranch = "+refs/heads/feature:refs/remotes/origin/feature"
	everyBranch    = "+refs/heads/*:refs/remotes/origin/*"
)

var runnerEnv = []string{"GITLAB_CI=true", "CI_DEFAULT_BRANCH=main", "CI_PIPELINE_SOURCE=push"}

func skipWithoutGitBinary(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}
}

func gitAnswers(dir string, args ...string) bool {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)

	return cmd.Run() == nil
}

// main and feature fork at base: the merge base with main sees docs/a.md and
// src/b.go, HEAD~1 sees only src/b.go
func runnerUpstream(t *testing.T) string {
	t.Helper()

	dir := testfs.TempDir(t)
	runGit(t, dir, "-c", "init.defaultBranch=main", "init", "--quiet")
	commit := func(rel string) {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "add", "--all")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", rel)
	}
	commit("base.txt")
	runGit(t, dir, "checkout", "--quiet", "-b", "feature")
	commit("docs/a.md")
	commit("src/b.go")
	runGit(t, dir, "checkout", "--quiet", "main")
	commit("main/m.txt")

	return dir
}

func runnerClone(t *testing.T, upstream string, depth int, refspec string) string {
	t.Helper()

	url := "file://" + filepath.ToSlash(upstream)
	if !strings.HasPrefix(filepath.ToSlash(upstream), "/") {
		url = "file:///" + filepath.ToSlash(upstream)
	}
	dir := testfs.TempDir(t)
	runGit(t, dir, "init", "--quiet")
	runGit(t, dir, "remote", "add", "origin", url)
	fetch := []string{"fetch", "--quiet", "--no-tags"}
	if depth > 0 {
		fetch = append(fetch, "--depth", strconv.Itoa(depth))
	}
	runGit(t, dir, append(fetch, "origin", refspec)...)
	runGit(t, dir, "checkout", "--quiet", "--detach", "refs/remotes/origin/feature")

	if gitAnswers(dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/HEAD") {
		t.Fatal("the clone has origin/HEAD, which a runner never sets; the case would prove nothing about CI")
	}
	if gitAnswers(dir, "symbolic-ref", "--quiet", "HEAD") {
		t.Fatal("HEAD of the clone is on a branch; a runner leaves it detached")
	}
	if has := gitAnswers(dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main^{commit}"); has != (refspec == everyBranch) {
		t.Fatalf("origin/main in the clone: %v, want %v for the refspec %s", has, refspec == everyBranch, refspec)
	}

	return dir
}

func shallowOn(t *testing.T, root string, environ []string, local string) check.Result {
	t.Helper()

	env := NewCheckEnvFor(config.Checks{}, false, CheckInputs{Root: root, Environ: environ, LocalDefaultBranch: local})
	for _, c := range check.EnvChecks() {
		if c.ID == check.EnvGitShallow {
			return c.Run(t.Context(), env)
		}
	}
	t.Fatal("check.EnvChecks has no env.git.shallow")

	return check.Result{}
}

func TestShallowCheckOnARunnerClone(t *testing.T) {
	t.Parallel()
	skipWithoutGitBinary(t)

	upstream := runnerUpstream(t)
	tests := []struct {
		name        string
		depth       int
		refspec     string
		environ     []string
		local       string
		status      check.Status
		detail      []string
		detailLacks []string
		long        []string
		longLacks   []string
		why         string
	}{
		{name: "GIT_DEPTH 0 holds the default branch", refspec: everyBranch, environ: runnerEnv,
			status: check.StatusPass, detail: []string{"origin/main"},
			why: "the name comes from CI_DEFAULT_BRANCH and origin/main was fetched with every other branch"},
		{name: "a fetch of the pipeline branch lacks the default branch", refspec: pipelineBranch, environ: runnerEnv,
			status: check.StatusFail, detail: []string{"no-default-branch"}, detailLacks: []string{"shallow-repository"},
			long: []string{"git fetch origin main", "GIT_DEPTH: 0", "--base-ref"}, longLacks: []string{"set-head", "--unshallow"},
			why: "the runner fetches only the pipeline branch at a depth above zero"},
		{name: "a depth-limited fetch carries the shallow sign", depth: 1, refspec: pipelineBranch, environ: runnerEnv,
			status: check.StatusFail, detail: []string{"shallow-repository, no-default-branch"},
			long: []string{"git fetch --unshallow", "git fetch origin main", "GIT_DEPTH: 0"},
			why:  "GIT_DEPTH above zero: the history stops short and the default branch is missing"},
		{name: "control: the same clone outside CI names no default branch", refspec: everyBranch,
			status: check.StatusFail, detail: []string{"no-default-branch"},
			long: []string{"git remote set-head origin --auto"}, longLacks: []string{"git fetch origin main"},
			why: "without CI_DEFAULT_BRANCH and origin/HEAD nothing names the branch; the pass above is the environment's doing"},
		{name: "GITLAB_CI other than true leaves CI_DEFAULT_BRANCH out", refspec: everyBranch,
			environ: []string{"GITLAB_CI=1", "CI_DEFAULT_BRANCH=main"},
			status:  check.StatusFail, detail: []string{"no-default-branch"},
			long: []string{"git remote set-head origin --auto"},
			why:  "CI_DEFAULT_BRANCH is read only under GITLAB_CI=true"},
		{name: "local.yml names the default branch without origin/HEAD", refspec: everyBranch, local: "main",
			status: check.StatusPass, detail: []string{"origin/main"},
			why: "default_branch of local.yml is the last source of the name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := shallowOn(t, runnerClone(t, upstream, tt.depth, tt.refspec), tt.environ, tt.local)
			if r.Status != tt.status {
				t.Errorf("Status = %s, want %s (Detail %q)", r.Status, tt.status, r.Detail)
			}
			for _, s := range tt.detail {
				if !strings.Contains(r.Detail, s) {
					t.Errorf("Detail = %q, want it to hold %q", r.Detail, s)
				}
			}
			for _, s := range tt.detailLacks {
				if strings.Contains(r.Detail, s) {
					t.Errorf("Detail = %q, want it without %q", r.Detail, s)
				}
			}
			for _, s := range tt.long {
				if !strings.Contains(r.Long, s) {
					t.Errorf("Long = %q, want it to hold %q", r.Long, s)
				}
			}
			for _, s := range tt.longLacks {
				if strings.Contains(r.Long, s) {
					t.Errorf("Long = %q, want it without %q", r.Long, s)
				}
			}
			if t.Failed() {
				t.Logf("why: %s", tt.why)
			}
		})
	}
}

func TestChangesTakeTheMergeBaseOnARunnerClone(t *testing.T) {
	t.Parallel()
	skipWithoutGitBinary(t)

	upstream := runnerUpstream(t)
	tests := []struct {
		name      string
		refspec   string
		environ   []string
		source    rules.ChangeSource
		satisfied bool
		reason    []string
		why       string
	}{
		{name: "the default branch is in the clone", refspec: everyBranch, environ: runnerEnv,
			source: rules.ChangeSourceMergeBase, satisfied: true, reason: []string{"origin/main"},
			why: "regression: inside CI the name comes from CI_DEFAULT_BRANCH, so the merge base runs although origin/HEAD is unset"},
		{name: "control: outside CI the same clone falls to HEAD~1", refspec: everyBranch,
			source: rules.ChangeSourceParent, satisfied: false, reason: []string{"HEAD~1", "origin/<default>"},
			why: "with no source naming the branch the chain passes over the merge base"},
		{name: "the default branch is not in the clone", refspec: pipelineBranch, environ: runnerEnv,
			source: rules.ChangeSourceParent, satisfied: false, reason: []string{"HEAD~1", "origin/main"},
			why: "the name is known and the ref is missing: the step is passed over, saying which ref"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := newRunVariables(context.Background(), runnerClone(t, upstream, 0, tt.refspec), LintOptions{Environ: tt.environ}, vars.Local{})
			d, err := rules.NewChanges(r.changesBase()).Eval(model.Changes{Paths: []string{"docs/**/*"}}, nil)
			if err != nil {
				t.Fatalf("Eval: %v", err)
			}
			if d.Source != tt.source {
				t.Errorf("Source = %s, want %s (reason %q)", d.Source, tt.source, d.Reason)
			}
			if d.Satisfied != tt.satisfied {
				t.Errorf("Satisfied = %v, want %v (changed %v)", d.Satisfied, tt.satisfied, d.Changed)
			}
			for _, s := range tt.reason {
				if !strings.Contains(d.Reason, s) {
					t.Errorf("Reason = %q, want it to name %q", d.Reason, s)
				}
			}
			if t.Failed() {
				t.Logf("why: %s", tt.why)
			}
		})
	}
}
