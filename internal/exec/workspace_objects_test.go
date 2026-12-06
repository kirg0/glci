package exec

import (
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestFileURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		path    string
		want    string
		windows bool
	}{
		{"absolute posix path", "/zzz/repo", "file:///zzz/repo", false},
		{"space", "/zzz/my repo", "file:///zzz/my%20repo", false},
		{"URL metacharacters", "/zzz/a#b?c%d", "file:///zzz/a%23b%3Fc%25d", false},
		{"drive letter", `D:\zzz\repo`, "file://D:/zzz/repo", true},
		{"drive letter with a space", `D:\zzz\my repo`, "file://D:/zzz/my%20repo", true},
		{"drive letter with an apostrophe and brackets", `D:\zzz\it's v[1]`, "file://D:/zzz/it%27s%20v%5B1%5D", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.windows && runtime.GOOS != "windows" {
				t.Skipf("GOOS %s: a drive letter is a path form of Windows only", runtime.GOOS)
			}
			if got := fileURL(tc.path); got != tc.want {
				t.Errorf("fileURL(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestSourceIsAFileURLAtEveryDepth(t *testing.T) {
	t.Parallel()

	for _, depth := range []int{0, 1, 50} {
		w := Workspace{Repo: "/zzz/repo", Depth: depth}
		if got, want := w.source(), "file:///zzz/repo"; got != want {
			t.Errorf("source() at depth %d = %q, want %q: a plain path makes git hardlink the object store of the repository", depth, got, want)
		}
	}
}

func listFiles(t *testing.T, dir string) []fs.FileInfo {
	t.Helper()

	var out []fs.FileInfo
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, info)

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}

	return out
}

func sharedFiles(t *testing.T, a, b string) int {
	t.Helper()

	left, right := listFiles(t, a), listFiles(t, b)
	if len(left) == 0 || len(right) == 0 {
		t.Fatalf("no files under %s (%d) or %s (%d): the comparison proves nothing", a, len(left), b, len(right))
	}
	shared := 0
	for _, l := range left {
		for _, r := range right {
			if os.SameFile(l, r) {
				shared++
			}
		}
	}

	return shared
}

func hasLooseAndPacked(t *testing.T, objects string) (loose, packed bool) {
	t.Helper()

	err := filepath.WalkDir(objects, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, rerr := filepath.Rel(objects, path)
		if rerr != nil {
			return rerr
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		switch {
		case len(parts) == 2 && len(parts[0]) == 2:
			loose = true
		case len(parts) == 2 && parts[0] == "pack" && strings.HasSuffix(parts[1], ".pack"):
			packed = true
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", objects, err)
	}

	return loose, packed
}

func requireLooseAndPacked(t *testing.T, objects string) {
	t.Helper()

	loose, packed := hasLooseAndPacked(t, objects)
	if !loose || !packed {
		t.Fatalf("%s holds loose = %t, packed = %t, want both: the fixture must expose both kinds of object files", objects, loose, packed)
	}
}

func TestPrepareCloneDoesNotShareObjectFilesWithTheSource(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 3)
	git(t, repo, "gc", "-q")
	commitFile(t, repo, "loose.txt")
	srcObjects := filepath.Join(repo, ".git", "objects")
	requireLooseAndPacked(t, srcObjects)

	control := filepath.Join(testfs.TempDir(t), "control")
	git(t, repo, "clone", "-q", "--local", repo, control)
	if sharedFiles(t, filepath.Join(control, ".git", "objects"), srcObjects) == 0 {
		t.Skip("control: a local clone by path shares no object file here, so the filesystem has no hard links and the check below proves nothing")
	}

	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Depth: 0}
	dir := prepare(t, w)
	if n := sharedFiles(t, filepath.Join(dir, ".git", "objects"), srcObjects); n != 0 {
		t.Errorf("%d files under %s/.git/objects are the same files as under the source: a job that rewrites its objects would corrupt the repository", n, dir)
	}
}

func TestPrepareCloneOriginIsAFileURL(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)

	for _, depth := range []int{0, 1} {
		w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Depth: depth}
		dir := prepare(t, w)

		origin := git(t, dir, "config", "--get", "remote.origin.url")
		if !strings.HasPrefix(origin, "file://") {
			t.Errorf("depth %d: origin = %q, want a file:// URL", depth, origin)
		}
		if _, err := url.Parse(origin); err != nil {
			t.Errorf("depth %d: origin %q does not parse: %v", depth, origin, err)
		}
		if want := fileURL(repo); origin != want {
			t.Errorf("depth %d: origin = %q, want %q", depth, origin, want)
		}
	}
}

func TestPrepareSubmodulesDoNotShareObjectFilesWithTheSource(t *testing.T) {
	isolateGit(t)
	f := newSubmoduleFixture(t)
	sub := filepath.Join(f.repo, "A")
	git(t, sub, "gc", "-q")
	commitFile(t, sub, "loose.txt")
	srcObjects := filepath.Join(f.repo, ".git", "modules", "A", "objects")
	requireLooseAndPacked(t, srcObjects)

	control := filepath.Join(testfs.TempDir(t), "control")
	git(t, sub, "clone", "-q", "--local", sub, control)
	if sharedFiles(t, filepath.Join(control, ".git", "objects"), srcObjects) == 0 {
		t.Skip("control: a local clone by path shares no object file here, so the filesystem has no hard links and the check below proves nothing")
	}

	w := Workspace{Repo: f.repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone, Submodules: SubmoduleNormal}
	dir := prepare(t, w)

	jobObjects := filepath.Join(dir, ".git", "modules", "A", "objects")
	if _, err := os.Stat(jobObjects); err != nil {
		t.Fatalf("control: no submodule object store at %s: %v", jobObjects, err)
	}
	if !exists(filepath.Join(dir, "A", "a1.txt")) {
		t.Fatalf("control: the submodule was not checked out in %s", dir)
	}
	if n := sharedFiles(t, jobObjects, srcObjects); n != 0 {
		t.Errorf("%d files under %s are the same files as under the source submodule: a job that rewrites its objects would corrupt the repository", n, jobObjects)
	}
}
