package cli_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const (
	cleanConfig = "version: 1\r\n# zzz keep\r\n"
	cleanStore  = "\xEF\xBB\xBF\x00\x01zzz-store\r\n\xff"
	cleanSerial = "zzz-serial\r\n7"
	cleanLocal  = "default_branch: main\r\n"
)

var cleanUntouchable = []string{".glci/config.yml", ".glci/secrets.enc", ".glci/secrets.serial", ".glci/local.yml"}

func cleanFixture() map[string]string {
	return map[string]string{
		".glci/config.yml":          cleanConfig,
		".glci/secrets.enc":         cleanStore,
		".glci/secrets.serial":      cleanSerial,
		".glci/local.yml":           cleanLocal,
		".glci/notes.txt":           "zzz unknown file\n",
		".glci/extra/keep.txt":      "zzz unknown directory\n",
		".glci/state.lock":          "",
		".glci/state.json":          "{\"version\":1}\n",
		".glci/builds/job1/a.txt":   "a",
		".glci/builds/job1/sub/b":   "b",
		".glci/artifacts/x.zip":     "zip",
		".glci/cache/k/v":           "v",
		".glci/logs/job.log":        "log",
		".glci/includes/h/file.yml": "include",
		"src/main.go":               "package main\n",
	}
}

func cleanWritten(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(src), 0o666); err != nil {
			t.Fatalf("writing %s: %v", rel, err)
		}
	}
}

func cleanSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()

	got := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			got[rel] = "link:" + target
		case d.IsDir():
		default:
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			got[rel] = "file:" + string(b)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}

	return got
}

func cleanWithout(files map[string]string, gone []string) map[string]string {
	out := map[string]string{}
	for rel, src := range files {
		removed := false
		for _, prefix := range gone {
			if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
				removed = true
			}
		}
		if !removed {
			out[rel] = "file:" + src
		}
	}

	return out
}

type cleanRemoved struct {
	Path string
	Kind string
}

func cleanRemovals(t *testing.T, root, stdout string) []cleanRemoved {
	t.Helper()

	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", root, err)
	}
	var found []cleanRemoved
	for _, line := range strings.Split(stdout, "\n") {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var env struct {
			Event string `json:"event"`
			Data  struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if env.Event != "path_removed" {
			continue
		}
		p := env.Data.Path
		if filepath.IsAbs(p) {
			for _, base := range []string{root, resolved} {
				if rel, err := filepath.Rel(base, p); err == nil && !strings.HasPrefix(rel, "..") {
					p = rel

					break
				}
			}
		}
		found = append(found, cleanRemoved{Path: filepath.ToSlash(p), Kind: env.Data.Kind})
	}
	slices.SortFunc(found, func(a, b cleanRemoved) int { return strings.Compare(a.Path, b.Path) })

	return found
}

func TestCleanKeepsWhatIsNotOnItsListByteForByte(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		all    bool
		gone   []string
		events []cleanRemoved
	}{
		{
			name: "without --all",
			why:  "SPEC §4.1: clean removes caches, artifacts, workspaces, logs and state.json; includes/ is for --all",
			gone: []string{".glci/builds", ".glci/artifacts", ".glci/cache", ".glci/logs", ".glci/state.json"},
			events: []cleanRemoved{
				{".glci/artifacts", "dir"}, {".glci/builds", "dir"}, {".glci/cache", "dir"}, {".glci/logs", "dir"}, {".glci/state.json", "file"},
			},
		},
		{
			name: "with --all",
			why:  "SPEC §4.1: --all also cleans .glci/includes/ and still leaves the four files",
			all:  true,
			gone: []string{".glci/builds", ".glci/artifacts", ".glci/cache", ".glci/logs", ".glci/state.json", ".glci/includes"},
			events: []cleanRemoved{
				{".glci/artifacts", "dir"}, {".glci/builds", "dir"}, {".glci/cache", "dir"}, {".glci/includes", "dir"},
				{".glci/logs", "dir"}, {".glci/state.json", "file"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			t.Log("expectation from", tc.why)

			root := testfs.TempDir(t)
			files := cleanFixture()
			cleanWritten(t, root, files)
			before := cleanSnapshot(t, root)
			for _, name := range cleanUntouchable {
				if before[name] != "file:"+files[name] {
					t.Fatalf("the fixture does not hold %s as written", name)
				}
			}

			args := []string{"clean", "-C", root, "--output=json"}
			if tc.all {
				args = append(args, "--all")
			}
			got := runCLI(t, args)
			if got.code != 0 {
				t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			if diff := cmp.Diff(cleanWithout(files, tc.gone), cleanSnapshot(t, root)); diff != "" {
				t.Errorf("tree after clean (-want +got):\n%s", diff)
			}
			for _, rel := range tc.gone {
				if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
					t.Errorf("%s is still there after clean (Lstat error: %v)", rel, err)
				}
			}
			if diff := cmp.Diff(tc.events, cleanRemovals(t, root, got.stdout)); diff != "" {
				t.Errorf("path_removed events (-want +got):\n%s", diff)
			}

			again := runCLI(t, args)
			if again.code != 0 {
				t.Errorf("second run: exit code %d, want 0\nstderr: %s", again.code, again.stderr)
			}
			if extra := cleanRemovals(t, root, again.stdout); len(extra) != 0 {
				t.Errorf("second run reports removals of what is already gone: %v", extra)
			}
			if diff := cmp.Diff(cleanWithout(files, tc.gone), cleanSnapshot(t, root)); diff != "" {
				t.Errorf("tree after the second clean (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCleanPlainPrintsOneLinePerRemovedTarget(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	cleanWritten(t, root, cleanFixture())

	got := runCLI(t, []string{"clean", "-C", root, "--output=plain", "--all"})
	if got.code != 0 {
		t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	out := strings.ReplaceAll(got.stdout, "\\", "/")
	for _, target := range []string{".glci/builds", ".glci/artifacts", ".glci/cache", ".glci/logs", ".glci/state.json", ".glci/includes"} {
		n := 0
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, target) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d lines of stdout name %s, want 1:\n%s", n, target, got.stdout)
		}
	}
	for _, kept := range []string{"config.yml", "secrets.enc", "secrets.serial", "local.yml", "notes.txt", "state.lock"} {
		if strings.Contains(out, kept) {
			t.Errorf("stdout names %s, which clean leaves alone:\n%s", kept, got.stdout)
		}
	}
}

func TestCleanWithNothingToCleanIsCode0(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
	}{
		{name: "no .glci at all", files: map[string]string{"src/main.go": "package main\n"}},
		{name: "only the files clean never touches", files: map[string]string{
			".glci/config.yml": cleanConfig, ".glci/secrets.enc": cleanStore, ".glci/secrets.serial": cleanSerial, ".glci/local.yml": cleanLocal,
		}},
	}
	for _, tc := range tests {
		for _, all := range []bool{false, true} {
			name := tc.name
			if all {
				name += " with --all"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				root := testfs.TempDir(t)
				cleanWritten(t, root, tc.files)
				args := []string{"clean", "-C", root, "--output=json"}
				if all {
					args = append(args, "--all")
				}
				for run := 1; run <= 2; run++ {
					got := runCLI(t, args)
					if got.code != 0 {
						t.Fatalf("run %d: exit code %d, want 0\nstderr: %s", run, got.code, got.stderr)
					}
					if found := cleanRemovals(t, root, got.stdout); len(found) != 0 {
						t.Errorf("run %d: path_removed for a tree with nothing to remove: %v", run, found)
					}
				}
				for rel, src := range tc.files {
					got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
					if err != nil || string(got) != src {
						t.Errorf("%s changed (%v)", rel, err)
					}
				}
			})
		}
	}
}

// Not parallel: GLCI_CACHE_DIR is read from the process environment
func TestCleanFollowsGLCICacheDir(t *testing.T) {
	for _, all := range []bool{false, true} {
		name := "without --all"
		if all {
			name = "with --all"
		}
		t.Run(name, func(t *testing.T) {
			base := testfs.TempDir(t)
			root := filepath.Join(base, "repo")
			cache := filepath.Join(base, "cache-home")
			t.Setenv("GLCI_CACHE_DIR", cache)

			repoFiles := cleanFixture()
			elsewhere := map[string]string{
				"state.json":        "{\"version\":1}\n",
				"state.lock":        "",
				"includes/h/f.yml":  "include",
				"cache/decoy":       "the job cache does not move with GLCI_CACHE_DIR",
				"builds/decoy":      "not a target of the moved directory",
				"unrelated/file.md": "zzz",
			}
			cleanWritten(t, root, repoFiles)
			cleanWritten(t, cache, elsewhere)

			args := []string{"clean", "-C", root, "--output=json"}
			if all {
				args = append(args, "--all")
			}
			got := runCLI(t, args)
			if got.code != 0 {
				t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
			}

			goneRepo := []string{".glci/builds", ".glci/artifacts", ".glci/cache", ".glci/logs", ".glci/state.json"}
			goneCache := []string{"state.json"}
			if all {
				goneRepo = append(goneRepo, ".glci/includes")
				goneCache = append(goneCache, "includes")
			}
			if diff := cmp.Diff(cleanWithout(repoFiles, goneRepo), cleanSnapshot(t, root)); diff != "" {
				t.Errorf("repository after clean (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(cleanWithout(elsewhere, goneCache), cleanSnapshot(t, cache)); diff != "" {
				t.Errorf("GLCI_CACHE_DIR after clean (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCleanLeavesStateJSONWhenTheLockIsHeld(t *testing.T) {
	t.Parallel()

	files := cleanFixture()

	control := testfs.TempDir(t)
	cleanWritten(t, control, files)
	if got := runCLI(t, []string{"clean", "-C", control}); got.code != 0 {
		t.Fatalf("control without a holder: exit code %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if _, err := os.Lstat(filepath.Join(control, ".glci", "state.json")); !os.IsNotExist(err) {
		t.Fatalf("control: state.json survived a clean without a holder (%v)", err)
	}

	root := testfs.TempDir(t)
	cleanWritten(t, root, files)
	release := holdStateLock(t, filepath.Join(root, ".glci", "state.lock"))
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	got := runCLI(t, []string{"clean", "-C", root})
	release()
	released = true

	if got.code != 3 {
		t.Errorf("exit code %d with the lock held elsewhere, want 3\nstderr: %s", got.code, got.stderr)
	}
	if b, err := os.ReadFile(filepath.Join(root, ".glci", "state.json")); err != nil || string(b) != files[".glci/state.json"] {
		t.Errorf("state.json changed while another holder had the lock (%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".glci", "state.lock")); err != nil {
		t.Errorf("state.lock is gone: %v", err)
	}
	for _, rel := range cleanUntouchable {
		if b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err != nil || string(b) != files[rel] {
			t.Errorf("%s changed (%v)", rel, err)
		}
	}
}

func cleanSymlink(t *testing.T, target, link string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(link), 0o777); err != nil {
		t.Fatalf("creating the directory of the link: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("os.Symlink: %v; without Developer Mode on Windows the case runs in the Linux job of CI, where it is required", err)
	}
}

func cleanOutside(t *testing.T, base string) string {
	t.Helper()

	outside := filepath.Join(base, "outside")
	cleanWritten(t, outside, map[string]string{"victim.txt": "zzz outside the repository", "sub/deep.txt": "deep"})

	return outside
}

func TestCleanDoesNotFollowASymlinkOutOfTheRepository(t *testing.T) {
	t.Parallel()

	t.Run("a target directory that is a symlink out", func(t *testing.T) {
		t.Parallel()

		base := testfs.TempDir(t)
		root := filepath.Join(base, "repo")
		files := cleanFixture()
		delete(files, ".glci/cache/k/v")
		cleanWritten(t, root, files)
		outside := cleanOutside(t, base)
		cleanSymlink(t, outside, filepath.Join(root, ".glci", "cache"))
		outsideBefore := cleanSnapshot(t, outside)
		if len(outsideBefore) != 2 {
			t.Fatalf("the directory outside holds %d files, want the 2 of the fixture", len(outsideBefore))
		}

		got := runCLI(t, []string{"clean", "-C", root})
		if got.code != 3 {
			t.Errorf("exit code %d, want 3\nstderr: %s", got.code, got.stderr)
		}
		if diff := cmp.Diff(outsideBefore, cleanSnapshot(t, outside)); diff != "" {
			t.Errorf("the directory outside the repository changed (-before +after):\n%s", diff)
		}
		for _, rel := range []string{".glci/builds", ".glci/artifacts", ".glci/logs", ".glci/state.json"} {
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
				t.Errorf("%s survived: one refused target must not stop the others (%v)", rel, err)
			}
		}
		snap := cleanSnapshot(t, root)
		for _, rel := range append(slices.Clone(cleanUntouchable), ".glci/includes/h/file.yml", ".glci/notes.txt") {
			if snap[rel] != "file:"+files[rel] {
				t.Errorf("%s changed or is gone", rel)
			}
		}
	})

	t.Run(".glci itself is a symlink out", func(t *testing.T) {
		t.Parallel()

		base := testfs.TempDir(t)
		root := filepath.Join(base, "repo")
		if err := os.MkdirAll(root, 0o777); err != nil {
			t.Fatalf("creating the repository: %v", err)
		}
		outside := filepath.Join(base, "outside-glci")
		cleanWritten(t, outside, cleanFixture())
		cleanSymlink(t, outside, filepath.Join(root, ".glci"))
		before := cleanSnapshot(t, outside)
		if len(before) == 0 {
			t.Fatal("the directory outside holds nothing")
		}

		got := runCLI(t, []string{"clean", "-C", root, "--all"})
		if got.code != 3 {
			t.Errorf("exit code %d, want 3\nstderr: %s", got.code, got.stderr)
		}
		if diff := cmp.Diff(before, cleanSnapshot(t, outside)); diff != "" {
			t.Errorf("the directory .glci points at changed (-before +after):\n%s", diff)
		}
	})

	t.Run("links inside a target directory", func(t *testing.T) {
		t.Parallel()

		base := testfs.TempDir(t)
		root := filepath.Join(base, "repo")
		cleanWritten(t, root, cleanFixture())
		outside := cleanOutside(t, base)
		cleanSymlink(t, filepath.Join(outside, "victim.txt"), filepath.Join(root, ".glci", "builds", "file-link"))
		cleanSymlink(t, outside, filepath.Join(root, ".glci", "builds", "dir-link"))
		before := cleanSnapshot(t, outside)

		got := runCLI(t, []string{"clean", "-C", root})
		if got.code != 0 {
			t.Errorf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
		}
		if diff := cmp.Diff(before, cleanSnapshot(t, outside)); diff != "" {
			t.Errorf("the directory outside the repository changed (-before +after):\n%s", diff)
		}
		if _, err := os.Lstat(filepath.Join(root, ".glci", "builds")); !os.IsNotExist(err) {
			t.Errorf(".glci/builds survived (%v)", err)
		}
	})
}

func TestCleanRefusesTheFlagsItDoesNotHonourBeforeRemovingAnything(t *testing.T) {
	t.Parallel()

	tests := []struct {
		flag string
		args []string
	}{
		{flag: "--profile", args: []string{"--profile", "zzz"}},
		{flag: "--var", args: []string{"--var", "ZZZ=1"}},
		{flag: "--fail-on", args: []string{"--fail-on", "block"}},
		{flag: "--skip-checks", args: []string{"--skip-checks", "zzz.nope"}},
		{flag: "--junit", args: []string{"--junit", "r.xml"}},
		{flag: "--pull", args: []string{"--pull", "always"}},
	}
	for _, tc := range tests {
		t.Run(tc.flag, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			cleanWritten(t, root, cleanFixture())
			before := cleanSnapshot(t, root)

			got := runCLI(t, append([]string{"clean", "-C", root}, tc.args...))
			if got.code != 3 {
				t.Errorf("exit code %d, want 3\nstderr: %s", got.code, got.stderr)
			}
			if !strings.Contains(got.stderr, tc.flag) {
				t.Errorf("stderr does not name %s: %q", tc.flag, got.stderr)
			}
			if diff := cmp.Diff(before, cleanSnapshot(t, root)); diff != "" {
				t.Errorf("a refused command line removed something (-before +after):\n%s", diff)
			}
		})
	}
}

func TestCleanRefusalLeavesAnExistingJSONFileUntouched(t *testing.T) {
	t.Parallel()

	const previous = "zzz-previous-output\nkept byte for byte\n"
	root := testfs.TempDir(t)
	cleanWritten(t, root, cleanFixture())
	file := filepath.Join(testfs.TempDir(t), "s.json")
	if err := os.WriteFile(file, []byte(previous), 0o666); err != nil {
		t.Fatalf("writing the previous stream: %v", err)
	}
	before := cleanSnapshot(t, root)

	control := runCLI(t, []string{"clean", "-C", testfs.TempDir(t), "--json", file})
	if control.code != 0 {
		t.Fatalf("control run: exit code %d, want 0\nstderr: %s", control.code, control.stderr)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) == previous {
		t.Fatalf("control run did not rewrite the stream file (%v); the refusal below proves nothing", err)
	}
	if err := os.WriteFile(file, []byte(previous), 0o666); err != nil {
		t.Fatalf("restoring the previous stream: %v", err)
	}

	got := runCLI(t, []string{"clean", "-C", root, "--json", file, "--profile", "zzz"})
	if got.code != 3 {
		t.Errorf("exit code %d, want 3\nstderr: %s", got.code, got.stderr)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != previous {
		t.Errorf("a refused command line rewrote the stream file (%v): %q", err, b)
	}
	if diff := cmp.Diff(before, cleanSnapshot(t, root)); diff != "" {
		t.Errorf("a refused command line removed something (-before +after):\n%s", diff)
	}
}

func TestCleanWritesItsStreamToTheJSONFile(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	cleanWritten(t, root, cleanFixture())
	file := filepath.Join(testfs.TempDir(t), "s.json")

	got := runCLI(t, []string{"clean", "-C", root, "--json", file})
	if got.code != 0 {
		t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("reading the stream file: %v", err)
	}
	want := []cleanRemoved{{".glci/artifacts", "dir"}, {".glci/builds", "dir"}, {".glci/cache", "dir"}, {".glci/logs", "dir"}, {".glci/state.json", "file"}}
	if diff := cmp.Diff(want, cleanRemovals(t, root, string(src))); diff != "" {
		t.Errorf("path_removed events of the file (-want +got):\n%s", diff)
	}
}

func cleanMatrixFixtures() map[string][]matrixRun {
	command := func(words ...string) func(dir string) []string {
		return func(dir string) []string { return append(slices.Clone(words), "-C", dir) }
	}

	return map[string][]matrixRun{
		"clean": {
			{name: "a project with nothing to clean", code: 0, argv: command("clean")},
			{name: "a project with caches and --all", code: 0, setup: func(t *testing.T, dir string) {
				t.Helper()
				cleanWritten(t, dir, cleanFixture())
			}, argv: command("clean", "--all")},
			{name: "a flag clean does not honour", code: 3, argv: command("clean", "--pull", "always")},
		},
	}
}

func TestCleanUnremovableBuildsIsCode3WithOneError(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skipf("GOOS %s: the hint is Linux-only; the Linux CI job makes this test obligatory", runtime.GOOS)
	}
	if os.Geteuid() == 0 {
		t.Skip("euid 0: root ignores directory mode bits, the removal cannot be made to fail")
	}

	root := testfs.TempDir(t)
	files := cleanFixture()
	cleanWritten(t, root, files)
	locked := filepath.Join(root, ".glci", "builds", "job1", "locked")
	cleanWritten(t, filepath.Join(root, ".glci", "builds", "job1"), map[string]string{"locked/f": "zzz"})
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatalf("locking %s: %v", locked, err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if err := os.Remove(filepath.Join(locked, "f")); err == nil {
		t.Fatalf("control: a file inside the 0555 directory was removed, the fixture proves nothing")
	}

	stream := filepath.Join(testfs.TempDir(t), "s.json")
	got := runCLI(t, []string{"clean", "-C", root, "--json", stream})

	if got.code != 3 {
		t.Errorf("exit code %d, want 3\nstderr: %s", got.code, got.stderr)
	}
	src, err := os.ReadFile(stream)
	if err != nil {
		t.Fatalf("reading the stream file: %v", err)
	}
	var messages []string
	errors := -1
	for _, line := range strings.Split(string(src), "\n") {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var env struct {
			Event string `json:"event"`
			Data  struct {
				Message  string         `json:"message"`
				Counters map[string]int `json:"counters"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		switch env.Event {
		case "error":
			messages = append(messages, env.Data.Message)
		case "pipeline_finished":
			if n, ok := env.Data.Counters["errors"]; ok {
				errors = n
			}
		}
	}
	if errors != 1 {
		t.Errorf("pipeline_finished counters errors = %d, want 1\nstdout: %s", errors, got.stdout)
	}
	if len(messages) != 1 {
		t.Fatalf("%d error events, want 1: %q", len(messages), messages)
	}
	if !strings.Contains(messages[0], "; files there belong to another user, as a job container leaves them when glci run is killed: remove the directory as root, for example: sudo rm -rf '") {
		t.Errorf("the error event lacks the root-removal hint:\n%s", messages[0])
	}
	if !strings.Contains(messages[0], filepath.Join(".glci", "builds")+"'") {
		t.Errorf("the hint does not end with the quoted path of .glci/builds:\n%s", messages[0])
	}
	for _, rel := range []string{".glci/state.json", ".glci/logs", ".glci/artifacts", ".glci/cache"} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s survived: one failed target must not stop the others (%v)", rel, err)
		}
	}
	snap := cleanSnapshot(t, root)
	for _, rel := range cleanUntouchable {
		if snap[rel] != "file:"+files[rel] {
			t.Errorf("%s changed or is gone", rel)
		}
	}
}
