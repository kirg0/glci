package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
)

func emptyWorkspace(rj *model.ResolvedJob) { rj.Env = zzzVars("GIT_STRATEGY", "empty") }

func TestRunJobWarnsWhenItSetsTheOldWorkspaceAside(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("GOOS windows: directory mode bits do not stop RemoveAll; the Linux CI job makes this test obligatory")
	}
	if os.Geteuid() == 0 {
		t.Skip("euid 0: root ignores directory mode bits, RemoveAll cannot be made to fail")
	}

	locked := func(t *testing.T, lock bool) func(*jobRunContext) {
		return func(rc *jobRunContext) {
			rc.mode = exec.WorkspaceIsolated
			if !lock {
				return
			}
			dir := filepath.Join(rc.buildsRoot, "4", exec.JobDirName("build"), "locked")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "f"), []byte("zzz"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = filepath.WalkDir(rc.buildsRoot, func(path string, d fs.DirEntry, err error) error {
					if d != nil && d.IsDir() {
						_ = os.Chmod(path, 0o755)
					}
					return nil
				})
			})
		}
	}

	control := runFake(t, jobSetup{rj: emptyWorkspace, rc: locked(t, false)})
	if control.err != nil {
		t.Fatalf("control: err = %v", control.err)
	}
	for _, w := range control.warns {
		if strings.Contains(w, "moved it aside to") {
			t.Fatalf("control: warning without an unremovable directory: %q", w)
		}
	}

	got := runFake(t, jobSetup{rj: emptyWorkspace, rc: locked(t, true)})
	if got.err != nil {
		t.Fatalf("err = %v", got.err)
	}
	found := 0
	for _, w := range got.warns {
		if !strings.Contains(w, "could not remove the old workspace: ") || !strings.Contains(w, "; moved it aside to ") {
			continue
		}
		found++
		to := w[strings.Index(w, "; moved it aside to ")+len("; moved it aside to "):]
		if !filepath.IsAbs(to) || !strings.Contains(filepath.Base(to), ".aside-") {
			t.Errorf("warning %q does not end with an absolute .aside- path", w)
		}
		if _, err := os.Lstat(filepath.Join(to, "locked", "f")); err != nil {
			t.Errorf("the old tree is not under %s: %v", to, err)
		}
	}
	if found != 1 {
		t.Errorf("%d warnings about the set-aside workspace, want 1: %q", found, got.warns)
	}
}
