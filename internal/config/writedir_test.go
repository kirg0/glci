package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

func TestWriteOverAnExistingDirectory(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		write func(dir, target string) error
	}{
		{"WriteAtomic", func(dir, target string) error {
			return config.WriteAtomic(dir, target, []byte("zzz-data"))
		}},
		{"WriteOwnerOnly", func(_, target string) error {
			return config.WriteOwnerOnly(target, []byte("zzz-data"))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			target := filepath.Join(dir, "zzz-target")
			if err := os.Mkdir(target, 0o700); err != nil {
				t.Fatal(err)
			}
			inner := filepath.Join(target, "inner.txt")
			if err := os.WriteFile(inner, []byte("zzz-inner"), 0o600); err != nil {
				t.Fatal(err)
			}

			err := tc.write(dir, target)
			if !errors.Is(err, config.ErrIsDirectory) {
				t.Fatalf("%s over a directory = %v, want config.ErrIsDirectory", tc.name, err)
			}
			if got := err.Error(); !strings.Contains(got, "is a directory") {
				t.Errorf("error text = %q, want the phrase %q", got, "is a directory")
			}
			info, statErr := os.Stat(target)
			if statErr != nil || !info.IsDir() {
				t.Errorf("target after the refusal: %v, %v, want the directory kept", info, statErr)
			}
			if got, readErr := os.ReadFile(inner); readErr != nil || string(got) != "zzz-inner" {
				t.Errorf("file inside the directory = %q, %v, want it untouched", got, readErr)
			}
			entries, readErr := os.ReadDir(dir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, e := range entries {
				if e.Name() != "zzz-target" {
					t.Errorf("leftover entry %q next to the target, want only the directory", e.Name())
				}
			}
		})
	}
}
