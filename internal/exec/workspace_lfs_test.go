package exec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

const lfsAttributes = "*.bin filter=lfs diff=lfs merge=lfs -text\n"

func lfsSource(t *testing.T, attributes string) string {
	t.Helper()

	repo, _ := newSource(t, "src", 1)
	if attributes != "" {
		if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte(attributes), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "data.bin"), []byte("zzz pointer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "tracked data")

	return repo
}

func TestLFSPointersLeft(t *testing.T) {
	tests := []struct {
		name       string
		attributes string
		strategy   GitStrategy
		offline    bool
		want       bool
		why        string
	}{
		{"offline clone over an lfs attribute", lfsAttributes, GitClone, true, true, "docs/adr/0372 D5: a tracked file with filter=lfs stays a pointer"},
		{"offline fetch over an lfs attribute", lfsAttributes, GitFetch, true, true, "docs/adr/0372 D5: clone and fetch both check out"},
		{"offline clone without attributes", "", GitClone, true, false, "control: no attribute, no pointer"},
		{"offline clone, attribute of another filter", "*.bin filter=zzz\n", GitClone, true, false, "only filter=lfs counts"},
		{"offline clone, attribute matching no file", "*.zzz filter=lfs\n", GitClone, true, false, "an attribute on a name nothing tracked has"},
		{"online clone over an lfs attribute", lfsAttributes, GitClone, false, false, "control: the smudge ran online, nothing is left"},
		{"offline none over an lfs attribute", lfsAttributes, GitNone, true, false, "no checkout happened under none"},
		{"offline empty over an lfs attribute", lfsAttributes, GitEmpty, true, false, "no checkout happened under empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateGit(t)
			repo := lfsSource(t, tt.attributes)
			w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: tt.strategy, Offline: tt.offline}
			dir := prepare(t, w)

			if got := w.LFSPointersLeft(context.Background(), dir); got != tt.want {
				t.Errorf("LFSPointersLeft = %v, want %v (%s)", got, tt.want, tt.why)
			}
		})
	}
}

func TestLFSPointersLeftIsFalseWhenGitCannotAnswer(t *testing.T) {
	isolateGit(t)
	w := Workspace{Strategy: GitClone, Offline: true}

	if w.LFSPointersLeft(context.Background(), filepath.Join(testfs.TempDir(t), "not-a-repository")) {
		t.Error("LFSPointersLeft = true over a directory that is no repository, want false: an error of git is no evidence")
	}
}

func lfsProbe(t *testing.T) (log string) {
	t.Helper()

	base := testfs.TempDir(t)
	log = filepath.Join(base, "smudge.log")
	script := filepath.Join(base, "probe.sh")
	body := "printf '%s\\n' \"${GIT_LFS_SKIP_SMUDGE-unset}\" >> '" + filepath.ToSlash(log) + "'\ncat\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(base, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[filter \"probe\"]\n\tsmudge = sh '"+filepath.ToSlash(script)+"'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)

	return log
}

func smudged(t *testing.T, log string) []string {
	t.Helper()

	raw, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}

	return strings.Fields(string(raw))
}

func resetLog(t *testing.T, log string) {
	t.Helper()

	if err := os.WriteFile(log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitProbed(t *testing.T, repo string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.bin filter=probe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "data.bin"), []byte("zzz payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "probed data")
}

func TestOfflineWritesTheWorkingTreeWithTheLFSSmudgeSkipped(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, dir string, log string)
		min   int
		why   string
	}{
		{
			name: "checkout of the workspace",
			min:  1,
			why:  "git checkout writes data.bin through the filter",
		},
		{
			name: "submodule update --checkout",
			min:  1,
			why:  "the submodule writes data.bin through the filter",
		},
		{
			name: "reset --hard in a submodule",
			setup: func(t *testing.T, dir, log string) {
				t.Helper()

				if err := os.WriteFile(filepath.Join(dir, "A", "data.bin"), []byte("zzz edited\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				resetLog(t, log)
			},
			min: 1,
			why: "reset --hard rewrites the edited file of the submodule through the filter",
		},
	}
	for _, tt := range tests {
		for _, offline := range []bool{true, false} {
			name := tt.name + "/online"
			want := "unset"
			if offline {
				name, want = tt.name+"/offline", "1"
			}
			t.Run(name, func(t *testing.T) {
				isolateGit(t)
				log := lfsProbe(t)
				var repo string
				strategy, submodules := GitClone, SubmoduleNone
				if tt.name == "checkout of the workspace" {
					repo, _ = newSource(t, "src", 1)
					commitProbed(t, repo)
				} else {
					f := newSubmoduleFixture(t)
					repo = f.repo
					commitProbed(t, filepath.Join(repo, "A"))
					git(t, repo, "add", "A")
					git(t, repo, "commit", "-q", "-m", "bump A")
					submodules = SubmoduleNormal
				}
				if tt.setup != nil {
					strategy = GitFetch
				}
				w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: strategy, Submodules: submodules, Offline: offline}
				resetLog(t, log)
				dir := prepare(t, w)
				if tt.setup != nil {
					tt.setup(t, dir, log)
					prepare(t, w)
				}

				got := smudged(t, log)

				if len(got) < tt.min {
					t.Fatalf("the probe filter ran %d times, want at least %d: %s", len(got), tt.min, tt.why)
				}
				for i, v := range got {
					if v != want {
						t.Errorf("run %d of the filter saw GIT_LFS_SKIP_SMUDGE = %q, want %q (offline = %v): %s", i, v, want, offline, tt.why)
					}
				}
			})
		}
	}
}
