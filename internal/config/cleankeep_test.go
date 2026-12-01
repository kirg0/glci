package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

func keepTree(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func walked(t *testing.T, root string) map[string]string {
	t.Helper()

	got := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		switch {
		case d.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			got[filepath.ToSlash(rel)] = "link:" + target
		case d.IsDir():
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			got[filepath.ToSlash(rel)] = "file:" + string(b)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return got
}

type keptRemoval struct {
	Name string
	Dir  bool
}

func removalsIn(t *testing.T, target string, gone []config.RemovedPath) []keptRemoval {
	t.Helper()

	var out []keptRemoval
	for _, g := range gone {
		rel, err := filepath.Rel(target, g.Path)
		if err != nil {
			t.Fatalf("a removed path %q is not under %q: %v", g.Path, target, err)
		}
		out = append(out, keptRemoval{Name: filepath.ToSlash(rel), Dir: g.Dir})
	}
	slices.SortFunc(out, func(a, b keptRemoval) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}

		return 0
	})

	return out
}

func TestRemovePathKeepingTakesEverythingButTheNamedEntry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
		want  map[string]string
		gone  []keptRemoval
		why   string
	}{
		{
			name:  "the kept directory beside other entries",
			files: map[string]string{"includes/h/f.yml": "h", "includes/x.json": "{}", "includes/manual/a.yml": "a", "includes/manual/sub/b.yml": "b"},
			want:  map[string]string{"includes/manual/a.yml": "file:a", "includes/manual/sub/b.yml": "file:b"},
			gone:  []keptRemoval{{Name: "h", Dir: true}, {Name: "x.json", Dir: false}},
			why:   "ADR-0356 D5: the entries other than manual/ go, each as one removal",
		},
		{
			name:  "the kept entry is a file",
			files: map[string]string{"includes/manual": "a file named manual", "includes/h/f.yml": "h"},
			want:  map[string]string{"includes/manual": "file:a file named manual"},
			gone:  []keptRemoval{{Name: "h", Dir: true}},
			why:   "ADR-0356 D5: the entry is kept by its name, whatever it is",
		},
		{
			name:  "only the kept directory",
			files: map[string]string{"includes/manual/a.yml": "a"},
			want:  map[string]string{"includes/manual/a.yml": "file:a"},
			gone:  nil,
			why:   "ADR-0356 D5: nothing to remove is no removal",
		},
		{
			name:  "no kept entry",
			files: map[string]string{"includes/h/f.yml": "h", "includes/x.json": "{}"},
			want:  map[string]string{},
			gone:  []keptRemoval{{Name: ".", Dir: true}},
			why:   "ADR-0356 D5: without manual/ the whole directory goes as one removal, as before",
		},
		{
			name:  "a kept name one level down is not the kept entry",
			files: map[string]string{"includes/h/manual/f.yml": "h"},
			want:  map[string]string{},
			gone:  []keptRemoval{{Name: ".", Dir: true}},
			why:   "ADR-0356 D5: only the direct child manual is kept",
		},
		{
			name:  "a name that only starts with the kept one",
			files: map[string]string{"includes/manual2/f.yml": "h", "includes/manual/a.yml": "a"},
			want:  map[string]string{"includes/manual/a.yml": "file:a"},
			gone:  []keptRemoval{{Name: "manual2", Dir: true}},
			why:   "ADR-0356 D5: the name is compared whole",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			t.Log("expectation from", tt.why)

			root := testfs.TempDir(t)
			keepTree(t, root, tt.files)
			target := filepath.Join(root, "includes")

			gone, err := config.RemovePathKeeping(target, "manual")

			if err != nil {
				t.Fatalf("RemovePathKeeping: %v", err)
			}
			if diff := cmp.Diff(tt.gone, removalsIn(t, target, gone)); diff != "" {
				t.Errorf("removed paths (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.want, walked(t, root)); diff != "" {
				t.Errorf("tree after the removal (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRemovePathKeepingOfAMissingTargetRemovesNothing(t *testing.T) {
	t.Parallel()

	gone, err := config.RemovePathKeeping(filepath.Join(testfs.TempDir(t), "includes"), "manual")

	if err != nil || len(gone) != 0 {
		t.Errorf("RemovePathKeeping of a missing target = %v, %v, want nothing and no error", gone, err)
	}
}

func TestRemovePathKeepingDoesNotFollowASymlink(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		build func(t *testing.T, base, outside string) (target string)
		want  func(base, outside string) map[string]string
	}{
		{
			name: "manual is a symlink out of the repository",
			build: func(t *testing.T, base, outside string) string {
				target := filepath.Join(base, "repo", "includes")
				keepTree(t, target, map[string]string{"h/f.yml": "h"})
				linkTo(t, outside, filepath.Join(target, "manual"))

				return target
			},
			want: func(base, outside string) map[string]string {
				return map[string]string{"includes/manual": "link:" + outside}
			},
		},
		{
			name: "another entry is a symlink out of the repository",
			build: func(t *testing.T, base, outside string) string {
				target := filepath.Join(base, "repo", "includes")
				keepTree(t, target, map[string]string{"manual/a.yml": "a"})
				linkTo(t, outside, filepath.Join(target, "link"))

				return target
			},
			want: func(base, outside string) map[string]string {
				return map[string]string{"includes/manual/a.yml": "file:a"}
			},
		},
		{
			name: "the target itself is a symlink",
			build: func(t *testing.T, base, outside string) string {
				target := filepath.Join(base, "repo", "includes")
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					t.Fatal(err)
				}
				keepTree(t, outside, map[string]string{"manual/m.yml": "m"})
				linkTo(t, outside, target)

				return target
			},
			want: func(base, outside string) map[string]string { return map[string]string{} },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			base := testfs.TempDir(t)
			outside := filepath.Join(base, "outside")
			keepTree(t, outside, map[string]string{"victim.txt": "zzz outside the repository", "sub/deep.txt": "deep"})
			before := walked(t, outside)
			target := tt.build(t, base, outside)
			beforeOutside := walked(t, outside)
			if len(beforeOutside) < len(before) {
				t.Fatal("the fixture lost the files outside the repository")
			}

			if _, err := config.RemovePathKeeping(target, "manual"); err != nil {
				t.Fatalf("RemovePathKeeping: %v", err)
			}

			if diff := cmp.Diff(beforeOutside, walked(t, outside)); diff != "" {
				t.Errorf("the directory outside the repository changed (-before +after):\n%s", diff)
			}
			if diff := cmp.Diff(tt.want(base, outside), walked(t, filepath.Join(base, "repo"))); diff != "" {
				t.Errorf("repository after the removal (-want +got):\n%s", diff)
			}
		})
	}
}

func linkTo(t *testing.T, target, link string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are not available here (Windows without Developer Mode?): %v; the Linux CI job must run this case", err)
	}
}
