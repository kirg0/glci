package exec

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func foreign(fs.FileInfo) bool { return false }

func TestPrepareFetchClonesAnewWhenTheDirBelongsToAnotherOwner(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	w := Workspace{Repo: repo, BuildsRoot: filepath.Join(testfs.TempDir(t), "builds"), Pipeline: 1, Source: SourceHead, Job: "build", Strategy: GitFetch}

	dir := prepare(t, w)
	writeMarker(t, dir, "untracked.marker")

	control := prepare(t, w)
	if !exists(filepath.Join(control, "untracked.marker")) {
		t.Fatalf("control: marker lost without a foreign owner, the fixture proves nothing")
	}

	w.owned = foreign
	got := prepare(t, w)
	if got != dir {
		t.Errorf("Prepare = %q, want %q", got, dir)
	}
	if exists(filepath.Join(dir, "untracked.marker")) {
		t.Errorf("marker kept: a directory of another owner was reused instead of cloned anew")
	}
	if !exists(filepath.Join(dir, ".git")) {
		t.Errorf("no .git in %s after the fresh clone", dir)
	}
}

func TestPrepareFetchSkipsEarlierPipelineDirsOfAnotherOwner(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	root := filepath.Join(testfs.TempDir(t), "builds")
	base := Workspace{Repo: repo, BuildsRoot: root, Source: SourceHead, Job: "build", Strategy: GitClone}

	dirs := map[int]string{}
	for _, p := range []int{9, 10} {
		w := base
		w.Pipeline = p
		dirs[p] = prepare(t, w)
		writeMarker(t, dirs[p], "from-"+strconv.Itoa(p))
	}
	info10, err := os.Lstat(dirs[10])
	if err != nil {
		t.Fatal(err)
	}
	not10 := func(fi fs.FileInfo) bool { return !os.SameFile(fi, info10) }

	tests := []struct {
		name  string
		owned func(fs.FileInfo) bool
		moved int
		why   string
	}{
		{"newest is foreign", not10, 9, "the search goes on to the next older pipeline"},
		{"all are foreign", foreign, 0, "nothing to take over: a fresh clone"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fetch := base
			fetch.Pipeline = 11
			fetch.Strategy = GitFetch
			fetch.owned = tc.owned
			builds, err := os.OpenRoot(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = builds.Close() })

			rel, ok, err := fetch.previousRun(builds)
			if err != nil {
				t.Fatalf("previousRun: %v", err)
			}
			wantOK := tc.moved != 0
			if ok != wantOK {
				t.Fatalf("previousRun ok = %t, want %t (%s)", ok, wantOK, tc.why)
			}
			if wantOK {
				if want := filepath.Join(strconv.Itoa(tc.moved), JobDirName("build")); rel != want {
					t.Errorf("previousRun = %q, want %q (%s)", rel, want, tc.why)
				}
			}
		})
	}

	control := base
	control.Pipeline = 11
	builds, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = builds.Close() })
	rel, ok, err := control.previousRun(builds)
	if err != nil || !ok || rel != filepath.Join("10", JobDirName("build")) {
		t.Errorf("control previousRun = (%q, %t, %v), want pipeline 10: without a foreign owner the newest wins", rel, ok, err)
	}
}

func TestPrepareFetchTakesOverTheOlderPipelineWhenTheNewestIsForeign(t *testing.T) {
	isolateGit(t)
	repo, _ := newSource(t, "src", 2)
	root := filepath.Join(testfs.TempDir(t), "builds")
	base := Workspace{Repo: repo, BuildsRoot: root, Source: SourceHead, Job: "build", Strategy: GitClone}

	dirs := map[int]string{}
	for _, p := range []int{9, 10} {
		w := base
		w.Pipeline = p
		dirs[p] = prepare(t, w)
		writeMarker(t, dirs[p], "from-"+strconv.Itoa(p))
	}
	info10, err := os.Lstat(dirs[10])
	if err != nil {
		t.Fatal(err)
	}

	w := base
	w.Pipeline = 11
	w.Strategy = GitFetch
	w.owned = func(fi fs.FileInfo) bool { return !os.SameFile(fi, info10) }
	dir := prepare(t, w)

	if !exists(filepath.Join(dir, "from-9")) {
		t.Errorf("marker of pipeline 9 missing in %s: the older directory was not taken over", dir)
	}
	if exists(filepath.Join(dir, "from-10")) {
		t.Errorf("marker of pipeline 10 in %s: a foreign directory was taken over", dir)
	}
	if !exists(filepath.Join(dirs[10], "from-10")) {
		t.Errorf("pipeline 10 directory was touched")
	}
	if exists(dirs[9]) {
		t.Errorf("pipeline 9 directory still exists after being moved")
	}
}

func TestPrepareRestrictsTheBuildsRoot(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("GOOS windows: POSIX modes do not apply")
	}
	tests := []struct {
		name string
		pre  bool
		mode os.FileMode
	}{
		{"fresh root", false, 0},
		{"existing 0755 root", true, 0o755},
		{"existing 0777 root", true, 0o777},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := filepath.Join(testfs.TempDir(t), "builds")
			if tc.pre {
				if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(root, tc.mode); err != nil {
					t.Fatal(err)
				}
				if info, err := os.Stat(root); err != nil || info.Mode().Perm() != tc.mode {
					t.Fatalf("control: root mode = (%v, %v), want %v before Prepare", info, err, tc.mode)
				}
			}
			w := Workspace{Repo: filepath.Join(testfs.TempDir(t), "unused"), BuildsRoot: root, Pipeline: 3, Source: SourceHead, Job: "build", Strategy: GitNone}

			prepare(t, w)
			info, err := os.Stat(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o700 {
				t.Errorf("builds root mode = %04o, want 0700: other host users must not reach the claimed files", got)
			}
		})
	}
}
