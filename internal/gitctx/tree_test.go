package gitctx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
)

func files(t *testing.T, d gitctx.Differ, rev string, topLevel bool) []string {
	t.Helper()

	got, err := d.Files(rev, topLevel)
	if err != nil {
		t.Fatalf("Files(%q, %v): %v", rev, topLevel, err)
	}
	return got
}

func checkGitOrder(t *testing.T, what string, list []string) {
	t.Helper()

	if !slices.IsSorted(list) {
		t.Errorf("%s is not in git's bytewise order: %q", what, list)
	}
}

func TestRealFilesListsBlobsInGitOrder(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	nonASCII := string([]rune{0x0444}) + ".txt"
	for _, name := range []string{"a-b", "a.b", "a/x", "a0", "B.txt", "README.md", "src/deep/c.go", "src/a.go", nonASCII} {
		r.write(name, name+"\n")
	}
	r.commitAll("tree")
	d := r.differ()

	wantTop := []string{"B.txt", "README.md", "a-b", "a.b", "a0", nonASCII}
	wantAll := []string{"B.txt", "README.md", "a-b", "a.b", "a/x", "a0", "src/a.go", "src/deep/c.go", nonASCII}

	top := files(t, d, "HEAD", true)
	if diff := cmp.Diff(wantTop, top); diff != "" {
		t.Errorf("Files(HEAD, top level) (-want +got):\n%s", diff)
	}
	all := files(t, d, "HEAD", false)
	if diff := cmp.Diff(wantAll, all); diff != "" {
		t.Errorf("Files(HEAD, full) (-want +got):\n%s", diff)
	}
	checkGitOrder(t, "the top-level list", top)
	checkGitOrder(t, "the full list", all)
}

func TestRealFilesReadsTheCommitNotTheWorkTree(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("kept.txt", "kept\n")
	r.write("sub/kept.go", "package sub\n")
	r.write("gone.txt", "gone\n")
	r.commitAll("base")

	r.write("untracked.txt", "u\n")
	r.write("sub/untracked.go", "package sub\n")
	r.write("staged.txt", "s\n")
	r.git("add", "--", "staged.txt")
	if err := os.Remove(filepath.Join(r.dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	d := r.differ()

	if diff := cmp.Diff([]string{"gone.txt", "kept.txt"}, files(t, d, "HEAD", true)); diff != "" {
		t.Errorf("Files(HEAD, top level) with a dirty work tree (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"gone.txt", "kept.txt", "sub/kept.go"}, files(t, d, "HEAD", false)); diff != "" {
		t.Errorf("Files(HEAD, full) with a dirty work tree (-want +got):\n%s", diff)
	}
}

func TestRealFilesReadsTheRevItIsGiven(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("first.txt", "1\n")
	r.commitAll("first")
	first := r.git("rev-parse", "HEAD")
	r.write("second/b.txt", "2\n")
	r.commitAll("second")

	d := r.differ()
	if diff := cmp.Diff([]string{"first.txt"}, files(t, d, first, false)); diff != "" {
		t.Errorf("Files(first commit, full) (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"first.txt", "second/b.txt"}, files(t, d, "HEAD", false)); diff != "" {
		t.Errorf("Files(HEAD, full) (-want +got):\n%s", diff)
	}
}

func TestRealFilesFromASubdirectoryListsTheWholeTree(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("README.md", "r\n")
	r.write("sub/a.go", "package sub\n")
	r.write("sub/deep/b.go", "package deep\n")
	r.commitAll("tree")

	d := gitctx.Differ{Root: filepath.Join(r.dir, "sub"), Git: gitctx.CLI{}, Ctx: context.Background()}
	if diff := cmp.Diff([]string{"README.md"}, files(t, d, "HEAD", true)); diff != "" {
		t.Errorf("Files(HEAD, top level) from sub/ (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"README.md", "sub/a.go", "sub/deep/b.go"}, files(t, d, "HEAD", false)); diff != "" {
		t.Errorf("Files(HEAD, full) from sub/ (-want +got):\n%s", diff)
	}
}

func TestRealFilesKeepsNamesVerbatim(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("keep.txt", "keep\n")
	r.write(nonASCIIPath, "x\n")
	r.commitAll("base")

	blob := r.git("rev-parse", "HEAD:keep.txt")
	// Through the index: tab and newline are illegal in Windows file names
	odd := []string{"new\nline.txt", "dir/tab\there.txt", "quote\"d.txt"}
	for _, name := range odd {
		r.git("-c", "core.protectNTFS=false", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+name)
	}
	r.git("-c", "commit.gpgsign=false", "-c", "core.protectNTFS=false", "commit", "-m", "odd names")
	// Hostile on purpose: names must arrive verbatim even with quoting on
	r.git("config", "core.quotePath", "true")

	d := r.differ()
	all := files(t, d, "HEAD", false)
	want := append([]string{nonASCIIPath, "keep.txt"}, odd...)
	if diff := cmp.Diff(sorted(want), sorted(all)); diff != "" {
		t.Errorf("Files(HEAD, full) with odd names (-want +got):\n%s", diff)
	}
	checkGitOrder(t, "the full list", all)

	top := files(t, d, "HEAD", true)
	if diff := cmp.Diff([]string{"keep.txt", "new\nline.txt", "quote\"d.txt"}, sorted(top)); diff != "" {
		t.Errorf("Files(HEAD, top level) with odd names (-want +got):\n%s", diff)
	}
}

func TestRealFilesListsASymlinkAsABlob(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("src/a.go", "package src\n")
	r.write("target.txt", "t\n")
	if err := os.Symlink("target.txt", filepath.Join(r.dir, "link.txt")); err != nil {
		t.Skipf("os.Symlink: %v; this machine cannot create symlinks (Developer Mode off?) - the case is obligatory in the Linux CI job", err)
	}
	if err := os.Symlink("src", filepath.Join(r.dir, "linkdir")); err != nil {
		t.Skipf("os.Symlink to a directory: %v; the case is obligatory in the Linux CI job", err)
	}
	r.git("-c", "core.symlinks=true", "add", "--all")
	r.git("-c", "commit.gpgsign=false", "-c", "core.symlinks=true", "commit", "-m", "links")
	for _, name := range []string{"link.txt", "linkdir"} {
		if mode := r.git("ls-tree", "HEAD", "--", name); !strings.HasPrefix(mode, "120000 blob ") {
			t.Fatalf("the fixture did not commit %s as a symlink: ls-tree says %q", name, mode)
		}
	}

	d := r.differ()
	if diff := cmp.Diff([]string{"link.txt", "linkdir", "target.txt"}, files(t, d, "HEAD", true)); diff != "" {
		t.Errorf("Files(HEAD, top level) with symlinks (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"link.txt", "linkdir", "src/a.go", "target.txt"}, files(t, d, "HEAD", false)); diff != "" {
		t.Errorf("Files(HEAD, full) with symlinks (-want +got):\n%s", diff)
	}
}

func TestRealFilesOfAnUnknownRevIsAnError(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("a.txt", "a\n")
	r.commitAll("a")

	for _, topLevel := range []bool{true, false} {
		if got, err := r.differ().Files("no-such-rev", topLevel); err == nil {
			t.Errorf("Files(no-such-rev, %v) = %q, nil; want an error", topLevel, got)
		}
	}
}

func TestRealFilesOfARevThatIsNoCommitIsAnError(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("dir/b.txt", "b\n")
	r.commitAll("b")

	for _, rev := range []string{"HEAD:dir", "HEAD:dir/b.txt"} {
		for _, topLevel := range []bool{true, false} {
			if got, err := r.differ().Files(rev, topLevel); err == nil {
				t.Errorf("Files(%s, %v) = %q, nil; want an error", rev, topLevel, got)
			}
		}
	}
}

type countingRunner struct {
	err error

	mu   sync.Mutex
	runs [][]string
}

func (c *countingRunner) Run(_ context.Context, _ string, args ...string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.runs = append(c.runs, slices.Clone(args))
	return "", c.err
}

func (c *countingRunner) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.runs)
}

func TestFilesNeverPassesAnOptionToGit(t *testing.T) {
	t.Parallel()

	for _, rev := range []string{"", "-r", "--output=/tmp/x", "--upload-pack=touch pwned"} {
		for _, topLevel := range []bool{true, false} {
			git := &countingRunner{}
			got, err := gitctx.Differ{Root: ".", Git: git, Ctx: context.Background()}.Files(rev, topLevel)
			if err == nil {
				t.Errorf("Files(%q, %v) = %q, nil; want an error", rev, topLevel, got)
			}
			if n := git.calls(); n != 0 {
				t.Errorf("Files(%q, %v) started %d git processes (%q), want 0", rev, topLevel, n, git.runs)
			}
		}
	}
}

func TestFilesToldGitNotRunningFromAnEmptyTree(t *testing.T) {
	t.Parallel()

	cause := errors.New("exec: \"git\": executable file not found in %PATH%")
	for _, topLevel := range []bool{true, false} {
		git := &countingRunner{err: cause}
		got, err := gitctx.Differ{Root: ".", Git: git, Ctx: context.Background()}.Files("HEAD", topLevel)
		if err == nil {
			t.Errorf("Files(HEAD, %v) with git not starting = %q, nil; want an error", topLevel, got)
		}
		if got != nil {
			t.Errorf("Files(HEAD, %v) with git not starting returned a list %q next to the error", topLevel, got)
		}
		if n := git.calls(); n != 1 {
			t.Errorf("Files(HEAD, %v) started %d git processes, want 1", topLevel, n)
		}
	}
}

func TestRealFilesListsSymlinkEntriesNotGitlinks(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.write("a", "a\n")
	r.write("docs/a.md", "doc\n")
	r.write("pointer.tmp", "a")
	r.git("add", "--", "a", "docs/a.md")
	pointer := r.git("hash-object", "-w", "pointer.tmp")
	const gitlink = "1111111111111111111111111111111111111111"
	r.git("update-index", "--add", "--cacheinfo", "120000,"+pointer+",link")
	r.git("update-index", "--add", "--cacheinfo", "120000,"+pointer+",dir_link")
	r.git("update-index", "--add", "--cacheinfo", "160000,"+gitlink+",sub")
	r.git("-c", "commit.gpgsign=false", "commit", "-m", "tree")

	listing := r.git("ls-tree", "HEAD")
	for _, want := range []string{"120000 blob " + pointer + "\tlink", "160000 commit " + gitlink + "\tsub"} {
		if !strings.Contains(listing, want) {
			t.Fatalf("the fixture does not hold the entry %q; ls-tree says:\n%s", want, listing)
		}
	}

	d := r.differ()
	if diff := cmp.Diff([]string{"a", "dir_link", "link"}, files(t, d, "HEAD", true)); diff != "" {
		t.Errorf("Files(HEAD, top level) with a symlink entry and a gitlink (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"a", "dir_link", "docs/a.md", "link"}, files(t, d, "HEAD", false)); diff != "" {
		t.Errorf("Files(HEAD, full) with a symlink entry and a gitlink (-want +got):\n%s", diff)
	}
}
