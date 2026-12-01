package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/testfs"
)

type statedGit struct {
	err  error
	dir  string
	args []string
}

func (g *statedGit) Run(_ context.Context, dir string, args ...string) (string, error) {
	g.dir = dir
	g.args = append([]string(nil), args...)

	return "", g.err
}

func TestGitTrackerMapsTheAnswersOfLsFiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		err     error
		want    config.TrackState
		wantErr bool
	}{
		{name: "success is tracked", err: nil, want: config.TrackTracked},
		{name: "status 1 is untracked", err: &gitctx.StatusError{Code: 1}, want: config.TrackUntracked},
		{name: "a wrapped status 1 is untracked", err: fmt.Errorf("asking git: %w", &gitctx.StatusError{Code: 1}), want: config.TrackUntracked},
		{name: "status 128 is unknown", err: &gitctx.StatusError{Code: 128, Stderr: "fatal: not a git repository"}, want: config.TrackUnknown, wantErr: true},
		{name: "status 2 is unknown", err: &gitctx.StatusError{Code: 2}, want: config.TrackUnknown, wantErr: true},
		{name: "a git that did not run is unknown", err: errors.New("git: executable file not found"), want: config.TrackUnknown, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			git := &statedGit{err: tt.err}
			state, err := gitTracker{git: git, ctx: context.Background()}.Tracked("the-root", filepath.Join(".glci", "local.yml"))

			if state != tt.want {
				t.Errorf("Tracked = %s, want %s", state, tt.want)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("Tracked error = %v, want an error: %t", err, tt.wantErr)
			}
			if git.dir != "the-root" {
				t.Errorf("git ran in %q, want the root it was given", git.dir)
			}
			if diff := cmp.Diff([]string{"ls-files", "--error-unmatch", "--", ".glci/local.yml"}, git.args); diff != "" {
				t.Errorf("argument vector (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGitTrackerOverTheRealGit(t *testing.T) {
	t.Parallel()

	t.Run("missing_binary_is_unknown", func(t *testing.T) {
		t.Parallel()

		tracker := gitTracker{git: gitctx.CLI{Binary: "glci-no-such-git-binary"}, ctx: context.Background()}
		state, err := tracker.Tracked(testfs.TempDir(t), ".glci/local.yml")

		if state != config.TrackUnknown {
			t.Errorf("Tracked = %s, want %s when the binary does not exist", state, config.TrackUnknown)
		}
		if err == nil {
			t.Error("Tracked returned no error; the reason the status is unknown is what the warning quotes")
		}
	})

	t.Run("tracked_untracked_and_a_path_that_reads_like_a_command", func(t *testing.T) {
		t.Parallel()
		skipWithoutRealGit(t)

		root := testfs.TempDir(t)
		for _, rel := range []string{".glci/local.yml", ".glci/config.yml"} {
			path := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatalf("creating %s: %v", rel, err)
			}
			if err := os.WriteFile(path, []byte("default_branch: main\n"), 0o600); err != nil {
				t.Fatalf("writing %s: %v", rel, err)
			}
		}
		runGit(t, root, "init", "--initial-branch=main")
		runGit(t, root, "add", "-f", "--", ".glci/local.yml")

		tracker := gitTracker{git: gitctx.CLI{}, ctx: context.Background()}
		for _, tc := range []struct {
			path string
			want config.TrackState
		}{
			{".glci/local.yml", config.TrackTracked},
			{filepath.Join(".glci", "local.yml"), config.TrackTracked},
			{".glci/config.yml", config.TrackUntracked},
			{".glci/local.yml && echo pwned", config.TrackUntracked},
		} {
			state, err := tracker.Tracked(root, tc.path)
			if state != tc.want || err != nil {
				t.Errorf("Tracked(root, %q) = %s, %v, want %s and no error", tc.path, state, err, tc.want)
			}
		}
	})

	t.Run("outside_a_repository_is_unknown", func(t *testing.T) {
		t.Parallel()
		skipWithoutRealGit(t)

		state, err := gitTracker{git: gitctx.CLI{}, ctx: context.Background()}.Tracked(testfs.TempDir(t), ".glci/local.yml")
		if state != config.TrackUnknown {
			t.Errorf("Tracked(non-repository) = %s, want %s: not being in a repository is a reason for a degraded read, not for a refusal",
				state, config.TrackUnknown)
		}
		if err == nil {
			t.Error("Tracked(non-repository) returned no error; the warning has to be able to say why")
		}
	})
}

func skipWithoutRealGit(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}
}
