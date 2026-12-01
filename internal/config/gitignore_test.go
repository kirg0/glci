package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

const (
	ignoreAll   = ".glci/*"
	keepConfig  = "!.glci/config.yml"
	bothIgnored = ignoreAll + "\n" + keepConfig + "\n"
)

func TestGitignoreLines(t *testing.T) {
	t.Parallel()

	if got, want := config.GitignoreLines(), []string{ignoreAll, keepConfig}; !slices.Equal(got, want) {
		t.Errorf("GitignoreLines() = %q, want %q", got, want)
	}
}

func TestEnsureGitignore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		before *string
		after  string
		added  []string
	}{
		{name: "no file", before: nil, after: bothIgnored, added: []string{ignoreAll, keepConfig}},
		{name: "empty file", before: ptr(""), after: bothIgnored, added: []string{ignoreAll, keepConfig}},
		{name: "owner lines kept", before: ptr("bin/\n"), after: "bin/\n" + bothIgnored, added: []string{ignoreAll, keepConfig}},
		{name: "no final newline", before: ptr("bin/"), after: "bin/\n" + bothIgnored, added: []string{ignoreAll, keepConfig}},
		{name: "crlf file stays crlf", before: ptr("bin/\r\n"), after: "bin/\r\n.glci/*\r\n!.glci/config.yml\r\n", added: []string{ignoreAll, keepConfig}},
		{name: "crlf file without final newline", before: ptr("bin/\r\nobj/"), after: "bin/\r\nobj/\r\n.glci/*\r\n!.glci/config.yml\r\n", added: []string{ignoreAll, keepConfig}},
		{name: "one line present", before: ptr("bin/\n" + ignoreAll + "\n"), after: "bin/\n" + bothIgnored, added: []string{keepConfig}},
		{name: "other line present", before: ptr(keepConfig + "\n"), after: keepConfig + "\n" + ignoreAll + "\n", added: []string{ignoreAll}},
		{name: "both present", before: ptr("bin/\n" + bothIgnored), after: "bin/\n" + bothIgnored},
		{name: "both present without final newline", before: ptr(ignoreAll + "\n" + keepConfig), after: ignoreAll + "\n" + keepConfig},
		{name: "both present in crlf", before: ptr(ignoreAll + "\r\n" + keepConfig + "\r\n"), after: ignoreAll + "\r\n" + keepConfig + "\r\n"},
		{name: "first line behind a bom", before: ptr("\xEF\xBB\xBF" + bothIgnored), after: "\xEF\xBB\xBF" + bothIgnored},
		{name: "trailing spaces git drops", before: ptr(ignoreAll + "  \n" + keepConfig + " \n"), after: ignoreAll + "  \n" + keepConfig + " \n"},
		{name: "leading space is another pattern", before: ptr(" " + ignoreAll + "\n"), after: " " + ignoreAll + "\n" + bothIgnored, added: []string{ignoreAll, keepConfig}},
		{name: "commented line is not the line", before: ptr("# " + ignoreAll + "\n"), after: "# " + ignoreAll + "\n" + bothIgnored, added: []string{ignoreAll, keepConfig}},
		{name: "whole directory is another spelling", before: ptr(".glci/\n"), after: ".glci/\n" + bothIgnored, added: []string{ignoreAll, keepConfig}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			target := filepath.Join(root, ".gitignore")
			if tc.before != nil {
				if err := os.WriteFile(target, []byte(*tc.before), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			added, err := config.EnsureGitignore(root)
			if err != nil {
				t.Fatalf("EnsureGitignore: %v", err)
			}
			if !slices.Equal(added, tc.added) {
				t.Errorf("added = %q, want %q", added, tc.added)
			}
			assertGitignore(t, target, tc.after)

			again, err := config.EnsureGitignore(root)
			if err != nil {
				t.Fatalf("second EnsureGitignore: %v", err)
			}
			if len(again) != 0 {
				t.Errorf("second run added %q, want nothing", again)
			}
			assertGitignore(t, target, tc.after)
		})
	}
}

func TestEnsureGitignoreRefusesANonRegularFile(t *testing.T) {
	t.Parallel()

	t.Run("directory", func(t *testing.T) {
		t.Parallel()

		root := testfs.TempDir(t)
		if err := os.Mkdir(filepath.Join(root, ".gitignore"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := config.EnsureGitignore(root); !errors.Is(err, config.ErrGitignoreNotRegular) {
			t.Errorf("EnsureGitignore error = %v, want ErrGitignoreNotRegular", err)
		}
	})

	t.Run("symlink out of the repository", func(t *testing.T) {
		t.Parallel()

		outside := filepath.Join(testfs.TempDir(t), "zzz-outside")
		if err := os.WriteFile(outside, []byte("zzz\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		root := testfs.TempDir(t)
		if err := os.Symlink(outside, filepath.Join(root, ".gitignore")); err != nil {
			t.Skipf("symlinks are not available here: %v", err)
		}

		if _, err := config.EnsureGitignore(root); !errors.Is(err, config.ErrGitignoreNotRegular) {
			t.Errorf("EnsureGitignore error = %v, want ErrGitignoreNotRegular", err)
		}
		assertGitignore(t, outside, "zzz\n")
	})
}

func assertGitignore(t *testing.T, path, want string) {
	t.Helper()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", filepath.Base(path), err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

func ptr(s string) *string { return &s }
