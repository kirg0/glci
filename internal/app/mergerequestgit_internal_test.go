package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

func twoCommits(t *testing.T) (root, fork string) {
	t.Helper()

	skipWithoutRealGit(t)
	root = testfs.TempDir(t)
	runGit(t, root, "init", "--quiet", "--initial-branch=main")
	commit := func(name string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, root, "add", name)
		runGit(t, root, "-c", "commit.gpgsign=false", "-c", "user.name=glci", "-c", "user.email=glci@example.invalid",
			"commit", "--quiet", "-m", name)
	}
	commit("first")
	runGit(t, root, "branch", "older")
	runGit(t, root, "tag", "v1")
	commit("second")
	runGit(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGit(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	commit("third")

	older := rulesBaseSHA(t, root, "older")

	return root, older
}

func rulesBaseSHA(t *testing.T, root, baseRef string) string {
	t.Helper()

	r := mrRun(root, ProfileInput{Source: "merge_request_event", BaseRef: baseRef})
	v := r.diffBase()
	if !v.OK() {
		t.Fatalf("no merge base of %q: %s", baseRef, v)
	}

	return v.Text
}

func mrRun(root string, p ProfileInput) *runVariables {
	return newRunVariables(context.Background(), root, LintOptions{ProfileInput: p, Environ: []string{}}, vars.Local{})
}

func TestProfilesOfASetShareTheGitAnswers(t *testing.T) {
	t.Parallel()

	root, fork := twoCommits(t)
	first := mrRun(root, ProfileInput{Source: "merge_request_event", BaseRef: "older"})
	res := LintResult{root: root, variables: first}
	peers := []*runVariables{
		res.variablesFor(LintOptions{}, ProfileInput{Source: "merge_request_event", BaseRef: "older"}),
		res.variablesFor(LintOptions{}, ProfileInput{Source: "merge_request_event", BaseRef: "older", Ref: "x"}),
		first.downstreamFor(bridge{trigger: &model.Trigger{}}),
	}
	if got := first.diffBase(); !got.OK() || got.Text != fork {
		t.Fatalf("diffBase() = %s, want %s", got, fork)
	}
	name := first.baseRefName("older")
	if !name.OK() || name.Text != "refs/heads/older" {
		t.Fatalf("baseRefName(older) = %s, want refs/heads/older", name)
	}

	for _, p := range peers {
		p.gitContext()
	}
	if err := os.Rename(filepath.Join(root, ".git"), filepath.Join(root, "moved.git")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() {
			if got := p.diffBase(); !got.OK() || got.Text != fork {
				t.Errorf("peer %d: diffBase() = %s, want the answer already read, %s", i, got, fork)
			}
			if got := p.baseRefName("older"); got != name {
				t.Errorf("peer %d: baseRefName(older) = %s, want %s", i, got, name)
			}
		})
	}
	wg.Wait()

	other := res.variablesFor(LintOptions{}, ProfileInput{Source: "merge_request_event", BaseRef: "v1"})
	if got := other.diffBase(); got.OK() {
		t.Errorf("diffBase() of another base ref = %s without a repository: the memo is not keyed by the base ref", got)
	}
}

func TestGitAnswersOfOneNameStayApart(t *testing.T) {
	t.Parallel()

	root, fork := twoCommits(t)
	runGit(t, root, "-c", "user.name=glci", "-c", "user.email=glci@example.invalid", "tag", "-f", "-a", "-m", "zzz message", "v1", "older")
	r := mrRun(root, ProfileInput{Source: "merge_request_event", BaseRef: "v1"})

	if got := r.tagMessage("v1"); got.Text != "zzz message" {
		t.Errorf("tagMessage(v1) = %s, want the message of the tag", got)
	}
	if got := r.baseRefName("v1"); got.Text != "refs/tags/v1" {
		t.Errorf("baseRefName(v1) = %s, want refs/tags/v1", got)
	}
	if got := r.diffBase(); got.Text != fork {
		t.Errorf("diffBase() = %s, want %s", got, fork)
	}
}

func TestBaseRefNameAsksNoGitUnderNoGit(t *testing.T) {
	t.Parallel()

	root, _ := twoCommits(t)
	r := newRunVariables(context.Background(), root, LintOptions{NoGit: true, Environ: []string{}}, vars.Local{})
	if got := r.baseRefName("older"); got.OK() || got.Reason != "git is not asked" {
		t.Errorf("baseRefName(older) = %s, want unknown: git is not asked", got)
	}
}

func TestFactsOfAChildKeepTheDeclaredSource(t *testing.T) {
	t.Parallel()

	parent := newRunVariables(context.Background(), testfs.TempDir(t), LintOptions{
		ProfileInput: ProfileInput{Source: "merge_request_event"},
		NoGit:        true,
		Environ:      []string{"GITLAB_CI=true", "CI_COMMIT_TAG=v9"},
	}, vars.Local{ProjectID: "42"})
	child := parent.downstreamFor(bridge{trigger: &model.Trigger{}})

	for _, tc := range []struct {
		name   string
		r      *runVariables
		source string
	}{
		{"parent", parent, "merge_request_event"},
		{"child", child, "parent_pipeline"},
	} {
		res, _ := vars.Synthesize(tc.r.facts(), vars.MomentRules)
		source, _ := res.Lookup("CI_PIPELINE_SOURCE")
		tag, _ := res.Lookup("CI_COMMIT_TAG")
		id, _ := res.Lookup("CI_PROJECT_ID")
		if source.Value != tc.source || tag.Defined || id.Value != "42" {
			t.Errorf("%s: source %q, tag defined %v (%q), project id %q; want %q, no tag, 42",
				tc.name, source.Value, tag.Defined, tag.Value, id.Value, tc.source)
		}
	}
}

func TestLocalFactsCarryTheProjectID(t *testing.T) {
	t.Parallel()

	if got := localFacts(config.Local{DefaultBranch: "main", ProjectID: new(int64(42))}); got != (vars.Local{DefaultBranch: "main", ProjectID: "42"}) {
		t.Errorf("localFacts = %+v", got)
	}
	if got := localFacts(config.Local{}); got != (vars.Local{}) {
		t.Errorf("localFacts of an empty local.yml = %+v, want empty", got)
	}
}
