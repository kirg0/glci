package cli_test

import (
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

func cleanManualFixture() map[string]string {
	files := cleanFixture()
	files[".glci/includes/x.json"] = "{}"
	files[".glci/includes/manual/a.yml"] = "zzz_a:\r\n  script: [echo a]\r\n"
	files[".glci/includes/manual/sub/b.yml"] = "zzz_b:\n  script: [echo b]\n"

	return files
}

func TestCleanAllLeavesTheManualCopiesOfIncludes(t *testing.T) {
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
			why:  "SPEC §4.1: includes/ is for --all",
			gone: []string{".glci/builds", ".glci/artifacts", ".glci/cache", ".glci/logs", ".glci/state.json"},
			events: []cleanRemoved{
				{".glci/artifacts", "dir"}, {".glci/builds", "dir"}, {".glci/cache", "dir"}, {".glci/logs", "dir"}, {".glci/state.json", "file"},
			},
		},
		{
			name: "with --all",
			why:  "ADR-0356 D5: --all removes .glci/includes/ except manual/, whose copies are part of the pipeline",
			all:  true,
			gone: []string{".glci/builds", ".glci/artifacts", ".glci/cache", ".glci/logs", ".glci/state.json", ".glci/includes/h", ".glci/includes/x.json"},
			events: []cleanRemoved{
				{".glci/artifacts", "dir"}, {".glci/builds", "dir"}, {".glci/cache", "dir"}, {".glci/includes/h", "dir"},
				{".glci/includes/x.json", "file"}, {".glci/logs", "dir"}, {".glci/state.json", "file"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			t.Log("expectation from", tc.why)

			root := testfs.TempDir(t)
			files := cleanManualFixture()
			cleanWritten(t, root, files)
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

func TestCleanAllWithOnlyManualInIncludesRemovesNothingThere(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	files := map[string]string{".glci/includes/manual/a.yml": "zzz_a:\n  script: [echo a]\n", ".glci/builds/j/a.txt": "a"}
	cleanWritten(t, root, files)

	got := runCLI(t, []string{"clean", "-C", root, "--all", "--output=json"})

	if got.code != 0 {
		t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if diff := cmp.Diff(cleanWithout(files, []string{".glci/builds"}), cleanSnapshot(t, root)); diff != "" {
		t.Errorf("tree after clean (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]cleanRemoved{{".glci/builds", "dir"}}, cleanRemovals(t, root, got.stdout)); diff != "" {
		t.Errorf("path_removed events (-want +got):\n%s", diff)
	}
}

func TestCleanAllDoesNotFollowManualThatIsASymlink(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	outside := cleanOutside(t, base)
	files := map[string]string{".glci/includes/h/file.yml": "include", ".glci/includes/x.json": "{}"}
	cleanWritten(t, root, files)
	cleanSymlink(t, outside, filepath.Join(root, ".glci", "includes", "manual"))
	before := cleanSnapshot(t, outside)

	got := runCLI(t, []string{"clean", "-C", root, "--all", "--output=json"})

	if got.code != 0 {
		t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	want := map[string]string{".glci/includes/manual": "link:" + outside}
	if diff := cmp.Diff(want, cleanSnapshot(t, root)); diff != "" {
		t.Errorf("repository after clean (-want +got): the link stays, what is beside it goes\n%s", diff)
	}
	if diff := cmp.Diff(before, cleanSnapshot(t, outside)); diff != "" {
		t.Errorf("the directory outside the repository changed (-before +after):\n%s", diff)
	}
}

// Not parallel: GLCI_CACHE_DIR is read from the process environment
func TestCleanAllLeavesTheRepositoryManualWhereTheCacheMoves(t *testing.T) {
	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	cache := filepath.Join(base, "cache-home")
	t.Setenv("GLCI_CACHE_DIR", cache)
	repoFiles := map[string]string{
		".glci/includes/h/file.yml":   "include",
		".glci/includes/manual/a.yml": "zzz_a:\n  script: [echo a]\n",
	}
	elsewhere := map[string]string{"includes/h/f.yml": "include", "unrelated/file.md": "zzz"}
	cleanWritten(t, root, repoFiles)
	cleanWritten(t, cache, elsewhere)

	got := runCLI(t, []string{"clean", "-C", root, "--all", "--output=json"})

	if got.code != 0 {
		t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if diff := cmp.Diff(cleanWithout(repoFiles, []string{".glci/includes/h"}), cleanSnapshot(t, root)); diff != "" {
		t.Errorf("repository after clean (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(cleanWithout(elsewhere, []string{"includes"}), cleanSnapshot(t, cache)); diff != "" {
		t.Errorf("GLCI_CACHE_DIR after clean (-want +got):\n%s", diff)
	}
}
