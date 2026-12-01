package fsguard_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/testfs"
)

func TestProjectRootIsAbsoluteAndUsable(t *testing.T) {
	root, _ := newRepo(t, "ci/a.yml")

	cases := []struct {
		name string
		dir  string
	}{
		{name: "an absolute directory", dir: root},
		{name: "a path with a trailing separator", dir: root + string(filepath.Separator)},
		{name: "a path that walks through itself", dir: filepath.Join(root, "ci", "..")},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := fsguard.ProjectRoot(tt.dir)
			if err != nil {
				t.Fatalf("ProjectRoot(%q) = %v, want the root", tt.dir, err)
			}
			if got != root {
				t.Errorf("ProjectRoot(%q) = %q, want %q", tt.dir, got, root)
			}
		})
	}
}

func TestProjectRootDefaultsToTheWorkingDirectory(t *testing.T) {
	t.Parallel()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("reading the working directory: %v", err)
	}

	got, err := fsguard.ProjectRoot("")
	if err != nil {
		t.Fatalf("ProjectRoot(\"\") = %v, want the working directory", err)
	}
	if got != filepath.Clean(wd) {
		t.Errorf("ProjectRoot(\"\") = %q, want %q", got, wd)
	}
}

func TestProjectRootRejectsWhatCannotBeARoot(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	file := filepath.Join(base, "ci.yml")
	if err := os.WriteFile(file, []byte("job:\n"), 0o666); err != nil {
		t.Fatalf("creating the fixture file: %v", err)
	}

	cases := []struct {
		name   string
		dir    string
		reason fsguard.Reason
	}{
		{name: "a directory that is not there", dir: filepath.Join(base, "nosuch"), reason: fsguard.ReasonRootMissing},
		{name: "a file", dir: file, reason: fsguard.ReasonRootNotDirectory},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ProjectRoot(tt.dir)
			if err == nil {
				t.Fatalf("ProjectRoot(%q) = %q, want a rejection", tt.dir, got)
			}

			var pathErr *fsguard.PathError
			if !errors.As(err, &pathErr) {
				t.Fatalf("ProjectRoot(%q) = %T, want a *fsguard.PathError", tt.dir, err)
			}
			if pathErr.Reason != tt.reason {
				t.Errorf("reason = %q, want %q", pathErr.Reason, tt.reason)
			}
			if pathErr.Path != tt.dir {
				t.Errorf("path = %q, want the directory as given, %q", pathErr.Path, tt.dir)
			}
		})
	}
}

func TestProjectRootRootIsWhatResolveInRepoBuildsOn(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "ci/b.yml")

	abs, err := fsguard.ProjectRoot(root)
	if err != nil {
		t.Fatalf("ProjectRoot(%q) = %v", root, err)
	}

	got, err := fsguard.ResolveInRepo(abs, "/ci/b.yml")
	if err != nil {
		t.Fatalf("ResolveInRepo = %v, want a path inside the repository", err)
	}

	rel, err := filepath.Rel(abs, got)
	if err != nil {
		t.Fatalf("filepath.Rel(%q, %q) = %v", abs, got, err)
	}
	if want := filepath.FromSlash("ci/b.yml"); rel != want {
		t.Errorf("relative name = %q, want %q", rel, want)
	}
}
