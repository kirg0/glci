package fsguard_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/fsguard"
)

func TestFlagPathRejects(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "a/b.yml", "x", "top.yml")

	cases := []struct {
		name   string
		path   string
		reason fsguard.Reason
		why    string
	}{
		{"single_slash_file", "/x", fsguard.ReasonAbsolute, "SPEC 24.6: a flag path has a host meaning, so one leading slash is absolute"},
		{"single_slash_nested", "/a/b.yml", fsguard.ReasonAbsolute, "a file that exists in the repository does not change the verdict"},
		{"slash_alone", "/", fsguard.ReasonAbsolute, "the root of the filesystem is not the repository"},
		{"leading_backslash", `\x`, fsguard.ReasonAbsolute, "the root of the current drive on Windows"},
		{"backslash_nested", `\a\b.yml`, fsguard.ReasonAbsolute, "the same on every OS"},
		{"posix_double_slash", "//srv/s", fsguard.ReasonAbsolute, "unchanged by the flag rule"},
		{"unc_share", `\server\share\ci.yml`, fsguard.ReasonAbsolute, "unchanged by the flag rule"},
		{"slash_parent", "/../etc/passwd", fsguard.ReasonAbsolute, "refused as absolute before the parents are counted"},
		{"parent_directory", "../x", fsguard.ReasonEscapesRoot, "the relative escape still has its own reason"},
		{"drive_letter", `C:\x`, fsguard.ReasonDriveLetter, "unchanged by the flag rule"},
		{"empty_path", "", fsguard.ReasonEmpty, "unchanged by the flag rule"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ResolveFlagPath(root, tc.path)
			if err == nil {
				t.Fatalf("ResolveFlagPath(root, %q) = %q, want a rejection with reason %q (%s)", tc.path, got, tc.reason, tc.why)
			}
			wantReason(t, err, tc.reason, "ResolveFlagPath(root, "+quotePath(tc.path)+")")
			if tc.reason == fsguard.ReasonAbsolute && !strings.Contains(err.Error(), "absolute filesystem path") {
				t.Errorf("ResolveFlagPath(root, %q) error = %q, want it to hold %q", tc.path, err, "absolute filesystem path")
			}
		})
	}
}

func TestFlagPathAccepts(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "a/b.yml", "top.yml")

	cases := []struct {
		name string
		path string
		want string
	}{
		{"plain_relative", "a/b.yml", "a/b.yml"},
		{"dot_prefixed", "./a/b.yml", "a/b.yml"},
		{"parent_that_stays_inside", "a/../top.yml", "top.yml"},
		{"backslash_separators", `a\b.yml`, "a/b.yml"},
		{"missing_file", "ci/never-created.yml", "ci/never-created.yml"},
		{"root_as_dot", ".", "."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ResolveFlagPath(root, tc.path)
			if err != nil {
				t.Fatalf("ResolveFlagPath(root, %q) = error %v, want %q", tc.path, err, tc.want)
			}
			if want := filepath.Join(root, filepath.FromSlash(tc.want)); got != want {
				t.Errorf("ResolveFlagPath(root, %q) = %q, want %q", tc.path, got, want)
			}
		})
	}
}

func TestFlagPathSlashIsTheRepositoryRootOnlyInYAML(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "a/b.yml", "top.yml")

	yaml, err := fsguard.ResolveInRepo(root, "/top.yml")
	if err != nil {
		t.Fatalf("control: ResolveInRepo(root, %q) = error %v, want the file at the repository root", "/top.yml", err)
	}
	if want := filepath.Join(root, "top.yml"); yaml != want {
		t.Fatalf("control: ResolveInRepo(root, %q) = %q, want %q", "/top.yml", yaml, want)
	}

	_, err = fsguard.ResolveFlagPath(root, "/top.yml")

	wantReason(t, err, fsguard.ReasonAbsolute, `ResolveFlagPath(root, "/top.yml")`)
}

func TestFlagPathStillMeetsTheSymlinkGuard(t *testing.T) {
	t.Parallel()

	root, outer := newRepo(t, "inside.yml")
	outside := filepath.Join(outer, "outside")
	writeTree(t, outside, "secret.yml")
	linkOrSkip(t, outside, filepath.Join(root, "ci"))

	_, err := fsguard.ResolveFlagPath(root, "ci/secret.yml")

	wantReason(t, err, fsguard.ReasonSymlinkEscapesRoot, `ResolveFlagPath(root, "ci/secret.yml")`)
}

func TestGlobFlagPathRejects(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, globTree...)

	cases := []struct {
		name    string
		pattern string
		reason  fsguard.Reason
		why     string
	}{
		{"slash_star", "/*.yml", fsguard.ReasonAbsolute, "SPEC 24.6: one leading slash is the host root for a flag glob"},
		{"slash_doublestar", "/**/*.yml", fsguard.ReasonAbsolute, "the recursive form is no way around it"},
		{"leading_backslash", `\*.yml`, fsguard.ReasonAbsolute, "the root of the current drive on Windows"},
		{"unc_share", `\server\share\*.yml`, fsguard.ReasonAbsolute, "unchanged by the flag rule"},
		{"doublestar_traversal", "**/../../*", fsguard.ReasonEscapesRoot, "the traversal set of SPEC 24 stays whole"},
		{"parent_directory", "../*.yml", fsguard.ReasonEscapesRoot, "the relative escape still has its own reason"},
		{"drive_letter", `C:\Windows\*`, fsguard.ReasonDriveLetter, "unchanged by the flag rule"},
		{"empty_pattern", "", fsguard.ReasonEmpty, "unchanged by the flag rule"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.GlobFlagPath(root, tc.pattern)
			if err == nil {
				t.Fatalf("GlobFlagPath(root, %q) = %v, want a rejection with reason %q (%s)", tc.pattern, got, tc.reason, tc.why)
			}
			wantReason(t, err, tc.reason, "GlobFlagPath(root, "+quotePath(tc.pattern)+")")
		})
	}
}

func TestGlobFlagPathMatchesARelativePatternAndNotItsSlashForm(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "top.yml", "a/inner.yml")

	relative, err := fsguard.GlobFlagPath(root, "*.yml")
	if err != nil {
		t.Fatalf("GlobFlagPath(root, %q) = error %v", "*.yml", err)
	}
	if want := []string{filepath.Join(root, "top.yml")}; !slices.Equal(relative, want) {
		t.Errorf("GlobFlagPath(root, %q) = %v, want %v", "*.yml", relative, want)
	}
	yaml, err := fsguard.GlobInRepo(root, "/*.yml")
	if err != nil || !slices.Equal(yaml, relative) {
		t.Fatalf("control: GlobInRepo(root, %q) = %v, %v; want the matches of the relative form %v", "/*.yml", yaml, err, relative)
	}

	_, err = fsguard.GlobFlagPath(root, "/*.yml")

	wantReason(t, err, fsguard.ReasonAbsolute, `GlobFlagPath(root, "/*.yml")`)
}
