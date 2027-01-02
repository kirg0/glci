//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package config_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

func modeOf(t *testing.T, path string) fs.FileMode {
	t.Helper()

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	return fi.Mode().Perm()
}

func TestMakeOwnerOnlyDirCreates(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(testfs.TempDir(t), "parent", "glci")
	if err := config.MakeOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, dir); got != 0o700 {
		t.Errorf("mode = %04o, want 0700", got)
	}
	if err := config.MakeOwnerOnlyDir(dir); err != nil {
		t.Errorf("the directory it made is refused the second time: %v", err)
	}
}

func TestMakeOwnerOnlyDirRefuses(t *testing.T) {
	t.Parallel()

	for _, mode := range []fs.FileMode{0o755, 0o750, 0o705, 0o701, 0o777} {
		t.Run(mode.String(), func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(testfs.TempDir(t), "glci")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			err := config.MakeOwnerOnlyDir(dir)
			if err == nil || !strings.Contains(err.Error(), "is open to other users") || !strings.Contains(err.Error(), dir) {
				t.Errorf("error = %v, want a refusal that names the directory", err)
			}
			if got := modeOf(t, dir); got != mode {
				t.Errorf("why: SPEC §6.7, the rights are not repaired\nmode = %04o, want %04o", got, mode)
			}
		})
	}

	t.Run("a link to a good directory", func(t *testing.T) {
		t.Parallel()

		base := testfs.TempDir(t)
		target, link := filepath.Join(base, "real"), filepath.Join(base, "glci")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("os.Symlink: %v", err)
		}
		if err := config.MakeOwnerOnlyDir(link); err == nil || !strings.Contains(err.Error(), "it is a file or a link, not a directory") {
			t.Errorf("error = %v, want a refusal of the link", err)
		}
	})

	t.Run("a file", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(testfs.TempDir(t), "glci")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := config.MakeOwnerOnlyDir(path); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Errorf("error = %v, want a refusal of the file", err)
		}
	})

	t.Run("the directory of another user", func(t *testing.T) {
		t.Parallel()

		if os.Geteuid() != 0 {
			t.Skipf("euid %d: only root gives a directory away; the case is obligatory in the Linux job of dogfood", os.Geteuid())
		}
		dir := filepath.Join(testfs.TempDir(t), "glci")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(dir, 65534, 65534); err != nil {
			t.Fatal(err)
		}
		if err := config.MakeOwnerOnlyDir(dir); err == nil || !strings.Contains(err.Error(), "it belongs to another user") {
			t.Errorf("error = %v, want a refusal of the owner", err)
		}
	})
}
