package config_test

import (
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

func skipWithoutFreeSpace(t *testing.T) {
	t.Helper()

	if !slices.Contains([]string{"darwin", "dragonfly", "freebsd", "linux", "windows"}, runtime.GOOS) {
		t.Skipf("config.FreeSpace measures nothing on %s", runtime.GOOS)
	}
}

func TestFreeSpaceOfAnExistingDirectory(t *testing.T) {
	t.Parallel()
	skipWithoutFreeSpace(t)

	got, err := config.FreeSpace(testfs.TempDir(t))
	if err != nil {
		t.Fatalf("FreeSpace(TempDir) = %v, want nil", err)
	}
	if got == 0 {
		t.Errorf("FreeSpace(TempDir) = 0 on %s, want the room of a volume that just took a directory", runtime.GOOS)
	}
}

func TestFreeSpaceOfAMissingDirectoryIsNotExist(t *testing.T) {
	t.Parallel()
	skipWithoutFreeSpace(t)

	missing := filepath.Join(testfs.TempDir(t), "zzz-absent")
	got, err := config.FreeSpace(missing)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("FreeSpace(%s) error = %v, want one that is fs.ErrNotExist", missing, err)
	}
	if got != 0 {
		t.Errorf("FreeSpace(%s) = %d with an error, want 0", missing, got)
	}
}
