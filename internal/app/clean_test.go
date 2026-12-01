package app_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/testfs"
)

var cleanKept = map[string]string{
	".glci/config.yml":     "version: 1\r\n",
	".glci/secrets.enc":    "\xEF\xBB\xBF\x00zzz\r\n",
	".glci/secrets.serial": "zzz-serial\r\n7",
	".glci/local.yml":      "default_branch: main\r\n",
	".glci/unknown.txt":    "zzz",
	".glci/state.lock":     "",
}

var cleanRemovable = map[string]string{
	".glci/state.json":          "{}",
	".glci/builds/j/a":          "a",
	".glci/artifacts/x":         "x",
	".glci/cache/k":             "k",
	".glci/logs/l":              "l",
	".glci/includes/h/file.yml": "i",
}

func cleanPut(t *testing.T, root string, sets ...map[string]string) {
	t.Helper()

	for _, files := range sets {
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
}

func cleanFiles(t *testing.T, root string) []string {
	t.Helper()

	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			found = append(found, filepath.ToSlash(rel))
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	slices.Sort(found)

	return found
}

func cleanKeys(sets ...map[string]string) []string {
	var keys []string
	for _, s := range sets {
		for k := range s {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)

	return keys
}

func cleanShown(removed []events.PathRemoved) []events.PathRemoved {
	out := slices.Clone(removed)
	slices.SortFunc(out, func(a, b events.PathRemoved) int { return strings.Compare(a.Path, b.Path) })

	return out
}

func TestCleanRemovesItsListAndNothingElse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		all     bool
		stay    []string
		removed []events.PathRemoved
	}{
		{
			name: "without all",
			stay: append(cleanKeys(cleanKept), ".glci/includes/h/file.yml"),
			removed: []events.PathRemoved{
				{Path: ".glci/artifacts", Kind: "dir"}, {Path: ".glci/builds", Kind: "dir"}, {Path: ".glci/cache", Kind: "dir"},
				{Path: ".glci/logs", Kind: "dir"}, {Path: ".glci/state.json", Kind: "file"},
			},
		},
		{
			name: "with all",
			all:  true,
			stay: cleanKeys(cleanKept),
			removed: []events.PathRemoved{
				{Path: ".glci/artifacts", Kind: "dir"}, {Path: ".glci/builds", Kind: "dir"}, {Path: ".glci/cache", Kind: "dir"},
				{Path: ".glci/includes", Kind: "dir"}, {Path: ".glci/logs", Kind: "dir"}, {Path: ".glci/state.json", Kind: "file"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			cleanPut(t, root, cleanKept, cleanRemovable)

			res := app.Clean(context.Background(), "clean", app.CleanOptions{Root: root, All: tc.all}, events.NewEmitter(nil, nil))
			if res.Err != nil || res.Failed != 0 {
				t.Fatalf("Clean failed: %d failures, %v", res.Failed, res.Err)
			}
			slices.Sort(tc.stay)
			if diff := cmp.Diff(tc.stay, cleanFiles(t, root)); diff != "" {
				t.Errorf("files after Clean (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.removed, cleanShown(res.Removed)); diff != "" {
				t.Errorf("Removed (-want +got):\n%s", diff)
			}
			for rel, want := range cleanKept {
				if b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err != nil || string(b) != want {
					t.Errorf("%s changed (%v)", rel, err)
				}
			}

			again := app.Clean(context.Background(), "clean", app.CleanOptions{Root: root, All: tc.all}, events.NewEmitter(nil, nil))
			if again.Err != nil || again.Failed != 0 || len(again.Removed) != 0 {
				t.Errorf("second Clean: %d failures, %v, removed %v; want a quiet success", again.Failed, again.Err, again.Removed)
			}
		})
	}
}

func TestCleanWithACacheDirectoryInjected(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	cache := filepath.Join(base, "moved")
	moved := map[string]string{"state.json": "{}", "state.lock": "", "includes/h/f": "i", "cache/decoy": "d", "other.txt": "o"}
	cleanPut(t, root, cleanKept, cleanRemovable)
	cleanPut(t, cache, moved)

	res := app.Clean(context.Background(), "clean", app.CleanOptions{Root: root, All: true, CacheDir: cache}, events.NewEmitter(nil, nil))
	if res.Err != nil || res.Failed != 0 {
		t.Fatalf("Clean failed: %d failures, %v", res.Failed, res.Err)
	}

	wantRepo := cleanKeys(cleanKept)
	if diff := cmp.Diff(wantRepo, cleanFiles(t, root)); diff != "" {
		t.Errorf("repository after Clean (-want +got):\n%s", diff)
	}
	wantCache := []string{"cache/decoy", "other.txt", "state.lock"}
	if diff := cmp.Diff(wantCache, cleanFiles(t, cache)); diff != "" {
		t.Errorf("cache directory after Clean (-want +got):\n%s", diff)
	}
	if got, want := len(res.Removed), 8; got != want {
		t.Errorf("Removed holds %d paths, want %d (6 in .glci/ and state.json and includes in the cache directory): %v", got, want, res.Removed)
	}
}

func TestCleanRefusesASymlinkOutOfTheRepository(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	cleanPut(t, root, cleanKept, cleanRemovable)
	cleanPut(t, outside, map[string]string{"victim.txt": "zzz"})
	if err := os.RemoveAll(filepath.Join(root, ".glci", "cache")); err != nil {
		t.Fatalf("removing the cache fixture: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".glci", "cache")); err != nil {
		t.Skipf("os.Symlink: %v; without Developer Mode on Windows the case runs in the Linux job of CI, where it is required", err)
	}

	res := app.Clean(context.Background(), "clean", app.CleanOptions{Root: root}, events.NewEmitter(nil, nil))
	if res.Failed != 1 || res.Err == nil {
		t.Errorf("Clean reports %d failures and error %v, want exactly 1 failure with an error", res.Failed, res.Err)
	}
	if b, err := os.ReadFile(filepath.Join(outside, "victim.txt")); err != nil || string(b) != "zzz" {
		t.Errorf("the file outside the repository changed (%v)", err)
	}
	for _, rel := range []string{".glci/builds", ".glci/artifacts", ".glci/logs", ".glci/state.json"} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s survived the refusal of another target (%v)", rel, err)
		}
	}
}
