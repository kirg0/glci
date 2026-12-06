package exec

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

type asideCall struct {
	to    string
	cause error
}

func requireUnremovableDirs(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("GOOS windows: directory mode bits do not stop RemoveAll; the Linux CI job makes these tests obligatory")
	}
	if os.Geteuid() == 0 {
		t.Skip("euid 0: root ignores directory mode bits, RemoveAll cannot be made to fail")
	}
}

func unlockOnCleanup(t *testing.T, root string) {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
}

func lockInside(t *testing.T, jobDir string) {
	t.Helper()
	locked := filepath.Join(jobDir, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("zzz-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(locked, "f")); err == nil {
		t.Fatalf("control: a file inside a 0555 directory was removed, the fixture proves nothing")
	}
}

func asides(t *testing.T, w Workspace) []string {
	t.Helper()
	dir, err := w.Dir()
	if err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(filepath.Dir(dir), JobDirName(w.Job)+".aside-*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestPrepareSetsAsideAnUnremovableJobDir(t *testing.T) {
	requireUnremovableDirs(t)

	tests := []struct {
		name     string
		strategy GitStrategy
		pipeline int
		setup    func(t *testing.T, w Workspace) (kept string)
	}{
		{
			name:     "clone",
			strategy: GitClone,
			pipeline: 1,
			setup: func(t *testing.T, w Workspace) string {
				dir := prepare(t, w)
				lockInside(t, dir)
				return "locked/f"
			},
		},
		{
			name:     "fetch",
			strategy: GitFetch,
			pipeline: 2,
			setup: func(t *testing.T, w Workspace) string {
				earlier := w
				earlier.Pipeline = 1
				earlier.Strategy = GitClone
				prepare(t, earlier)
				dir, err := w.Dir()
				if err != nil {
					t.Fatal(err)
				}
				lockInside(t, dir)
				return "locked/f"
			},
		},
		{
			name:     "empty",
			strategy: GitEmpty,
			pipeline: 1,
			setup: func(t *testing.T, w Workspace) string {
				dir := prepare(t, w)
				lockInside(t, dir)
				return "locked/f"
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isolateGit(t)
			repo, _ := newSource(t, "src", 2)
			root := filepath.Join(testfs.TempDir(t), "builds")
			unlockOnCleanup(t, root)

			var calls []asideCall
			w := Workspace{
				Repo: repo, BuildsRoot: root, Pipeline: tc.pipeline, Source: SourceHead, Job: "build", Strategy: tc.strategy,
				SetAside: func(to string, cause error) { calls = append(calls, asideCall{to, cause}) },
			}
			if tc.strategy == GitEmpty {
				w.Repo = ""
			}
			old := tc.setup(t, w)
			if len(calls) != 0 {
				t.Fatalf("control: SetAside called %d times before the unremovable directory exists", len(calls))
			}

			dir := prepare(t, w)

			if len(calls) != 1 {
				t.Fatalf("SetAside called %d times, want 1: %+v", len(calls), calls)
			}
			found := asides(t, w)
			if len(found) != 1 || found[0] != calls[0].to {
				t.Fatalf("directories %v beside the job directory, hook got %q; want exactly the hook path", found, calls[0].to)
			}
			if !filepath.IsAbs(calls[0].to) || filepath.Dir(calls[0].to) != filepath.Dir(dir) {
				t.Errorf("hook path %q is not an absolute path beside %q", calls[0].to, dir)
			}
			if !strings.HasPrefix(filepath.Base(calls[0].to), JobDirName("build")+".aside-") {
				t.Errorf("hook path base %q lacks the %q prefix", filepath.Base(calls[0].to), JobDirName("build")+".aside-")
			}
			if !errors.Is(calls[0].cause, fs.ErrPermission) {
				t.Errorf("hook cause = %v, want fs.ErrPermission", calls[0].cause)
			}
			if !exists(filepath.Join(calls[0].to, filepath.FromSlash(old))) {
				t.Errorf("the old tree is not under %s: %s is gone", calls[0].to, old)
			}
			if exists(filepath.Join(dir, "locked")) {
				t.Errorf("the fresh job directory %s holds the old tree", dir)
			}
			if tc.strategy != GitEmpty && !exists(filepath.Join(dir, ".git")) {
				t.Errorf("no .git in the fresh job directory %s", dir)
			}
		})
	}
}

func TestPrepareFetchIgnoresASetAsideDirectory(t *testing.T) {
	requireUnremovableDirs(t)
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	root := filepath.Join(testfs.TempDir(t), "builds")
	unlockOnCleanup(t, root)
	base := Workspace{Repo: repo, BuildsRoot: root, Source: SourceHead, Job: "build", Strategy: GitClone, Pipeline: 1}

	dir := prepare(t, base)
	writeMarker(t, dir, "zzz-old.marker")
	lockInside(t, dir)
	prepare(t, base)
	if len(asides(t, base)) != 1 {
		t.Fatalf("control: want 1 set-aside directory, got %v", asides(t, base))
	}
	writeMarker(t, dir, "zzz-fresh.marker")

	next := base
	next.Pipeline = 2
	next.Strategy = GitFetch
	got := prepare(t, next)
	if !exists(filepath.Join(got, "zzz-fresh.marker")) {
		t.Errorf("the fresh directory of pipeline 1 was not taken over")
	}
	if exists(filepath.Join(got, "zzz-old.marker")) || exists(filepath.Join(got, "locked")) {
		t.Errorf("the next fetch took over the set-aside tree")
	}
}

func TestPrepareFailsWhenTheSetAsideRenameFails(t *testing.T) {
	requireUnremovableDirs(t)
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	root := filepath.Join(testfs.TempDir(t), "builds")
	unlockOnCleanup(t, root)

	called := 0
	w := Workspace{
		Repo: repo, BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone,
		SetAside: func(string, error) { called++ },
	}
	dir := prepare(t, w)
	lockInside(t, dir)
	if err := os.Chmod(filepath.Dir(dir), 0o555); err != nil {
		t.Fatal(err)
	}

	_, err := w.Prepare(context.Background())
	if err == nil {
		t.Fatal("Prepare succeeded with a job directory it can neither remove nor move")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("error = %v, want fs.ErrPermission", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "RemoveAll ") {
		t.Errorf("error lacks the removal cause: %s", msg)
	}
	if !strings.Contains(msg, ".aside-") {
		t.Errorf("error lacks the rename cause (the .aside- target): %s", msg)
	}
	if called != 0 {
		t.Errorf("SetAside called %d times though nothing was set aside", called)
	}
	if got := asides(t, w); len(got) != 0 {
		t.Errorf("set-aside directories %v exist after a failed rename", got)
	}
}

func TestPrepareWithoutSetAsideHookStaysSilent(t *testing.T) {
	requireUnremovableDirs(t)
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	root := filepath.Join(testfs.TempDir(t), "builds")
	unlockOnCleanup(t, root)
	w := Workspace{Repo: repo, BuildsRoot: root, Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitClone}

	lockInside(t, prepare(t, w))

	dir := prepare(t, w)
	if len(asides(t, w)) != 1 {
		t.Errorf("set-aside directories %v, want 1", asides(t, w))
	}
	if exists(filepath.Join(dir, "locked")) || !exists(filepath.Join(dir, ".git")) {
		t.Errorf("the job directory %s is not a fresh clone", dir)
	}
}
