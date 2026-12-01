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

func TestResolveInRepoRejects(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "a/b.yml")

	cases := []struct {
		name   string
		path   string
		reason fsguard.Reason
	}{
		{name: "parent_directory", path: "../etc/passwd", reason: fsguard.ReasonEscapesRoot},
		{name: "two_parents", path: "../../etc/passwd", reason: fsguard.ReasonEscapesRoot},
		{name: "parent_appears_after_cleaning", path: "a/../../b", reason: fsguard.ReasonEscapesRoot},
		{name: "bare_parent", path: "..", reason: fsguard.ReasonEscapesRoot},
		{name: "parent_with_trailing_slash", path: "../", reason: fsguard.ReasonEscapesRoot},
		{name: "parent_below_the_repository_root_slash", path: "/../etc/passwd", reason: fsguard.ReasonEscapesRoot},
		{name: "parent_written_with_backslashes", path: `..\..\etc\passwd`, reason: fsguard.ReasonEscapesRoot},
		{name: "parent_written_with_mixed_slashes", path: `a\..\../b`, reason: fsguard.ReasonEscapesRoot},

		{name: "drive_letter_backslash", path: `C:\Windows\System32`, reason: fsguard.ReasonDriveLetter},
		{name: "drive_letter_slash", path: "C:/Windows", reason: fsguard.ReasonDriveLetter},
		{name: "drive_letter_lowercase", path: "c:/windows", reason: fsguard.ReasonDriveLetter},
		{name: "drive_relative", path: "C:foo", reason: fsguard.ReasonDriveLetter},
		{name: "drive_letter_alone", path: "C:", reason: fsguard.ReasonDriveLetter},

		{name: "unc_share", path: `\\server\share`, reason: fsguard.ReasonAbsolute},
		{name: "unc_share_with_file", path: `\\server\share\ci.yml`, reason: fsguard.ReasonAbsolute},
		{name: "extended_length_prefix", path: `\\?\C:\x`, reason: fsguard.ReasonAbsolute},
		{name: "posix_double_slash", path: "//srv/s", reason: fsguard.ReasonAbsolute},

		{name: "empty_path", path: "", reason: fsguard.ReasonEmpty},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ResolveInRepo(root, tc.path)
			if err == nil {
				t.Errorf("ResolveInRepo(root, %q) = %q, want a rejection with reason %q", tc.path, got, tc.reason)

				return
			}
			wantReason(t, err, tc.reason, "ResolveInRepo(root, "+quotePath(tc.path)+")")
		})
	}
}

func TestResolveInRepoRejectsEmptyRoot(t *testing.T) {
	t.Parallel()

	_, err := fsguard.ResolveInRepo("", "a/b.yml")
	wantReason(t, err, fsguard.ReasonUnusableRoot, `ResolveInRepo("", "a/b.yml")`)

	_, err = fsguard.ResolveInRepo("", "../etc/passwd")
	wantReason(t, err, fsguard.ReasonEscapesRoot, `ResolveInRepo("", "../etc/passwd")`)
}

func TestResolveInRepoAccepts(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "a/b.yml", "b.yml")

	cases := []struct {
		name string
		path string
		want string
	}{
		{name: "plain_relative", path: "a/b.yml", want: "a/b.yml"},
		{name: "dot_prefixed", path: "./a/b.yml", want: "a/b.yml"},
		{name: "parent_that_stays_inside", path: "a/../b.yml", want: "b.yml"},
		{name: "redundant_separators", path: "a//b.yml", want: "a/b.yml"},
		{name: "trailing_slash", path: "a/", want: "a"},
		{name: "root_as_dot", path: ".", want: "."},
		{name: "root_as_slash", path: "/", want: "."},
		{name: "leading_slash_is_repository_root", path: "/a/b.yml", want: "a/b.yml"},
		{name: "backslashes_become_slashes", path: `a\b.yml`, want: "a/b.yml"},
		{name: "missing_file", path: "ci/never-created.yml", want: "ci/never-created.yml"},
		{name: "missing_directory_tree", path: "no/such/dir/file.yml", want: "no/such/dir/file.yml"},

		{name: "slash_etc_passwd_is_inside_the_repository", path: "/etc/passwd", want: "etc/passwd"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ResolveInRepo(root, tc.path)
			if err != nil {
				t.Fatalf("ResolveInRepo(root, %q) = error %v, want it accepted as %q", tc.path, err, tc.want)
			}
			want := filepath.Join(root, filepath.FromSlash(tc.want))
			if got != want {
				t.Errorf("ResolveInRepo(root, %q) = %q, want %q", tc.path, got, want)
			}
		})
	}
}

func TestResolveInRepoSymlinkEscapes(t *testing.T) {
	t.Parallel()

	escapeRepo := func(t *testing.T) string {
		t.Helper()

		root, outer := newRepo(t, "inside.yml")
		outside := filepath.Join(outer, "outside")
		writeTree(t, outside, "passwd", "secret.yml")
		linkOrSkip(t, outside, filepath.Join(root, "ci"))

		return root
	}

	t.Run("symlinked_directory_itself", func(t *testing.T) {
		t.Parallel()

		root := escapeRepo(t)
		_, err := fsguard.ResolveInRepo(root, "ci")
		wantReason(t, err, fsguard.ReasonSymlinkEscapesRoot, `ResolveInRepo(root, "ci")`)
	})

	t.Run("existing_file_through_the_symlink", func(t *testing.T) {
		t.Parallel()

		root := escapeRepo(t)
		_, err := fsguard.ResolveInRepo(root, "ci/passwd")
		wantReason(t, err, fsguard.ReasonSymlinkEscapesRoot, `ResolveInRepo(root, "ci/passwd")`)
	})

	t.Run("missing_file_through_the_symlink", func(t *testing.T) {
		t.Parallel()

		root := escapeRepo(t)
		_, err := fsguard.ResolveInRepo(root, "ci/never-created.yml")
		wantReason(t, err, fsguard.ReasonSymlinkEscapesRoot, `ResolveInRepo(root, "ci/never-created.yml")`)
	})

	t.Run("path_cleaned_back_through_the_symlink", func(t *testing.T) {
		t.Parallel()

		root := escapeRepo(t)
		_, err := fsguard.ResolveInRepo(root, "inside.yml/../ci/passwd")
		wantReason(t, err, fsguard.ReasonSymlinkEscapesRoot, `ResolveInRepo(root, "inside.yml/../ci/passwd")`)
	})

	t.Run("symlinked_file", func(t *testing.T) {
		t.Parallel()

		root, outer := newRepo(t, "inside.yml")
		outside := filepath.Join(outer, "outside")
		writeTree(t, outside, "secret.yml")
		linkOrSkip(t, filepath.Join(outside, "secret.yml"), filepath.Join(root, "ci.yml"))

		_, err := fsguard.ResolveInRepo(root, "ci.yml")
		wantReason(t, err, fsguard.ReasonSymlinkEscapesRoot, `ResolveInRepo(root, "ci.yml")`)
	})

	t.Run("symlink_into_the_repository_is_accepted", func(t *testing.T) {
		t.Parallel()

		root, _ := newRepo(t, "real/a.yml")
		linkOrSkip(t, filepath.Join(root, "real"), filepath.Join(root, "link"))

		got, err := fsguard.ResolveInRepo(root, "link/a.yml")
		if err != nil {
			t.Fatalf(`ResolveInRepo(root, "link/a.yml") = error %v, want it accepted: the target is inside the repository`, err)
		}
		if want := filepath.Join(root, "link", "a.yml"); got != want {
			t.Errorf(`ResolveInRepo(root, "link/a.yml") = %q, want %q (the name given, not the resolved target)`, got, want)
		}
	})
}

func TestResolveInRepoRootBehindSymlink(t *testing.T) {
	t.Parallel()

	outer := testfs.TempDir(t)
	realRoot := filepath.Join(outer, "real-repo")
	writeTree(t, realRoot, "ci/a.yml")
	linkedRoot := filepath.Join(outer, "linked-repo")
	linkOrSkip(t, realRoot, linkedRoot)

	for _, p := range []string{"ci/a.yml", "ci/missing.yml", "."} {
		got, err := fsguard.ResolveInRepo(linkedRoot, p)
		if err != nil {
			t.Fatalf("ResolveInRepo(symlinked root, %q) = error %v, want it accepted: the root is reached through a symlink, which does not put its contents outside itself", p, err)
		}
		if want := filepath.Join(linkedRoot, filepath.FromSlash(p)); got != want {
			t.Errorf("ResolveInRepo(symlinked root, %q) = %q, want %q (built on the root as given, not on its resolved form)", p, got, want)
		}
	}

	_, err := fsguard.ResolveInRepo(linkedRoot, "../real-repo/ci/a.yml")
	wantReason(t, err, fsguard.ReasonEscapesRoot, `ResolveInRepo(symlinked root, "../real-repo/ci/a.yml")`)
}

func TestPathErrorMessageHygiene(t *testing.T) {
	t.Parallel()

	root, outer := newRepo(t, "a.yml")
	outside := filepath.Join(outer, "outside")
	writeTree(t, outside, "secret.yml")

	calls := []struct {
		name string
		path string
		run  func(root, p string) error
	}{
		{name: "traversal", path: "../../etc/passwd", run: resolveErr},
		{name: "drive_letter", path: `C:\Windows\System32`, run: resolveErr},
		{name: "unc", path: `\\server\share`, run: resolveErr},
		{name: "glob_traversal", path: "**/../../*", run: globErr},
		{name: "newline_in_path", path: "../evil\nname: injected", run: resolveErr},
		{name: "carriage_return_in_path", path: "../evil\r\nname", run: resolveErr},
	}

	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.run(root, tc.path)
			if err == nil {
				t.Fatalf("path %q was accepted; this test needs a rejection to inspect", tc.path)
			}
			msg := err.Error()
			if strings.Contains(msg, root) || strings.Contains(msg, filepath.ToSlash(root)) {
				t.Errorf("the message for %q is %q and holds the repository root %q; the rejection goes into a CI log, where the root is the expanded working directory of the runner", tc.path, msg, root)
			}
			if strings.ContainsAny(msg, "\n\r") {
				t.Errorf("the message for %q is %q and spans more than one line; the path comes from untrusted YAML and has to be quoted into a single-line diagnostic (ARCHITECTURE §6)", tc.path, msg)
			}
		})
	}

	t.Run("symlink_target_is_not_disclosed", func(t *testing.T) {
		t.Parallel()

		linkOrSkip(t, outside, filepath.Join(root, "ci"))

		err := resolveErr(root, "ci/secret.yml")
		if err == nil {
			t.Fatal(`ResolveInRepo(root, "ci/secret.yml") was accepted; the symlink target is outside the repository`)
		}
		if msg := err.Error(); strings.Contains(msg, outside) || strings.Contains(msg, filepath.ToSlash(outside)) {
			t.Errorf("the message is %q and discloses the resolved target %q; the message carries the path as written and never the resolved one", msg, outside)
		}
	})
}

func TestPathErrorUnwrap(t *testing.T) {
	t.Parallel()

	inner := os.ErrPermission
	err := error(&fsguard.PathError{Reason: fsguard.ReasonUnusableRoot, Path: "a.yml", Err: inner})

	if !errors.Is(err, inner) {
		t.Errorf("errors.Is(%v, os.ErrPermission) = false; PathError.Unwrap exists so that a caller can still ask", err)
	}
	if got, want := err.Error(), `"a.yml": `+string(fsguard.ReasonUnusableRoot); got != want {
		t.Errorf("Error() = %q, want %q: the wrapped error is not rendered, because an os error carries the host path it failed on", got, want)
	}

	_, plain := fsguard.ResolveInRepo(testfs.TempDir(t), "../escape")
	if errors.Unwrap(plain) != nil {
		t.Errorf("errors.Unwrap(%v) = %v, want nil: a lexical rejection has no underlying failure", plain, errors.Unwrap(plain))
	}
}

func resolveErr(root, p string) error {
	_, err := fsguard.ResolveInRepo(root, p)

	return err
}

func globErr(root, pattern string) error {
	_, err := fsguard.GlobInRepo(root, pattern)

	return err
}

func quotePath(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, "\n", `\n`), "\r", `\r`) + `"`
}
