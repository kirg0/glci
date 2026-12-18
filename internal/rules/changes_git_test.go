package rules_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/testfs"
)

func skipWithoutGit(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the cases that ask the real git are obligatory in CI, where it is installed", err)
	}
}

func gitEnv(dir string) []string {
	nothing := filepath.Join(dir, "no-such-gitconfig")
	return append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+nothing,
		"GIT_CONFIG_SYSTEM="+nothing,
		"GIT_AUTHOR_NAME=Ann Author",
		"GIT_AUTHOR_EMAIL=ann@example.invalid",
		"GIT_COMMITTER_NAME=Cid Committer",
		"GIT_COMMITTER_EMAIL=cid@example.invalid",
		"GIT_AUTHOR_DATE=2020-01-02T03:04:05+00:00",
		"GIT_COMMITTER_DATE=2021-06-07T08:09:10+00:00",
	)
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(dir)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		stderr := ""
		if errors.As(err, &exit) {
			stderr = string(exit.Stderr)
		}
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr)
	}
	return strings.TrimRight(string(out), "\r\n")
}

func commitFile(t *testing.T, dir, name, message string) {
	t.Helper()

	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(message+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "--all")
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", message)
}

func upstream(t *testing.T) string {
	t.Helper()

	skipWithoutGit(t)
	dir := testfs.TempDir(t)
	gitIn(t, dir, "-c", "init.defaultBranch=main", "init", "--quiet")
	commitFile(t, dir, "c1.txt", "c1")
	commitFile(t, dir, "c2.txt", "c2")
	fork := gitIn(t, dir, "rev-parse", "HEAD")
	commitFile(t, dir, "main/c3.txt", "c3")

	gitIn(t, dir, "checkout", "--quiet", "-b", "feature", fork)
	commitFile(t, dir, "src/f1.go", "f1")
	commitFile(t, dir, "src/f2.go", "f2")

	gitIn(t, dir, "checkout", "--quiet", "--orphan", "orphan")
	gitIn(t, dir, "rm", "-r", "--quiet", "--cached", ".")
	commitFile(t, dir, "orphan/o1.txt", "o1")

	gitIn(t, dir, "checkout", "--quiet", "--force", "main")
	return dir
}

func cloneOf(t *testing.T, src string, opts ...string) string {
	t.Helper()

	dst := filepath.Join(testfs.TempDir(t), "clone")
	url := "file://" + filepath.ToSlash(src)
	if !strings.HasPrefix(filepath.ToSlash(src), "/") {
		url = "file:///" + filepath.ToSlash(src)
	}
	args := append([]string{"clone", "--quiet", "--branch", "feature"}, opts...)
	args = append(args, url, dst)
	cmd := exec.Command("git", args...)
	cmd.Env = gitEnv(filepath.Dir(dst))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("git clone %v could not be made on this machine (%v):\n%s", opts, err, out)
	}
	return dst
}

func changesOver(t *testing.T, dir, baseRef string) *rules.Changes {
	t.Helper()

	ctx, _ := gitctx.Reader{Root: dir}.Read(context.Background())
	if !ctx.HeadSHA.OK() {
		t.Fatalf("HEAD of the clone reads %s", ctx.HeadSHA)
	}
	return rules.NewChanges(rules.Base{
		BaseRef: baseRef,
		Git:     ctx,
		Repo:    gitctx.Differ{Root: dir, Git: gitctx.CLI{}, Ctx: context.Background()},
	})
}

func evalChanges(t *testing.T, c *rules.Changes, compareTo string, paths ...string) (rules.ChangesDecision, error) {
	t.Helper()

	var ref *string
	if compareTo != "" {
		ref = &compareTo
	}

	return c.Eval(model.Changes{Paths: paths, CompareTo: ref}, nil)
}

func TestRealChainTakesTheMergeBaseWithTheDefaultBranch(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t))
	if err := os.WriteFile(filepath.Join(dir, "src", "dirty.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := changesOver(t, dir, "")

	for _, tc := range []struct {
		glob string
		want bool
	}{
		{"src/*.go", true},
		{"src/f1.go", true},
		{"main/**/*", false},
		{"src/dirty.go", false},
	} {
		d, err := evalChanges(t, c, "", tc.glob)
		if err != nil {
			t.Fatalf("%s: %v", tc.glob, err)
		}
		if d.Source != rules.ChangeSourceMergeBase {
			t.Errorf("%s: Source = %s, want merge base (reason %q)", tc.glob, d.Source, d.Reason)
		}
		if d.Satisfied != tc.want {
			t.Errorf("%s: Satisfied = %v, want %v (changed %v)", tc.glob, d.Satisfied, tc.want, d.Changed)
		}
	}
}

func TestRealBaseRefComesFirst(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t))
	d, err := evalChanges(t, changesOver(t, dir, "main"), "", "src/f2.go")
	if err != nil {
		t.Fatal(err)
	}
	if d.Source != rules.ChangeSourceBaseRef || !d.Satisfied {
		t.Errorf("--base-ref main: Source = %s, Satisfied = %v; want base ref, true (reason %q)", d.Source, d.Satisfied, d.Reason)
	}
}

func TestRealDepthOneCloneExhaustsTheChain(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t), "--depth", "1", "--no-single-branch")
	d, err := evalChanges(t, changesOver(t, dir, ""), "", "nothing/matches/this")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Satisfied || d.Source != rules.ChangeSourceNone {
		t.Errorf("depth one: Satisfied = %v, Source = %s; want true, none (reason %q)", d.Satisfied, d.Source, d.Reason)
	}
	for _, step := range []string{"origin/main", "HEAD~1"} {
		if !strings.Contains(d.Reason, step) {
			t.Errorf("depth one: reason %q does not name the failed step %s", d.Reason, step)
		}
	}
}

func TestRealCompareTo(t *testing.T) {
	t.Parallel()

	src := upstream(t)
	full := cloneOf(t, src)
	shallow := cloneOf(t, src, "--depth", "1", "--no-single-branch")

	cases := []struct {
		name      string
		dir       string
		compareTo string
		glob      string
		want      bool
		source    rules.ChangeSource
		err       string
	}{
		{name: "branch_on_origin", dir: full, compareTo: "main", glob: "src/f1.go", want: true, source: rules.ChangeSourceCompareTo},
		{name: "branch_on_origin_excludes_main", dir: full, compareTo: "main", glob: "main/c3.txt", want: false, source: rules.ChangeSourceCompareTo},
		{name: "sha", dir: full, compareTo: "HEAD~1", glob: "src/f2.go", want: true, source: rules.ChangeSourceCompareTo},
		{name: "sha_excludes_older", dir: full, compareTo: "HEAD~1", glob: "src/f1.go", want: false, source: rules.ChangeSourceCompareTo},
		{name: "unknown_ref_complete_clone", dir: full, compareTo: "no-such-ref", glob: "**/*", err: compareToInvalid},
		{name: "unknown_ref_shallow_clone", dir: shallow, compareTo: "no-such-ref", glob: "nothing", want: true, source: rules.ChangeSourceNone},
		{name: "orphan_complete_clone", dir: full, compareTo: "orphan", glob: "**/*", want: false, source: rules.ChangeSourceCompareTo},
		{name: "orphan_shallow_clone", dir: shallow, compareTo: "orphan", glob: "nothing", want: true, source: rules.ChangeSourceNone},
		{name: "main_beyond_the_depth", dir: shallow, compareTo: "main", glob: "nothing", want: true, source: rules.ChangeSourceNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			d, err := evalChanges(t, changesOver(t, tc.dir, "feature"), tc.compareTo, tc.glob)
			if tc.err != "" {
				var cte *rules.CompareToError
				if !errors.As(err, &cte) || err.Error() != tc.err {
					t.Fatalf("compare_to %q: error %v, want %q", tc.compareTo, err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("compare_to %q: %v", tc.compareTo, err)
			}
			if d.Satisfied != tc.want || d.Source != tc.source {
				t.Errorf("compare_to %q, %s: Satisfied = %v, Source = %s; want %v, %s (reason %q, changed %v)",
					tc.compareTo, tc.glob, d.Satisfied, d.Source, tc.want, tc.source, d.Reason, d.Changed)
			}
			if d.Source == rules.ChangeSourceNone && !strings.Contains(d.Reason, tc.compareTo) {
				t.Errorf("compare_to %q: reason %q does not name it", tc.compareTo, d.Reason)
			}
		})
	}
}

func TestRealBaseRefThatNamesNoCommitIsTerminalOnAFullClone(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t))
	d, err := evalChanges(t, changesOver(t, dir, "nope"), "", "main/**/*")
	if err != nil {
		t.Fatal(err)
	}
	if d.Source != rules.ChangeSourceNone || !d.Satisfied {
		t.Errorf("Source = %s, Satisfied = %v; want none, true: origin/main is alive but --base-ref ends the chain", d.Source, d.Satisfied)
	}
	if !strings.Contains(d.Reason, "--base-ref") {
		t.Errorf("reason %q does not name --base-ref", d.Reason)
	}
	if want := gitIn(t, dir, "merge-base", "origin/main", "HEAD"); d.Base == want {
		t.Errorf("Base = %s, the merge base with origin/main: the chain went on past --base-ref", d.Base)
	}
}

func TestRealBaseRefWithUnrelatedHistoryComparesNothing(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t))
	d, err := evalChanges(t, changesOver(t, dir, "orphan"), "", "**/*")
	if err != nil {
		t.Fatal(err)
	}
	if d.Source != rules.ChangeSourceBaseRef || d.Satisfied || len(d.Changed) != 0 {
		t.Errorf("Source = %s, Satisfied = %v, Changed = %v; want --base-ref, false, none (reason %q)", d.Source, d.Satisfied, d.Changed, d.Reason)
	}
	if !strings.Contains(d.Reason, "and HEAD have unrelated histories, so nothing is compared and the clause is false") {
		t.Errorf("reason = %q, want the unrelated histories text", d.Reason)
	}
}

func TestRealBaseRefThatNamesNoCommitOnAShallowCloneIsOpen(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t), "--depth", "1", "--no-single-branch")
	d, err := evalChanges(t, changesOver(t, dir, "nope"), "", "main/**/*")
	if err != nil {
		t.Fatal(err)
	}
	if d.Source != rules.ChangeSourceNone || !d.Satisfied {
		t.Errorf("Source = %s, Satisfied = %v; want none, true (reason %q)", d.Source, d.Satisfied, d.Reason)
	}
	if !strings.Contains(d.Reason, "not known to be complete") {
		t.Errorf("reason %q does not say the clone is not known to be complete", d.Reason)
	}
}
