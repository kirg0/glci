package fsguard_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/testfs"
)

func writeTree(t *testing.T, base string, rels ...string) {
	t.Helper()

	for _, rel := range rels {
		full := filepath.Join(base, filepath.FromSlash(strings.TrimSuffix(rel, "/")))
		if strings.HasSuffix(rel, "/") {
			if err := os.MkdirAll(full, 0o777); err != nil {
				t.Fatalf("creating fixture directory %s: %v", rel, err)
			}

			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
			t.Fatalf("creating fixture directory for %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(rel+"\n"), 0o666); err != nil {
			t.Fatalf("creating fixture file %s: %v", rel, err)
		}
	}
}

func newRepo(t *testing.T, rels ...string) (root, outer string) {
	t.Helper()

	outer = testfs.TempDir(t)
	root = filepath.Join(outer, "repo")
	if err := os.MkdirAll(root, 0o777); err != nil {
		t.Fatalf("creating the repository root: %v", err)
	}
	writeTree(t, root, rels...)

	return root, outer
}

func linkOrSkip(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Symlink(target, link); err != nil {
		t.Skipf("os.Symlink(%s -> %s) failed: %v; symlink cases need Developer Mode on Windows and are obligatory in the Linux CI job", link, target, err)
	}
}

func wantReason(t *testing.T, err error, reason fsguard.Reason, call string) {
	t.Helper()

	if err == nil {
		t.Errorf("%s: no error, want %s", call, reason)

		return
	}

	var pathErr *fsguard.PathError
	if !errors.As(err, &pathErr) {
		t.Errorf("%s: error %v is not a *fsguard.PathError; callers classify a rejection by its Reason", call, err)

		return
	}
	if pathErr.Reason != reason {
		t.Errorf("%s: rejected with reason %q (%v), want %q", call, pathErr.Reason, err, reason)
	}
}

func reportPaths(label string, paths []string) string {
	if len(paths) == 0 {
		return label + ": (empty)\n"
	}

	var b strings.Builder
	b.WriteString(label)
	b.WriteString(":\n")
	for _, p := range paths {
		b.WriteString("  ")
		b.WriteString(p)
		b.WriteString("\n")
	}

	return b.String()
}
