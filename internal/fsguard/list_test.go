package fsguard_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/fsguard"
)

func TestFilesInRepoListsFilesOfOneDirectory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files []string
		dir   string
		want  []string
		why   string
	}{
		{
			name:  "root",
			files: []string{"b.yml", "README.md", "a.yml", "templates/build.yml"},
			dir:   ".",
			want:  []string{"README.md", "a.yml", "b.yml"},
			why:   "files of the root in bytewise order, the directory templates not among them",
		},
		{
			name:  "subdirectory without recursion",
			files: []string{"templates/zeta.yml", "templates/alpha.yml", "templates/deploy/template.yml", "templates/deploy/helper.yml"},
			dir:   "templates",
			want:  []string{"alpha.yml", "zeta.yml"},
			why:   "nested files are not listed and neither is the directory deploy",
		},
		{
			name:  "lower-case readme keeps its case",
			files: []string{"readme.md"},
			dir:   ".",
			want:  []string{"readme.md"},
			why:   "the name on disk is returned, so a caller compares README.md case-sensitively even on a case-insensitive file system",
		},
		{
			name:  "upper-case extension keeps its case",
			files: []string{"README.MD"},
			dir:   ".",
			want:  []string{"README.MD"},
			why:   "same, for the extension",
		},
		{
			name:  "only directories",
			files: []string{"templates/a/", "templates/b/x.yml"},
			dir:   "templates",
			want:  nil,
			why:   "a directory is never a file of the list",
		},
		{
			name:  "missing directory",
			files: []string{"README.md"},
			dir:   "templates",
			want:  nil,
			why:   "an absent directory lists nothing and is not an error",
		},
		{
			name:  "missing nested directory",
			files: []string{"README.md"},
			dir:   "templates/deploy",
			want:  nil,
			why:   "same, two levels down",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, _ := newRepo(t, tc.files...)
			got, err := fsguard.FilesInRepo(root, tc.dir)
			if err != nil {
				t.Fatalf("FilesInRepo(root, %q) = %v (why: %s)", tc.dir, err, tc.why)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("FilesInRepo(root, %q) (-want +got):\n%s\nwhy: %s", tc.dir, diff, tc.why)
			}
		})
	}
}

func TestFilesInRepoTellsCaseApartOnDisk(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "readme.md")
	if _, err := os.Stat(filepath.Join(root, "README.md")); err == nil {
		t.Log("the file system is case-insensitive: a stat of README.md finds readme.md")
	}
	got, err := fsguard.FilesInRepo(root, ".")
	if err != nil {
		t.Fatalf("FilesInRepo = %v", err)
	}
	if diff := cmp.Diff([]string{"readme.md"}, got); diff != "" {
		t.Errorf("FilesInRepo (-want +got):\n%s", diff)
	}
}

func TestFilesInRepoRejectsADirectoryOutsideTheRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		dir    string
		reason fsguard.Reason
	}{
		{name: "parent", dir: "../outside", reason: fsguard.ReasonEscapesRoot},
		{name: "double star climb", dir: "**/../../outside", reason: fsguard.ReasonEscapesRoot},
		{name: "parent below the root slash", dir: "/../outside", reason: fsguard.ReasonEscapesRoot},
		{name: "absolute", dir: "//srv/s", reason: fsguard.ReasonAbsolute},
		{name: "drive letter", dir: "C:/Windows", reason: fsguard.ReasonDriveLetter},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, outer := newRepo(t, "README.md")
			writeTree(t, outer, "outside/secret.yml")
			got, err := fsguard.FilesInRepo(root, tc.dir)
			wantReason(t, err, tc.reason, "FilesInRepo(root, "+tc.dir+")")
			if got != nil {
				t.Errorf("FilesInRepo(root, %q) returned %q next to the rejection", tc.dir, got)
			}
		})
	}
}

func TestFilesInRepoDoesNotListASymlinkedDirectoryOutside(t *testing.T) {
	t.Parallel()

	root, outer := newRepo(t, "README.md")
	writeTree(t, outer, "outside/secret.yml")
	if names, err := fsguard.FilesInRepo(outer, "outside"); err != nil || len(names) != 1 {
		t.Fatalf("control: FilesInRepo(outer, outside) = %q, %v; want the one file the link would expose", names, err)
	}
	linkOrSkip(t, filepath.Join(outer, "outside"), filepath.Join(root, "templates"))

	got, err := fsguard.FilesInRepo(root, "templates")
	wantReason(t, err, fsguard.ReasonSymlinkEscapesRoot, `FilesInRepo(root, "templates")`)
	if got != nil {
		t.Errorf("FilesInRepo returned %q through a symlink out of the root", got)
	}
}

func TestFilesInRepoDoesNotListASymlinkToADirectory(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "templates/build.yml", "templates/real/template.yml")
	linkOrSkip(t, filepath.Join(root, "templates", "real"), filepath.Join(root, "templates", "linked"))

	got, err := fsguard.FilesInRepo(root, "templates")
	if err != nil {
		t.Fatalf("FilesInRepo = %v", err)
	}
	if diff := cmp.Diff([]string{"build.yml"}, got); diff != "" {
		t.Errorf("FilesInRepo (-want +got):\n%s", diff)
	}
}
