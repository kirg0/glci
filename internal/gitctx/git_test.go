package gitctx_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/testfs"
)

// Author and committer differ in name, address and date: equal ones hide a swap, ADR-0152
const (
	authorName     = "Ann Author"
	authorEmail    = "ann@example.invalid"
	committerName  = "Cid Committer"
	committerEmail = "cid@example.invalid"
	authorDate     = "2020-01-02T03:04:05+00:00"
	committerDate  = "2021-06-07T08:09:10+00:00"
	// HEAD's dates differ from its parent's: reading the wrong commit must not pass
	authorDate2    = "2022-03-04T05:06:07+00:00"
	committerDate2 = "2023-08-09T10:11:12+00:00"
)

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) *repo {
	t.Helper()

	skipWithoutGit(t)

	r := &repo{t: t, dir: testfs.TempDir(t)}
	r.git("-c", "init.defaultBranch=main", "init")
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()

	return runGit(r.t, r.dir, args...)
}

func (r *repo) commit(name, content, message string) {
	r.t.Helper()

	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(content), 0o644); err != nil {
		r.t.Fatalf("writing %s: %v", name, err)
	}
	r.git("add", "--", name)
	r.git("-c", "commit.gpgsign=false", "commit", "-m", message)
}

func (r *repo) read() (gitctx.Context, int) {
	r.t.Helper()

	ctx, list := gitctx.Reader{Root: r.dir}.Read(context.Background())
	checkReasons(r.t, ctx)
	return ctx, list.Len()
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+nothing,
		"GIT_CONFIG_SYSTEM="+nothing,
		"GIT_AUTHOR_NAME="+authorName,
		"GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME="+committerName,
		"GIT_COMMITTER_EMAIL="+committerEmail,
		"GIT_AUTHOR_DATE="+authorDate,
		"GIT_COMMITTER_DATE="+committerDate,
	)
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

func skipWithoutGit(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the cases that ask the real git are obligatory in CI, where it is installed", err)
	}
}

func fullClone(t *testing.T) *repo {
	t.Helper()

	r := newRepo(t)
	r.commit("first.txt", "one\n", "first: subject line\n\nfirst body\n")
	runGitAt(t, r.dir, authorDate2, committerDate2, "commit-2", "second: subject line\n\nsecond body line\n")
	r.git("tag", "v2.0.0")
	r.git("remote", "add", "origin", "https://example.invalid/group/project.git")
	r.git("update-ref", "refs/remotes/origin/main", "HEAD")
	r.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	return r
}

func runGitAt(t *testing.T, dir, author, committer, name, message string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, name), []byte("content\n"), 0o644); err != nil {
		t.Fatalf("writing %s: %v", name, err)
	}
	runGit(t, dir, "add", "--", name)

	cmd := exec.Command("git", "-c", "commit.gpgsign=false", "commit", "-m", message)
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+nothing,
		"GIT_CONFIG_SYSTEM="+nothing,
		"GIT_AUTHOR_NAME="+authorName,
		"GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME="+committerName,
		"GIT_COMMITTER_EMAIL="+committerEmail,
		"GIT_AUTHOR_DATE="+author,
		"GIT_COMMITTER_DATE="+committer,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
}

func TestRealCloneIsReadWholeAndThroughTheDefaultRunner(t *testing.T) {
	t.Parallel()

	r := fullClone(t)
	ctx, diags := r.read()

	if ctx.Repo != gitctx.FlagYes || !ctx.Asked {
		t.Fatalf("Repo = %s, Asked = %v, want yes and true", ctx.Repo, ctx.Asked)
	}
	if diags != 0 {
		t.Errorf("%d diagnostics on an ordinary clone, want none", diags)
	}

	head := r.git("rev-parse", "HEAD")
	parent := r.git("rev-parse", "HEAD~1")
	for _, tc := range []struct {
		name string
		got  gitctx.Value
		want string
	}{
		{"HeadSHA", ctx.HeadSHA, head},
		{"ShortSHA", ctx.ShortSHA, head[:8]},
		{"BeforeSHA", ctx.BeforeSHA, parent},
		{"Branch", ctx.Branch, "main"},
		{"Tag", ctx.Tag, "v2.0.0"},
		{"RemoteURL", ctx.RemoteURL, "https://example.invalid/group/project.git"},
		{"DefaultBranch", ctx.DefaultBranch, "main"},
		{"Title", ctx.Title, "second: subject line"},
	} {
		if !tc.got.OK() || tc.got.Text != tc.want {
			t.Errorf("%s = %s, want present(%q)", tc.name, renderValue(tc.got), tc.want)
		}
	}
	if got := ctx.Description.Text; got != "second body line\n" {
		t.Errorf("Description = %q, want the body of the commit", got)
	}
	if !strings.HasPrefix(ctx.Message.Text, "second: subject line\n") || !strings.Contains(ctx.Message.Text, "second body line") {
		t.Errorf("Message = %q, want the whole commit message", ctx.Message.Text)
	}
	if ctx.Detached != gitctx.FlagNo {
		t.Errorf("Detached = %s on a checked-out branch, want no", ctx.Detached)
	}
	if ctx.Shallow.Incomplete != gitctx.FlagNo {
		t.Errorf("Shallow.Incomplete = %s on a complete clone, want no: signs %s",
			ctx.Shallow.Incomplete, renderSigns(ctx.Shallow.Signs))
	}
	if ctx.Shallow.Reason != "" {
		t.Errorf("Shallow.Reason = %q although every probe answered", ctx.Shallow.Reason)
	}
}

func TestTimestampIsTheCommitterDateAndAuthorIsTheAuthorOfTheCommit(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit("only.txt", "one\n", "subject line\n")
	ctx, _ := r.read()

	if got, want := ctx.Author.Text, authorName+" <"+authorEmail+">"; got != want {
		t.Errorf("Author = %q, want %q: CI_COMMIT_AUTHOR is the author of the commit, and the committer here is %q",
			got, want, committerName)
	}
	if strings.Contains(ctx.Author.Text, committerName) || strings.Contains(ctx.Author.Text, committerEmail) {
		t.Errorf("Author = %q, which is the committer: the two are different fields of the commit and diverge on every rebase",
			ctx.Author.Text)
	}

	stamp, err := time.Parse(time.RFC3339, ctx.Timestamp.Text)
	if err != nil {
		t.Fatalf("Timestamp = %q, which does not parse as RFC 3339: %v", ctx.Timestamp.Text, err)
	}
	wantStamp, err := time.Parse(time.RFC3339, committerDate)
	if err != nil {
		t.Fatalf("the fixture's committer date does not parse: %v", err)
	}
	otherStamp, err := time.Parse(time.RFC3339, authorDate)
	if err != nil {
		t.Fatalf("the fixture's author date does not parse: %v", err)
	}
	if !stamp.Equal(wantStamp) {
		which := "neither the committer date nor the author date"
		if stamp.Equal(otherStamp) {
			which = "the author date"
		}
		t.Errorf("Timestamp = %q (%s), want the committer date %q: CI_COMMIT_TIMESTAMP is the committed date",
			ctx.Timestamp.Text, which, committerDate)
	}
}

func TestRealFirstCommitHasNoParentAndNoZeroes(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit("only.txt", "one\n", "subject line\n")
	ctx, diags := r.read()

	if ctx.BeforeSHA.State != gitctx.ValueAbsent {
		t.Errorf("BeforeSHA = %s, want absent on the first commit", renderValue(ctx.BeforeSHA))
	}
	for name, v := range values(ctx) {
		if strings.Contains(v.Text, zeroes) {
			t.Errorf("%s reads %q: the forty zeroes arrive from the pipeline source, never from git (SPEC §11.4)", name, v.Text)
		}
	}
	if ctx.Shallow.Has(gitctx.ShallowDepth) {
		t.Error("a repository with one commit was read as depth-limited")
	}
	if ctx.Shallow.Has(gitctx.ShallowBare) {
		t.Error("a repository with a working tree was read as bare")
	}
	if !ctx.HeadSHA.OK() {
		t.Errorf("HeadSHA = %s, want the sha of the only commit", renderValue(ctx.HeadSHA))
	}
	if ctx.Tag.State != gitctx.ValueAbsent {
		t.Errorf("Tag = %s, want absent: nothing tagged this commit", renderValue(ctx.Tag))
	}
	if diags != 0 {
		t.Errorf("%d diagnostics on a repository with one commit, want none: it is an ordinary state", diags)
	}
}

func TestRealDetachedHead(t *testing.T) {
	t.Parallel()

	r := fullClone(t)
	head := r.git("rev-parse", "HEAD")
	r.git("checkout", "--detach", head)

	ctx, _ := r.read()

	if ctx.Detached != gitctx.FlagYes {
		t.Errorf("Detached = %s after `git checkout --detach`, want yes", ctx.Detached)
	}
	if ctx.Branch.State != gitctx.ValueAbsent {
		t.Errorf("Branch = %s, want absent: git has no branch name for a detached HEAD", renderValue(ctx.Branch))
	}
	if !ctx.HeadSHA.OK() || ctx.HeadSHA.Text != head {
		t.Errorf("HeadSHA = %s, want present(%q): the commit is there, only the name is not", renderValue(ctx.HeadSHA), head)
	}
	if ctx.Shallow.Incomplete != gitctx.FlagNo {
		t.Errorf("Shallow.Incomplete = %s in a detached but complete clone, want no: signs %s",
			ctx.Shallow.Incomplete, renderSigns(ctx.Shallow.Signs))
	}
}

func TestRealDirectoryThatIsNotARepository(t *testing.T) {
	t.Parallel()

	skipWithoutGit(t)

	dir := testfs.TempDir(t)
	ctx, list := gitctx.Reader{Root: dir}.Read(context.Background())
	checkReasons(t, ctx)

	if ctx.Repo == gitctx.FlagYes {
		t.Skipf("the temporary directory %s lies inside a git repository on this machine, so the case has nothing to say", dir)
	}
	if ctx.Repo != gitctx.FlagNo {
		t.Errorf("Repo = %s, want no: git ran and refused, which is different from git not running", ctx.Repo)
	}
	if !ctx.Asked {
		t.Error("Asked is false, want true: git was run")
	}
	if ctx.Reason == "" {
		t.Error("Context.Reason is empty outside a repository")
	}
	e := findDiag(t, list, "the git context could not be read")
	if e.Hint == "" {
		t.Error("the diagnostic carries no hint")
	}
}

func TestRealBareRepositoryCarriesTheBareSign(t *testing.T) {
	t.Parallel()

	src := fullClone(t)
	dst := filepath.Join(testfs.TempDir(t), "bare.git")
	runGit(t, src.dir, "clone", "--bare", src.dir, dst)

	ctx, _ := gitctx.Reader{Root: dst}.Read(context.Background())
	checkReasons(t, ctx)

	if ctx.Repo != gitctx.FlagYes {
		t.Fatalf("Repo = %s in a bare repository, want yes: %s", ctx.Repo, ctx.Reason)
	}
	if !ctx.Shallow.Has(gitctx.ShallowBare) {
		t.Errorf("the bare sign is missing; signs = %s", renderSigns(ctx.Shallow.Signs))
	}
	if ctx.Shallow.Incomplete != gitctx.FlagYes {
		t.Errorf("Shallow.Incomplete = %s in a bare repository, want yes", ctx.Shallow.Incomplete)
	}
	if ctx.Shallow.Has(gitctx.ShallowDepth) {
		t.Error("a bare clone of the whole history was read as depth-limited as well")
	}
}

func TestRealShallowCloneCarriesTheDepthSign(t *testing.T) {
	t.Parallel()

	src := fullClone(t)
	dst := filepath.Join(testfs.TempDir(t), "shallow")
	if out, err := cloneShallow(src.dir, dst); err != nil {
		t.Skipf("a depth-limited clone could not be made on this machine (%v):\n%s", err, out)
	}

	ctx, _ := gitctx.Reader{Root: dst}.Read(context.Background())
	checkReasons(t, ctx)

	if !ctx.Shallow.Has(gitctx.ShallowDepth) {
		t.Errorf("the shallow sign is missing after `git clone --depth 1`; signs = %s", renderSigns(ctx.Shallow.Signs))
	}
	if ctx.Shallow.Incomplete != gitctx.FlagYes {
		t.Errorf("Shallow.Incomplete = %s in a depth-limited clone, want yes", ctx.Shallow.Incomplete)
	}
	if !ctx.HeadSHA.OK() || !ctx.Title.OK() {
		t.Errorf("HeadSHA = %s, Title = %s; `git log -1` works at depth one",
			renderValue(ctx.HeadSHA), renderValue(ctx.Title))
	}
	if ctx.BeforeSHA.State == gitctx.ValuePresent {
		t.Errorf("BeforeSHA = %s in a clone of depth 1", renderValue(ctx.BeforeSHA))
	}
	if strings.Contains(ctx.BeforeSHA.Text, zeroes) {
		t.Errorf("BeforeSHA reads %q: a depth limit is not the forty zeroes of SPEC §11.4", ctx.BeforeSHA.Text)
	}
}

func cloneShallow(src, dst string) (string, error) {
	url := "file://" + filepath.ToSlash(src)
	if !strings.HasPrefix(filepath.ToSlash(src), "/") {
		url = "file:///" + filepath.ToSlash(src)
	}
	cmd := exec.Command("git", "clone", "--depth", "1", url, dst)
	nothing := filepath.Join(filepath.Dir(dst), "no-such-gitconfig")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCLISeparatesARefusalFromAFailureToStart(t *testing.T) {
	t.Parallel()

	skipWithoutGit(t)

	r := newRepo(t)

	var status *gitctx.StatusError
	if _, err := (gitctx.CLI{}).Run(context.Background(), r.dir, "rev-parse", "--verify", "--quiet", "HEAD"); !errors.As(err, &status) {
		t.Fatalf("`rev-parse --verify --quiet HEAD` in a repository without commits gave %v, want a StatusError", err)
	}
	if status.Code != 1 {
		t.Errorf("exit code %d, want 1: the reading reads 1 as \"there is no commit yet\" and anything else as a failure", status.Code)
	}
	if len(status.Args) == 0 || status.Args[0] != "rev-parse" {
		t.Errorf("StatusError.Args = %v, want the argument vector git was given", status.Args)
	}
	if !strings.Contains(status.Error(), "exit status 1") {
		t.Errorf("StatusError.Error() = %q, want it to name the status", status.Error())
	}

	_, err := gitctx.CLI{Binary: filepath.Join(r.dir, "no-such-git-binary")}.Run(context.Background(), r.dir, "rev-parse", "--git-dir")
	if err == nil {
		t.Fatal("running a git that does not exist succeeded")
	}
	if errors.As(err, &status) {
		t.Errorf("a git that never ran gave a StatusError (%v); nothing about the repository follows from it", err)
	}
}
