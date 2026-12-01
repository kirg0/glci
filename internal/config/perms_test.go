//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows

package config_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

func ownerOnlyOK(t *testing.T, path string) {
	t.Helper()

	ok, detail, err := config.OwnerOnly(path)
	if err != nil {
		t.Fatalf("OwnerOnly(%s): %v", path, err)
	}
	if !ok {
		t.Fatalf("OwnerOnly(%s) = false, detail %q; want true", path, detail)
	}
}

func TestSecretsStorePath(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	want := filepath.Join(root, ".glci", "secrets.enc")
	if got := config.SecretsStorePath(root); got != want {
		t.Errorf("SecretsStorePath = %q, want %q", got, want)
	}
}

func TestSecretsStorePathIsSeenByPresence(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	before, err := config.SecretsStorePresent(root)
	if err != nil {
		t.Fatalf("SecretsStorePresent before write: %v", err)
	}
	if before {
		t.Fatal("store reported present in an empty root")
	}

	target := config.SecretsStorePath(root)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteOwnerOnly(target, []byte("zzz-store")); err != nil {
		t.Fatalf("WriteOwnerOnly: %v", err)
	}

	after, err := config.SecretsStorePresent(root)
	if err != nil {
		t.Fatalf("SecretsStorePresent after write: %v", err)
	}
	if !after {
		t.Error("SecretsStorePresent did not see the file written at SecretsStorePath")
	}
}

func TestWriteOwnerOnly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data []byte
	}{
		{"text", []byte("zzz-payload")},
		{"binary with NUL and CRLF", []byte{0x00, 0xFF, '\r', '\n', 0x7F, 0x00}},
		{"empty", []byte{}},
		{"large", bytes.Repeat([]byte{0xA5, 0x00, '\n'}, 100_000)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			target := filepath.Join(testfs.TempDir(t), "secrets.enc")
			if err := config.WriteOwnerOnly(target, tc.data); err != nil {
				t.Fatalf("WriteOwnerOnly: %v", err)
			}

			got, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, tc.data) {
				t.Errorf("content differs: got %d bytes, want %d bytes", len(got), len(tc.data))
			}
			ownerOnlyOK(t, target)
		})
	}
}

func TestWriteOwnerOnlyReplacesWideFile(t *testing.T) {
	t.Parallel()

	target := filepath.Join(testfs.TempDir(t), "secrets.enc")
	if err := os.WriteFile(target, []byte("zzz-old-wider-content"), 0o666); err != nil {
		t.Fatal(err)
	}
	widen(t, target)
	if ok, _, err := config.OwnerOnly(target); err != nil || ok {
		t.Fatalf("precondition: OwnerOnly = %v, %v; want false, nil", ok, err)
	}

	want := []byte("zzz-new")
	if err := config.WriteOwnerOnly(target, want); err != nil {
		t.Fatalf("WriteOwnerOnly: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("content = %q, want %q", got, want)
	}
	ownerOnlyOK(t, target)
}

func TestWriteOwnerOnlyLeavesNoTempFiles(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	target := filepath.Join(dir, "secrets.enc")
	for range 3 {
		if err := config.WriteOwnerOnly(target, []byte("zzz")); err != nil {
			t.Fatalf("WriteOwnerOnly: %v", err)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != "secrets.enc" {
		t.Errorf("directory entries = %v, want [secrets.enc]", names)
	}
	for _, n := range names {
		if strings.HasSuffix(n, ".tmp") {
			t.Errorf("temp leftover %q", n)
		}
	}
}

func TestWriteOwnerOnlyMissingDirectoryFailsWithoutOutput(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	target := filepath.Join(base, "absent", "secrets.enc")
	if err := config.WriteOwnerOnly(target, []byte("zzz")); err == nil {
		t.Fatal("WriteOwnerOnly into a missing directory succeeded")
	}
	if _, err := os.Stat(filepath.Dir(target)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("directory was created: stat err = %v", err)
	}
}

func TestOwnerOnlyMissingFile(t *testing.T) {
	t.Parallel()

	ok, _, err := config.OwnerOnly(filepath.Join(testfs.TempDir(t), "absent.enc"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
	if ok {
		t.Error("ok = true for a missing file")
	}
}

func TestOwnerOnlyDirectory(t *testing.T) {
	t.Parallel()

	ok, _, err := config.OwnerOnly(testfs.TempDir(t))
	if err == nil {
		t.Fatal("OwnerOnly on a directory returned no error")
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, must not be classified as missing", err)
	}
	if ok {
		t.Error("ok = true for a directory")
	}
}

func TestRestrictToOwnerMissingFile(t *testing.T) {
	t.Parallel()

	err := config.RestrictToOwner(filepath.Join(testfs.TempDir(t), "absent.enc"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}

func TestRestrictToOwnerKeepsContentAndIsIdempotent(t *testing.T) {
	t.Parallel()

	target := filepath.Join(testfs.TempDir(t), "secrets.enc")
	want := []byte{0x00, 'z', 'z', 'z', '\r', '\n', 0xFF}
	if err := os.WriteFile(target, want, 0o666); err != nil {
		t.Fatal(err)
	}
	widen(t, target)
	if ok, _, err := config.OwnerOnly(target); err != nil || ok {
		t.Fatalf("precondition: OwnerOnly = %v, %v; want false, nil", ok, err)
	}

	for i := range 3 {
		if err := config.RestrictToOwner(target); err != nil {
			t.Fatalf("RestrictToOwner call %d: %v", i+1, err)
		}
		ownerOnlyOK(t, target)
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("content changed after call %d: %q", i+1, got)
		}
	}
}

func TestWriteSecretsStore(t *testing.T) {
	t.Parallel()

	t.Run("creates the directory and an owner-only file at SecretsStorePath", func(t *testing.T) {
		t.Parallel()

		root := testfs.TempDir(t)
		data := []byte{0x00, 0xFF, '\r', '\n', 'z'}
		if err := config.WriteSecretsStore(root, data); err != nil {
			t.Fatalf("WriteSecretsStore: %v", err)
		}

		target := config.SecretsStorePath(root)
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data) {
			t.Errorf("content = %x, want %x", got, data)
		}
		ownerOnlyOK(t, target)
		if present, err := config.SecretsStorePresent(root); err != nil || !present {
			t.Errorf("SecretsStorePresent = %v, %v; want true", present, err)
		}
	})

	t.Run("replaces a store that is already there", func(t *testing.T) {
		t.Parallel()

		root := testfs.TempDir(t)
		if err := config.WriteSecretsStore(root, []byte("zzz-first")); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteSecretsStore(root, []byte("zzz-second")); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(config.SecretsStorePath(root))
		if err != nil || string(got) != "zzz-second" {
			t.Errorf("content = %q, %v; want zzz-second", got, err)
		}
		ownerOnlyOK(t, config.SecretsStorePath(root))
	})

	t.Run("a root that is a file fails and leaves no store", func(t *testing.T) {
		t.Parallel()

		root := filepath.Join(testfs.TempDir(t), "file")
		if err := os.WriteFile(root, []byte("zzz"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteSecretsStore(root, []byte("zzz")); err == nil {
			t.Fatal("WriteSecretsStore under a regular file succeeded")
		}
		if _, err := os.Lstat(filepath.Join(root, ".glci")); err == nil {
			t.Error(".glci exists under a regular file")
		}
	})
}
