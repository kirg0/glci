package fsguard_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/fsguard"
)

var artifactTree = []string{
	"top.txt",
	"x.go",
	"a/b.txt",
	"a/c/d.txt",
	"a/empty/",
	"z/y.txt",
}

func TestArtifactGlobExpansion(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, artifactTree...)

	cases := []struct {
		name    string
		pattern string
		want    []string
		why     string
	}{
		{"literal_directory", "a", []string{"a", "a/b.txt", "a/c", "a/c/d.txt", "a/empty"}, "every match is expanded recursively and a directory is an entry too"},
		{"literal_file", "top.txt", []string{"top.txt"}, "control: a plain name expands to itself"},
		{"star_expands_matched_directories", "a/*", []string{"a/b.txt", "a/c", "a/c/d.txt", "a/empty"}, "a matched directory brings its descendants"},
		{"star_stops_at_slash", "*.txt", []string{"top.txt"}, "* does not cross a path separator"},
		{"double_star_component", "**/*.txt", []string{"a/b.txt", "a/c/d.txt", "top.txt", "z/y.txt"}, "** is a whole path component"},
		{"braces", "a/{b.txt,c}", []string{"a/b.txt", "a/c", "a/c/d.txt"}, "{a,b} alternation"},
		{"question_mark", "a/?.txt", []string{"a/b.txt"}, "? is one character"},
		{"character_class", "a/[bc]*", []string{"a/b.txt", "a/c", "a/c/d.txt"}, "[..] class"},
		{"no_match", "nothing/*", nil, "no match is an empty result, not an error"},
		{"result_is_sorted", "{z,a}/*.txt", []string{"a/b.txt", "z/y.txt"}, "the order is the sort's, not the pattern's"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ArtifactGlob(root, tc.pattern)
			if err != nil {
				t.Fatalf("ArtifactGlob(%q) = %v (%s)", tc.pattern, err, tc.why)
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("ArtifactGlob(%q) mismatch (-want +got) (%s):\n%s", tc.pattern, tc.why, diff)
			}
		})
	}
}

func TestArtifactGlobKeepsSymlinksAsMatches(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "real/b.txt", "top.txt")
	linkOrSkip(t, "top.txt", filepath.Join(root, "filelink"))
	linkOrSkip(t, "real", filepath.Join(root, "dirlink"))

	got, err := fsguard.ArtifactGlob(root, "**/*.txt")
	if err != nil {
		t.Fatalf("ArtifactGlob = %v", err)
	}
	want := []string{"real/b.txt", "top.txt"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("a symlinked directory must not be descended (-want +got):\n%s", diff)
	}

	got, err = fsguard.ArtifactGlob(root, "*link")
	if err != nil {
		t.Fatalf("ArtifactGlob = %v", err)
	}
	want = []string{"dirlink", "filelink"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("symlinks are matches as links (-want +got):\n%s", diff)
	}
}

func TestArtifactGlobRejects(t *testing.T) {
	t.Parallel()

	root, outer := newRepo(t, artifactTree...)
	writeTree(t, outer, "secret.txt")

	cases := []struct {
		name    string
		pattern string
		reason  fsguard.Reason
	}{
		{"parent_directory", "../secret.txt", fsguard.ReasonEscapesRoot},
		{"parent_after_cleaning", "a/../../secret.txt", fsguard.ReasonEscapesRoot},
		{"doublestar_traversal", "**/../../*", fsguard.ReasonEscapesRoot},
		{"drive_letter", `C:\Windows\*`, fsguard.ReasonDriveLetter},
		{"absolute", "/etc/passwd", fsguard.ReasonAbsolute},
		{"drive_letter_forward_slash", "C:/Windows/System32/*", fsguard.ReasonDriveLetter},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ArtifactGlob(root, tc.pattern)
			wantReason(t, err, tc.reason, "ArtifactGlob("+tc.pattern+")")
			if len(got) != 0 {
				t.Errorf("ArtifactGlob(%q) returned %q alongside the rejection", tc.pattern, got)
			}
		})
	}
}

func TestArtifactGlobMatchesInsideTheRootBesideAnOutsideSibling(t *testing.T) {
	t.Parallel()

	root, outer := newRepo(t, "in.txt")
	writeTree(t, outer, "out.txt")

	got, err := fsguard.ArtifactGlob(root, "*.txt")
	if err != nil {
		t.Fatalf("ArtifactGlob = %v", err)
	}
	if diff := cmp.Diff([]string{"in.txt"}, got); diff != "" {
		t.Errorf("control: the sibling of the root is not part of the result (-want +got):\n%s", diff)
	}
	if _, err := os.Stat(filepath.Join(outer, "out.txt")); err != nil {
		t.Fatalf("the outside marker is missing: %v", err)
	}
}

func TestArtifactMatch(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		rel     string
		want    bool
		why     string
	}{
		{"star_one_level", "a/*", "a/b", true, "control: * matches within a component"},
		{"star_not_across_slash", "a/*", "a/b/c", false, "* does not cross /"},
		{"double_star_descendant", "a/**", "a/b/c", true, "** crosses /"},
		{"double_star_prefix", "**/*.log", "x/y/z.log", true, "** as a leading component"},
		{"double_star_prefix_top", "**/*.log", "z.log", true, "** matches zero components"},
		{"literal", "a/b.txt", "a/b.txt", true, "plain names compare literally"},
		{"literal_other", "a/b.txt", "a/c.txt", false, "control for the literal"},
		{"braces", "a/{b,c}", "a/c", true, "alternation"},
		{"question", "a/?", "a/bb", false, "? is exactly one character"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ArtifactMatch(tc.pattern, tc.rel)
			if err != nil {
				t.Fatalf("ArtifactMatch(%q, %q) = %v", tc.pattern, tc.rel, err)
			}
			if got != tc.want {
				t.Errorf("ArtifactMatch(%q, %q) = %v, want %v (%s)", tc.pattern, tc.rel, got, tc.want, tc.why)
			}
		})
	}
}

func TestArtifactMatchRejectsMalformedPatterns(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{"a/[", "a/{b", `a/\`} {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.ArtifactMatch(pattern, "a/b")
			wantReason(t, err, fsguard.ReasonBadPattern, "ArtifactMatch("+pattern+")")
			if got {
				t.Errorf("ArtifactMatch(%q) matched alongside the rejection", pattern)
			}
		})
	}
}
