package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/transfer"
)

type sizedFile struct {
	rel  string
	size int
}

func writeSized(t *testing.T, root string, files ...sizedFile) {
	t.Helper()

	for _, f := range files {
		full := filepath.Join(root, filepath.FromSlash(f.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", f.rel, err)
		}
		if err := os.WriteFile(full, make([]byte, f.size), 0o666); err != nil {
			t.Fatalf("writing %s: %v", f.rel, err)
		}
	}
}

type askedGit struct {
	out       string
	err       error
	dirs      []string
	askedArgs [][]string
}

func (g *askedGit) Run(_ context.Context, dir string, args ...string) (string, error) {
	g.dirs = append(g.dirs, dir)
	g.askedArgs = append(g.askedArgs, args)

	return g.out, g.err
}

func summed(t *testing.T, root string, names []string) int64 {
	t.Helper()

	var total int64
	for _, n := range names {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(n)))
		if err != nil {
			t.Fatalf("stat %s: %v", n, err)
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
	}

	return total
}

func TestArtifactsSizeIsTheSizeOfWhatTheArchiveHolds(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeSized(t, root,
		sizedFile{"out/a.bin", 1000},
		sizedFile{"out/b.bin", 2000},
		sizedFile{"out/skip.bin", 4000},
		sizedFile{"out/sub/c.bin", 8},
		sizedFile{".glci/cache/blob", 5000},
		sizedFile{"outside-of-paths.bin", 77},
	)
	a := &model.Artifacts{Paths: []string{"out", ".glci/cache/blob"}, Exclude: []string{"out/skip.bin"}}

	got, err := artifactsSizeWith(nil)(context.Background(), root, a)
	if err != nil {
		t.Fatalf("size: %v", err)
	}
	const want = 1000 + 2000 + 8
	if got != want {
		t.Errorf("size = %d, want %d: files of paths, minus exclude, minus .glci, directories counting nothing", got, want)
	}

	mirror := *a
	mirror.Exclude = append([]string{".glci/**"}, a.Exclude...)
	collected, err := transfer.CollectArtifacts(root, &mirror, nil)
	if err != nil {
		t.Fatalf("CollectArtifacts: %v", err)
	}
	if byArchive := summed(t, root, collected.Names); got != byArchive {
		t.Errorf("size = %d, the files the archive collector takes weigh %d", got, byArchive)
	}

	bare, err := transfer.CollectArtifacts(root, a, nil)
	if err != nil {
		t.Fatalf("CollectArtifacts: %v", err)
	}
	if control := summed(t, root, bare.Names); control != want+5000 {
		t.Errorf("without the .glci exclusion the collector weighs %d, want %d: the fixture must hold .glci bytes for the test to prove the exclusion", control, want+5000)
	}

	if a.Exclude[0] != "out/skip.bin" || len(a.Exclude) != 1 {
		t.Errorf("the caller's Exclude became %v; the measurement must not write through the job's own slice", a.Exclude)
	}
}

func TestArtifactsSizeOfAPatternThatMatchesNothingIsZero(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeSized(t, root, sizedFile{"present.bin", 10})

	got, err := artifactsSizeWith(nil)(context.Background(), root, &model.Artifacts{Paths: []string{"absent/**"}})
	if err != nil || got != 0 {
		t.Errorf("size = %d, err = %v, want 0 and no error: a job whose files are not there yet has nothing to count", got, err)
	}
}

func TestArtifactsSizeSkipsASymlinkLeavingTheProject(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	root := filepath.Join(base, "project")
	outside := filepath.Join(base, "outside")
	writeSized(t, root, sizedFile{"out/a.bin", 100})
	writeSized(t, outside, sizedFile{"secret.bin", 9999})
	if err := os.Symlink(filepath.Join(outside, "secret.bin"), filepath.Join(root, "out", "link.bin")); err != nil {
		t.Skipf("os.Symlink failed: %v; needs Developer Mode on Windows and is obligatory in the Linux CI job", err)
	}

	got, err := artifactsSizeWith(nil)(context.Background(), root, &model.Artifacts{Paths: []string{"out"}})
	if err != nil {
		t.Fatalf("size: %v", err)
	}
	if got != 100 {
		t.Errorf("size = %d, want 100: the symlink out of the project is not archived and must weigh nothing", got)
	}
}

func TestArtifactsSizeAsksGitForUntrackedFiles(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeSized(t, root,
		sizedFile{"u/x.bin", 100},
		sizedFile{"u/y.bin", 200},
		sizedFile{".glci/state.bin", 700},
	)
	git := &askedGit{out: "u/x.bin\x00u/y.bin\x00.glci/state.bin\x00"}

	got, err := artifactsSizeWith(git)(context.Background(), root, &model.Artifacts{Untracked: true})
	if err != nil {
		t.Fatalf("size: %v", err)
	}
	if got != 300 {
		t.Errorf("size = %d, want 300: the listed files, minus the .glci directory", got)
	}
	if diff := cmp.Diff([][]string{{"ls-files", "-o", "-z"}}, git.askedArgs); diff != "" {
		t.Errorf("git questions (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{root}, git.dirs); diff != "" {
		t.Errorf("git directories (-want +got):\n%s", diff)
	}

	untouched := &askedGit{out: "u/x.bin\x00"}
	if _, err := artifactsSizeWith(untouched)(context.Background(), root, &model.Artifacts{Paths: []string{"u"}}); err != nil {
		t.Fatalf("size: %v", err)
	}
	if len(untouched.askedArgs) != 0 {
		t.Errorf("git was asked %v for artifacts without untracked", untouched.askedArgs)
	}
}

func TestArtifactsSizeReportsAGitFailure(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	boom := errors.New("fatal: not a git repository")

	_, err := artifactsSizeWith(&askedGit{err: boom})(context.Background(), root, &model.Artifacts{Untracked: true})
	if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "untracked: ") {
		t.Errorf("error = %v, want the git error wrapped under \"untracked: \"", err)
	}

	_, err = artifactsSizeWith(nil)(context.Background(), root, &model.Artifacts{Untracked: true})
	if err == nil {
		t.Error("untracked without a git runner returned no error; a silent zero would pass an oversize job")
	}
}

func TestArtifactsSizeOverTheRealGit(t *testing.T) {
	t.Parallel()

	skipWithoutRealGit(t)
	root := testfs.TempDir(t)
	cmd := exec.Command("git", "init", "--initial-branch=main")
	cmd.Dir = root
	nothing := filepath.Join(root, "no-such-gitconfig")
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	writeSized(t, root,
		sizedFile{"u/x.bin", 100},
		sizedFile{"u/y.bin", 200},
		sizedFile{".glci/state.bin", 700},
	)

	got, err := artifactsSizeWith(gitctx.CLI{})(context.Background(), root, &model.Artifacts{Untracked: true})
	if err != nil {
		t.Fatalf("size: %v", err)
	}
	if got != 300 {
		t.Errorf("size = %d, want 300", got)
	}
}
