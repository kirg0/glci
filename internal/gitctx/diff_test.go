package gitctx_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/testfs"
)

func (r *repo) commitAll(message string) {
	r.t.Helper()

	r.git("add", "--all")
	r.git("-c", "commit.gpgsign=false", "commit", "-m", message)
}

func (r *repo) write(name, content string) {
	r.t.Helper()

	full := filepath.Join(r.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		r.t.Fatalf("writing %s: %v", name, err)
	}
}

func (r *repo) differ() gitctx.Differ {
	return gitctx.Differ{Root: r.dir, Git: gitctx.CLI{}, Ctx: context.Background()}
}

func changed(t *testing.T, d gitctx.Differ, base, head string) []string {
	t.Helper()

	baseSHA := d.Commit(base)
	headSHA := d.Commit(head)
	if !baseSHA.OK() || !headSHA.OK() {
		t.Fatalf("Commit(%q) = %s, Commit(%q) = %s; the fixture has both", base, renderValue(baseSHA), head, renderValue(headSHA))
	}
	paths, err := d.Changed(baseSHA.Text, headSHA.Text, false)
	if err != nil {
		t.Fatalf("Changed(%s, %s): %v", base, head, err)
	}
	return paths
}

func sorted(paths []string) []string {
	s := slices.Clone(paths)
	slices.Sort(s)
	return s
}

func TestRealChangedCountsCommitsOnly(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("base.txt", "base\n")
	r.write("tracked.txt", "v1\n")
	r.commitAll("base")
	base := r.git("rev-parse", "HEAD")

	r.write("committed.go", "package x\n")
	r.commitAll("change")

	r.write("tracked.txt", "v2, not committed\n")
	r.write("staged.go", "package y\n")
	r.git("add", "--", "staged.go")
	r.write("untracked.go", "package z\n")

	got := changed(t, r.differ(), base, "HEAD")
	if diff := cmp.Diff([]string{"committed.go"}, got); diff != "" {
		t.Errorf("Changed(base, HEAD) with a dirty work tree (-want +got):\n%s", diff)
	}
}

func TestRealChangedListsARenameUnderBothNames(t *testing.T) {
	t.Parallel()

	for _, setting := range []string{"", "true", "copies", "false"} {
		name := "diff.renames=" + setting
		if setting == "" {
			name = "diff.renames unset"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newRepo(t)
			r.write("old/a.go", "package a\n\nfunc A() {}\n")
			r.write("keep.txt", "keep\n")
			r.commitAll("base")
			base := r.git("rev-parse", "HEAD")

			if err := os.MkdirAll(filepath.Join(r.dir, "new"), 0o755); err != nil {
				t.Fatal(err)
			}
			r.git("mv", "old/a.go", "new/b.go")
			r.commitAll("rename")
			if setting != "" {
				r.git("config", "diff.renames", setting)
			}

			got := sorted(changed(t, r.differ(), base, "HEAD"))
			if diff := cmp.Diff([]string{"new/b.go", "old/a.go"}, got); diff != "" {
				t.Errorf("a rename under %s (-want +got):\n%s", name, diff)
			}
		})
	}
}

func TestRealChangedListsADeletionByItsOldPath(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("docs/gone.md", "bye\n")
	r.write("keep.txt", "keep\n")
	r.commitAll("base")
	base := r.git("rev-parse", "HEAD")

	r.git("rm", "--quiet", "--", "docs/gone.md")
	r.commitAll("delete")

	got := changed(t, r.differ(), base, "HEAD")
	if diff := cmp.Diff([]string{"docs/gone.md"}, got); diff != "" {
		t.Errorf("a deletion (-want +got):\n%s", diff)
	}
}

// Escaped: Cyrillic stays out of Go source, ADR-0007
var nonASCIIPath = "dir with space/" + string([]rune{0x0444, 0x0430, 0x0439, 0x043b}) + ".md"

func TestRealChangedKeepsNamesVerbatim(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("keep.txt", "keep\n")
	r.commitAll("base")
	base := r.git("rev-parse", "HEAD")

	r.write(nonASCIIPath, "x\n")
	r.commitAll("names")
	// Hostile on purpose: names must arrive verbatim even with quoting on
	r.git("config", "core.quotePath", "true")

	got := sorted(changed(t, r.differ(), base, "HEAD"))
	want := []string{nonASCIIPath}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("a name with a space and Cyrillic (-want +got):\n%s", diff)
	}
}

func divergedClone(t *testing.T) (r *repo, fork string) {
	t.Helper()

	r = newRepo(t)
	r.write("c1.txt", "1\n")
	r.commitAll("c1")
	r.write("c2.txt", "2\n")
	r.commitAll("c2")
	fork = r.git("rev-parse", "HEAD")
	r.write("c3.txt", "3\n")
	r.commitAll("c3")

	r.git("checkout", "--quiet", "-b", "feature", fork)
	r.write("f1.go", "package f\n")
	r.commitAll("f1")
	r.write("f2.go", "package f\n")
	r.commitAll("f2")
	return r, fork
}

func TestRealMergeBaseIsTheForkPoint(t *testing.T) {
	t.Parallel()

	r, fork := divergedClone(t)
	d := r.differ()

	mb := d.MergeBase("HEAD", "main")
	if mb.State != gitctx.ValuePresent || mb.Text != fork {
		t.Fatalf("MergeBase(HEAD, main) = %s, want present(%q)", renderValue(mb), fork)
	}
	got := sorted(changed(t, d, mb.Text, "HEAD"))
	if diff := cmp.Diff([]string{"f1.go", "f2.go"}, got); diff != "" {
		t.Errorf("changes since the merge base (-want +got):\n%s", diff)
	}
}

func TestRealMergeBaseOfUnrelatedHistoriesIsAbsent(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("a.txt", "a\n")
	r.commitAll("a")
	r.git("checkout", "--quiet", "--orphan", "other")
	r.write("b.txt", "b\n")
	r.commitAll("b")

	mb := r.differ().MergeBase("HEAD", "main")
	if mb.State != gitctx.ValueAbsent {
		t.Errorf("MergeBase of unrelated histories = %s, want absent", renderValue(mb))
	}
	if mb.Reason == "" {
		t.Errorf("an absent merge base carries no reason")
	}
}

func TestRealDepthOneCloneHasNeitherMergeBaseNorParent(t *testing.T) {
	t.Parallel()

	src, _ := divergedClone(t)
	dst := filepath.Join(testfs.TempDir(t), "shallow")
	if out, err := cloneAt(src.dir, dst, "--depth", "1", "--no-single-branch", "--branch", "feature"); err != nil {
		t.Skipf("a depth-limited clone could not be made on this machine (%v):\n%s", err, out)
	}
	d := gitctx.Differ{Root: dst, Git: gitctx.CLI{}, Ctx: context.Background()}

	if head := d.Commit("HEAD"); !head.OK() {
		t.Fatalf("Commit(HEAD) = %s at depth one; the head itself is there", renderValue(head))
	}
	if main := d.Commit("origin/main"); !main.OK() {
		t.Fatalf("Commit(origin/main) = %s; --no-single-branch fetched it", renderValue(main))
	}
	if mb := d.MergeBase("HEAD", "origin/main"); mb.State != gitctx.ValueAbsent {
		t.Errorf("MergeBase(HEAD, origin/main) at depth one = %s, want absent", renderValue(mb))
	}
	if parent := d.Commit("HEAD~1"); parent.State != gitctx.ValueAbsent {
		t.Errorf("Commit(HEAD~1) at depth one = %s, want absent", renderValue(parent))
	}
}

func TestRealCommitOfAnUnknownRefIsAbsent(t *testing.T) {
	t.Parallel()

	r, fork := divergedClone(t)
	d := r.differ()

	for ref, want := range map[string]gitctx.ValueState{
		"no-such-branch": gitctx.ValueAbsent,
		"main":           gitctx.ValuePresent,
		fork:             gitctx.ValuePresent,
		"HEAD~1":         gitctx.ValuePresent,
		"HEAD^{tree}":    gitctx.ValueAbsent,
	} {
		if got := d.Commit(ref); got.State != want {
			t.Errorf("Commit(%q) = %s, want %s", ref, renderValue(got), want)
		}
	}
}

func cloneAt(src, dst string, opts ...string) (string, error) {
	url := "file://" + filepath.ToSlash(src)
	if !strings.HasPrefix(filepath.ToSlash(src), "/") {
		url = "file:///" + filepath.ToSlash(src)
	}
	args := append([]string{"clone", "--quiet"}, opts...)
	args = append(args, url, dst)
	cmd := exec.Command("git", args...)
	nothing := filepath.Join(filepath.Dir(dst), "no-such-gitconfig")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCommitNeverPassesAnOptionToGit(t *testing.T) {
	t.Parallel()

	for _, ref := range []string{"--output=/tmp/x", "-h", "--upload-pack=touch pwned", ""} {
		git := &fakeGit{t: t, answers: map[string]answer{}}
		got := gitctx.Differ{Root: ".", Git: git, Ctx: context.Background()}.Commit(ref)
		if got.State != gitctx.ValueAbsent {
			t.Errorf("Commit(%q) = %s, want absent", ref, renderValue(got))
		}
		if n := git.calls(); n != 0 {
			t.Errorf("Commit(%q) started %d git processes (%v), want 0", ref, n, git.questions())
		}
	}
}

func TestDifferToldGitNotRunningFromNoAnswer(t *testing.T) {
	t.Parallel()

	git := &fakeGit{t: t, answers: map[string]answer{
		"rev-parse --verify --quiet main^{commit}": broken(),
		"merge-base HEAD main":                     broken(),
	}}
	d := gitctx.Differ{Root: ".", Git: git, Ctx: context.Background()}

	if got := d.Commit("main"); got.State != gitctx.ValueUnknown {
		t.Errorf("Commit(main) with git not starting = %s, want unknown", renderValue(got))
	}
	if got := d.MergeBase("HEAD", "main"); got.State != gitctx.ValueUnknown {
		t.Errorf("MergeBase(HEAD, main) with git not starting = %s, want unknown", renderValue(got))
	}

	gitDiff := &fakeGit{t: t, answers: map[string]answer{
		"diff --name-only -z --no-renames a b": broken(),
	}}
	if paths, err := (gitctx.Differ{Root: ".", Git: gitDiff, Ctx: context.Background()}).Changed("a", "b", false); err == nil {
		t.Errorf("Changed with git not starting = %q, nil; want an error", paths)
	}
}

func changedWithRenames(t *testing.T, d gitctx.Differ, base, head string, renames bool) []string {
	t.Helper()

	baseSHA := d.Commit(base)
	headSHA := d.Commit(head)
	if !baseSHA.OK() || !headSHA.OK() {
		t.Fatalf("Commit(%q) = %s, Commit(%q) = %s; the fixture has both", base, renderValue(baseSHA), head, renderValue(headSHA))
	}
	paths, err := d.Changed(baseSHA.Text, headSHA.Text, renames)
	if err != nil {
		t.Fatalf("Changed(%s, %s, %v): %v", base, head, renames, err)
	}

	return sorted(paths)
}

func TestRealChangedRenameFlagDecidesWhetherTheOldNameIsListed(t *testing.T) {
	t.Parallel()

	const body = "line1\nline2\nline3\nline4\nline5\nline6\n"
	cases := []struct {
		name    string
		edit    string
		renames bool
		want    []string
	}{
		{name: "pure rename without the flag", renames: false, want: []string{"new.txt", "old.txt"}},
		{name: "pure rename with the flag", renames: true, want: []string{"new.txt"}},
		{name: "rename with an edit without the flag", edit: "line3 edited\n", renames: false, want: []string{"new.txt", "old.txt"}},
		{name: "rename with an edit with the flag", edit: "line3 edited\n", renames: true, want: []string{"new.txt"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newRepo(t)
			r.write("old.txt", body)
			r.write("keep.txt", "keep\n")
			r.commitAll("base")
			base := r.git("rev-parse", "HEAD")

			r.git("mv", "old.txt", "new.txt")
			if tc.edit != "" {
				r.write("new.txt", strings.Replace(body, "line3\n", tc.edit, 1))
			}
			r.commitAll("rename")

			got := changedWithRenames(t, r.differ(), base, "HEAD", tc.renames)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("%s (-want +got):\n%s", tc.name, diff)
			}
		})
	}
}

func TestRealChangedRenameFlagKeepsAddAndModifyApart(t *testing.T) {
	t.Parallel()

	for _, renames := range []bool{false, true} {
		r := newRepo(t)
		r.write("edit.txt", "line1\nline2\nline3\nline4\nline5\nline6\n")
		r.write("keep.txt", "keep\n")
		r.commitAll("base")
		base := r.git("rev-parse", "HEAD")

		r.write("edit.txt", "line1\nline2\nline3 edited\nline4\nline5\nline6\n")
		r.write("added.txt", "something unrelated\n")
		r.commitAll("edit and add")

		got := changedWithRenames(t, r.differ(), base, "HEAD", renames)
		if diff := cmp.Diff([]string{"added.txt", "edit.txt"}, got); diff != "" {
			t.Errorf("an edit and an addition with renames=%v (-want +got):\n%s", renames, diff)
		}
	}
}

func TestRealChangedIgnoresTheRenameLimitOfTheConfiguration(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	bodies := map[string]string{
		"one": "alpha\nbeta\ngamma\ndelta\nepsilon\nzeta\n",
		"two": "1111\n2222\n3333\n4444\n5555\n6666\n",
	}
	for name, body := range bodies {
		r.write(name+"-old.txt", body)
	}
	r.commitAll("base")
	base := r.git("rev-parse", "HEAD")
	for name, body := range bodies {
		r.git("mv", name+"-old.txt", name+"-new.txt")
		r.write(name+"-new.txt", body+"edited\n")
	}
	r.commitAll("rename")
	r.git("config", "diff.renameLimit", "1")

	if raw := r.git("diff", "--name-only", "--find-renames", base, "HEAD"); !strings.Contains(raw, "-old.txt") {
		t.Fatalf("git finds both renames under diff.renameLimit=1, so the case proves nothing:\n%s", raw)
	}
	got := sorted(changedWithRenames(t, r.differ(), base, "HEAD", true))
	if diff := cmp.Diff([]string{"one-new.txt", "two-new.txt"}, got); diff != "" {
		t.Errorf("two inexact renames under diff.renameLimit=1 (-want +got):\n%s", diff)
	}
}

func TestDifferChangedAsksGitForTheModeOfTheFlag(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		renames bool
		ask     string
	}{
		{renames: false, ask: "diff --name-only -z --no-renames a b"},
		{renames: true, ask: "diff --name-only -z --find-renames -l1000 a b"},
	} {
		git := &fakeGit{t: t, answers: map[string]answer{tc.ask: {out: "x\x00"}}}
		got, err := (gitctx.Differ{Root: ".", Git: git, Ctx: context.Background()}).Changed("a", "b", tc.renames)
		if err != nil {
			t.Fatalf("Changed(a, b, %v): %v", tc.renames, err)
		}
		if diff := cmp.Diff([]string{"x"}, got); diff != "" {
			t.Errorf("Changed(a, b, %v) (-want +got):\n%s", tc.renames, diff)
		}
		if diff := cmp.Diff([]string{tc.ask}, git.questions()); diff != "" {
			t.Errorf("the questions asked with renames=%v (-want +got):\n%s", tc.renames, diff)
		}
	}
}
