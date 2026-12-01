package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
)

type fakeUntracked struct {
	dirs []string
	out  string
}

func (f *fakeUntracked) Run(_ context.Context, dir string, args ...string) (string, error) {
	f.dirs = append(f.dirs, dir)

	return f.out, nil
}

func TestRunJobSharedArtifactsLeaveTheStateDirOut(t *testing.T) {
	t.Parallel()

	git := &fakeUntracked{out: ".glci/artifacts/3/build.tar\x00.glci/logs/3/build.log\x00out/x.txt\x00"}
	declared := &model.Artifacts{Paths: []string{"**"}, Untracked: true}
	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Artifacts = declared },
		rc: func(rc *jobRunContext) {
			if rc.mode != exec.WorkspaceShared {
				t.Fatalf("workspace mode = %q, want shared", rc.mode)
			}
			rc.git = git
			writeWorkspaceFile(t, rc.repo, "out/x.txt")
			writeWorkspaceFile(t, rc.repo, ".glci/artifacts/3/build.tar")
			writeWorkspaceFile(t, rc.repo, ".glci/logs/3/build.log")
		},
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	if len(git.dirs) != 1 || git.dirs[0] != got.rc.repo {
		t.Errorf("git ls-files ran in %q, want once in the shared workspace %q", git.dirs, got.rc.repo)
	}

	archive := filepath.Join(got.rc.repo, ".glci", "artifacts", "4", "build.tar")
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("no archive at %s: %v", archive, err)
	}
	names := archiveNames(t, archive)
	for _, n := range names {
		if n == ".glci" || strings.HasPrefix(n, ".glci/") {
			t.Errorf("archive member %q is glci state: the archive packs the state directory (members %q)", n, names)
		}
	}
	if !slices.Contains(names, "out/x.txt") {
		t.Errorf("archive members = %q, want out/x.txt among them", names)
	}
	if !slices.Equal(declared.Exclude, nil) {
		t.Errorf("job model exclude = %q after the run, want it untouched", declared.Exclude)
	}
}
