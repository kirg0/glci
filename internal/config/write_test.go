package config_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

func TestConfigPath(t *testing.T) {
	t.Parallel()

	root := filepath.Join("zzz-root", "repo")
	if got, want := config.ConfigPath(root), filepath.Join("zzz-root", "repo", ".glci", "config.yml"); got != want {
		t.Errorf("ConfigPath(%q) = %q, want %q", root, got, want)
	}
}

func TestCreateConfigWritesTheBytesGiven(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	data := []byte("version: 1\r\n# zzz\n\xEF\xBB\xBF")
	if err := config.CreateConfig(root, data); err != nil {
		t.Fatalf("CreateConfig: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, ".glci", "config.yml"))
	if err != nil {
		t.Fatalf("reading the result: %v", err)
	}
	if string(got) != string(data) {
		t.Errorf("file = %q, want %q", got, data)
	}
}

func TestCreateConfigKeepsAnExistingFile(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	path := config.ConfigPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const owners = "# the owner's file\nversion: 1\n"
	if err := os.WriteFile(path, []byte(owners), 0o644); err != nil {
		t.Fatal(err)
	}

	err := config.CreateConfig(root, []byte("version: 1\n"))
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("CreateConfig over an existing file: error = %v, want one that is fs.ErrExist", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil || string(got) != owners {
		t.Errorf("file = %q (%v), want it untouched: %q", got, readErr, owners)
	}
}

func TestCreateConfigFailsWhereGlciIsAFile(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	blocker := filepath.Join(root, ".glci")
	if err := os.WriteFile(blocker, []byte("zzz"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.CreateConfig(root, []byte("version: 1\n")); err == nil {
		t.Fatal("CreateConfig under a .glci that is a file: error = nil")
	}
	if got, err := os.ReadFile(blocker); err != nil || string(got) != "zzz" {
		t.Errorf(".glci = %q (%v), want it untouched", got, err)
	}
}
