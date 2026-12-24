package fsguard_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/testfs"
)

// Out of alphabetical order: the sort is GlobInRepo's claim, not the fixture's
var globTree = []string{
	"configs/sub/deep/c.yml",
	"configs/a.yml",
	"z.txt",
	"a.yml",
	"configs/sub/b.yml",
	"configs/notes.txt",
	"configs/sub/notes.txt",
}

func TestGlobInRepoFormsOfSpec93(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, globTree...)

	cases := []struct {
		name    string
		pattern string
		want    []string
	}{
		{
			name:    "single_star_is_the_directory_only",
			pattern: "configs/*.yml",
			want:    []string{"configs/a.yml"},
		},
		{
			name:    "double_star_is_the_directory_and_below",
			pattern: "configs/**.yml",
			want:    []string{"configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"},
		},
		{
			name:    "double_star_component_covers_its_own_directory",
			pattern: "configs/**/*.yml",
			want:    []string{"configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"},
		},
		{
			name:    "star_at_the_repository_root",
			pattern: "*.yml",
			want:    []string{"a.yml"},
		},
		{
			name:    "double_star_at_the_repository_root",
			pattern: "**.yml",
			want:    []string{"a.yml", "configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"},
		},
		{
			name:    "double_star_component_at_the_repository_root",
			pattern: "**/*.yml",
			want:    []string{"a.yml", "configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"},
		},
		{
			name:    "leading_slash_is_the_repository_root",
			pattern: "/configs/*.yml",
			want:    []string{"configs/a.yml"},
		},
		{
			name:    "backslashes_become_slashes",
			pattern: `configs\*.yml`,
			want:    []string{"configs/a.yml"},
		},
		{
			name:    "no_match_is_not_an_error",
			pattern: "configs/*.json",
			want:    nil,
		},
		{
			name:    "missing_directory_is_not_an_error",
			pattern: "never-created/*.yml",
			want:    nil,
		},
		{
			name:    "star_does_not_match_a_directory",
			pattern: "*",
			want:    []string{"a.yml", "z.txt"},
		},
		{
			name:    "a_directory_named_outright_is_not_a_match",
			pattern: "configs",
			want:    nil,
		},
		{
			name:    "root_as_dot_expands_to_nothing",
			pattern: ".",
			want:    nil,
		},
		{
			name:    "root_as_slash_expands_to_nothing",
			pattern: "/",
			want:    nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantExpansion(t, root, tc.pattern, tc.want)
		})
	}
}

func TestGlobInRepoDoubleStarIsNotAPathComponent(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "configs/b.yml", "configs/sub/b.yml", "configs/sub/xb.yml")

	cases := []struct {
		name    string
		pattern string
		want    []string
	}{
		{
			name:    "double_star_spans_part_of_a_component",
			pattern: "configs/**b.yml",
			want:    []string{"configs/b.yml", "configs/sub/b.yml", "configs/sub/xb.yml"},
		},
		{
			name:    "double_star_slash_ends_at_a_separator",
			pattern: "configs/**/b.yml",
			want:    []string{"configs/b.yml", "configs/sub/b.yml"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantExpansion(t, root, tc.pattern, tc.want)
		})
	}
}

func TestGlobInRepoMetacharactersAreLiteral(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, "a.yml", "configs/a.yml", "configs/[a-z].yml", "configs/{a,b}.yml")

	cases := []struct {
		name    string
		pattern string
		want    []string
	}{
		{
			// No "?.yml" in the tree: the name is illegal on Windows
			name:    "question_mark_is_not_a_wildcard",
			pattern: "?.yml",
			want:    nil,
		},
		{
			name:    "character_class_is_a_file_name",
			pattern: "configs/[a-z].yml",
			want:    []string{"configs/[a-z].yml"},
		},
		{
			name:    "alternation_is_a_file_name",
			pattern: "configs/{a,b}.yml",
			want:    []string{"configs/{a,b}.yml"},
		},
		{
			name:    "star_expands_over_them",
			pattern: "configs/*.yml",
			want:    []string{"configs/[a-z].yml", "configs/a.yml", "configs/{a,b}.yml"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantExpansion(t, root, tc.pattern, tc.want)
		})
	}
}

func wantExpansion(t *testing.T, root, pattern string, want []string) {
	t.Helper()

	got, err := fsguard.GlobInRepo(root, pattern)
	if err != nil {
		t.Fatalf("GlobInRepo(root, %q) = error %v, want %d matches", pattern, err, len(want))
	}

	abs := make([]string, 0, len(want))
	for _, rel := range want {
		abs = append(abs, filepath.Join(root, filepath.FromSlash(rel)))
	}
	if !slices.Equal(got, abs) {
		t.Errorf("GlobInRepo(root, %q) expanded to the wrong set (SPEC §9.3.1)\n%s%s", pattern, reportPaths("got", got), reportPaths("want", abs))
	}
	if !slices.IsSorted(got) {
		t.Errorf("GlobInRepo(root, %q) returned an unsorted result:\n%s", pattern, reportPaths("got", got))
	}
}

func TestGlobInRepoRejects(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, globTree...)

	cases := []struct {
		name    string
		pattern string
		reason  fsguard.Reason
	}{
		{name: "doublestar_traversal", pattern: "**/../../*", reason: fsguard.ReasonEscapesRoot},
		{name: "parent_directory", pattern: "../*.yml", reason: fsguard.ReasonEscapesRoot},
		{name: "parent_after_cleaning", pattern: "configs/../../*.yml", reason: fsguard.ReasonEscapesRoot},
		{name: "drive_letter", pattern: `C:\Windows\*`, reason: fsguard.ReasonDriveLetter},
		{name: "drive_relative", pattern: "C:*.yml", reason: fsguard.ReasonDriveLetter},
		{name: "unc_share", pattern: `\\server\share\*.yml`, reason: fsguard.ReasonAbsolute},
		{name: "empty_pattern", pattern: "", reason: fsguard.ReasonEmpty},
		{
			name:    "invalid_utf8",
			pattern: "configs/\xff.yml",
			reason:  fsguard.ReasonBadPattern,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := fsguard.GlobInRepo(root, tc.pattern)
			if err == nil {
				t.Errorf("GlobInRepo(root, %q) = %v, want a rejection with reason %q", tc.pattern, got, tc.reason)

				return
			}
			wantReason(t, err, tc.reason, "GlobInRepo(root, "+quotePath(tc.pattern)+")")
		})
	}
}

func TestGlobInRepoRejectsLexicallyBeforeWalking(t *testing.T) {
	t.Parallel()

	root := filepath.Join(testfs.TempDir(t), "never-created")

	_, err := fsguard.GlobInRepo(root, "**/../../*")
	wantReason(t, err, fsguard.ReasonEscapesRoot, `GlobInRepo(missing root, "**/../../*")`)
}

func TestGlobInRepoRejectsEmptyRoot(t *testing.T) {
	t.Parallel()

	_, err := fsguard.GlobInRepo("", "*.yml")
	wantReason(t, err, fsguard.ReasonUnusableRoot, `GlobInRepo("", "*.yml")`)
}

func TestGlobInRepoDropsSymlinkEscapes(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T) string {
		t.Helper()

		root, outer := newRepo(t, "a.yml", "configs/a.yml")
		outside := filepath.Join(outer, "outside")
		writeTree(t, outside, "secret.yml", "nested/secret.yml")
		linkOrSkip(t, outside, filepath.Join(root, "escape"))

		return root
	}

	cases := []struct {
		name    string
		pattern string
		want    []string
	}{
		{
			name:    "star_drops_the_symlink_entry",
			pattern: "*",
			want:    []string{"a.yml"},
		},
		{
			name:    "double_star_does_not_descend_into_it",
			pattern: "**.yml",
			want:    []string{"a.yml", "configs/a.yml"},
		},
		{
			name:    "pattern_naming_the_symlink_yields_nothing",
			pattern: "escape/*.yml",
			want:    nil,
		},
		{
			name:    "pattern_reaching_through_the_symlink_yields_nothing",
			pattern: "escape/**.yml",
			want:    nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := setup(t)

			got, err := fsguard.GlobInRepo(root, tc.pattern)
			if err != nil {
				t.Fatalf("GlobInRepo(root, %q) = error %v; a match that leaves the repository is dropped, not raised", tc.pattern, err)
			}

			want := make([]string, 0, len(tc.want))
			for _, rel := range tc.want {
				want = append(want, filepath.Join(root, filepath.FromSlash(rel)))
			}
			if !slices.Equal(got, want) {
				t.Errorf("GlobInRepo(root, %q) returned the wrong set\n%s%s", tc.pattern, reportPaths("got", got), reportPaths("want", want))
			}
		})
	}
}

func TestGlobInRepoStaysUnderRoot(t *testing.T) {
	t.Parallel()

	root, _ := newRepo(t, globTree...)

	patterns := []string{"*", "*.yml", "**", "**.yml", "**/*.yml", "configs/**", "configs/*", "?.yml", "[ac]*.yml", "{a,z}.*"}

	total := 0
	for _, pattern := range patterns {
		got, err := fsguard.GlobInRepo(root, pattern)
		if err != nil {
			t.Errorf("GlobInRepo(root, %q) = error %v", pattern, err)

			continue
		}
		total += len(got)

		for _, p := range got {
			if !filepath.IsAbs(p) {
				t.Errorf("GlobInRepo(root, %q) returned the relative path %q; callers open what they are given", pattern, p)
			}
			if p == root || p == filepath.Clean(root) {
				t.Errorf("GlobInRepo(root, %q) returned the repository root itself", pattern)
			}
			rel, err := filepath.Rel(root, p)
			if err != nil || rel == ".." || rel == "." || filepath.IsAbs(rel) || rel[0] == '.' && len(rel) > 1 && rel[1] == '.' {
				t.Errorf("GlobInRepo(root, %q) returned %q, which is not under the root", pattern, p)
			}
		}
	}

	if total == 0 {
		t.Errorf("%d patterns matched nothing at all in a tree of %d files; the assertions above are vacuous", len(patterns), len(globTree))
	}
}

func anywherePattern(root, rel string) string {
	return root + string(filepath.Separator) + filepath.FromSlash(rel)
}

func wantAnywhere(t *testing.T, base, rel, root string, want []string) {
	t.Helper()

	pattern := anywherePattern(base, rel)
	got, err := fsguard.GlobAnywhere(pattern)
	if err != nil {
		t.Fatalf("GlobAnywhere(%q) = error %v, want %d matches", pattern, err, len(want))
	}
	abs := make([]string, 0, len(want))
	for _, w := range want {
		abs = append(abs, filepath.Join(root, filepath.FromSlash(w)))
	}
	if !slices.Equal(got, abs) {
		t.Errorf("GlobAnywhere(%q) expanded to the wrong set\n%s%s", pattern, reportPaths("got", got), reportPaths("want", abs))
	}
	if !slices.IsSorted(got) {
		t.Errorf("GlobAnywhere(%q) returned an unsorted result:\n%s", pattern, reportPaths("got", got))
	}
}

func TestGlobAnywhereExpandsFromItsOwnBase(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		why     string
		outside bool
		pattern string
		want    []string
	}{
		{name: "a star does not descend", why: "* stays at its depth, as in GlobInRepo", pattern: "configs/*.yml", want: []string{"configs/a.yml"}},
		{name: "a star at the top", why: "* stays at its depth, as in GlobInRepo", pattern: "*.yml", want: []string{"a.yml"}},
		{name: "a star for a directory", why: "the walk reaches the depth of the pattern and no further", pattern: "configs/*/b.yml", want: []string{"configs/sub/b.yml"}},
		{name: "a double star directory", why: "**/ descends to any depth", pattern: "configs/**/*.yml", want: []string{"configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"}},
		{name: "a double star in a name", why: "** crosses directories, in path order", pattern: "**.yml", want: []string{"a.yml", "configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"}},
		{name: "a literal", why: "a pattern without * names its file", pattern: "configs/a.yml", want: []string{"configs/a.yml"}},
		{name: "no match", why: "no match is an empty expansion, not an error; the caller decides", pattern: "configs/*.json", want: []string{}},
		{name: "a missing base directory", why: "a base that does not exist is an empty expansion, not an error", pattern: "zzz/*.yml", want: []string{}},
		{name: "a base outside the repository", why: "SPEC §4.2: the trusted -f may leave the repository", outside: true, pattern: "*.yml", want: []string{"../x.yml"}},
		{name: "a base outside reaching back in", why: "the base is the directory before the first *, whatever it holds", outside: true, pattern: "**/c.yml", want: []string{"configs/sub/deep/c.yml"}},
		{name: "a parent step before the star", why: "an absolute -f is taken as given, uncleaned: repo/../*.yml is the directory above the root", pattern: "../*.yml", want: []string{"../x.yml"}},
		{name: "a parent step before a double star", why: "an absolute -f is taken as given, uncleaned", pattern: "../**/c.yml", want: []string{"configs/sub/deep/c.yml"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root, outer := newRepo(t, globTree...)
			writeTree(t, outer, "x.yml")
			t.Log("why: " + tc.why)
			base := root
			if tc.outside {
				base = outer
			}
			wantAnywhere(t, base, tc.pattern, root, tc.want)
		})
	}
}

func TestGlobAnywhereMatchesASymlinkToAFile(t *testing.T) {
	t.Parallel()

	root, outer := newRepo(t, globTree...)
	writeTree(t, outer, "x.yml")
	linkOrSkip(t, filepath.Join(outer, "x.yml"), filepath.Join(root, "configs", "link.yml"))

	wantAnywhere(t, root, "configs/*.yml", root, []string{"configs/a.yml", "configs/link.yml"})
}

func TestGlobAnywhereDoesNotDescendASymlinkedDirectory(t *testing.T) {
	t.Parallel()

	root, outer := newRepo(t, "real/d.yml")
	writeTree(t, outer, "target/d.yml")
	linkOrSkip(t, filepath.Join(outer, "target"), filepath.Join(root, "linked"))

	wantAnywhere(t, root, "**/d.yml", root, []string{"real/d.yml"})
}

func TestGlobAnywhereCleansLikeGlobFlagPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		pattern string
		want    []string
		why     string
	}{
		{pattern: "a/**/../*.yml", want: []string{"a/x.yml"}, why: "a/**/.. cancels to a/, leaving a/*.yml"},
		{pattern: "a/*/../*.yml", want: []string{"a/x.yml"}, why: "a/*/.. cancels to a/, leaving a/*.yml"},
		{pattern: "a/b/../**/*.yml", want: []string{"a/b/y.yml", "a/x.yml"}, why: "a/b/.. cancels to a/, leaving a/**/*.yml"},
	}

	for _, tc := range cases {
		t.Run(tc.pattern, func(t *testing.T) {
			t.Parallel()

			root, _ := newRepo(t, "a/x.yml", "a/b/y.yml")
			t.Log("why: " + tc.why)

			inRepo, err := fsguard.GlobFlagPath(root, tc.pattern)
			if err != nil {
				t.Fatalf("GlobFlagPath(root, %q) = error %v", tc.pattern, err)
			}
			anywhere, err := fsguard.GlobAnywhere(root + "/" + tc.pattern)
			if err != nil {
				t.Fatalf("GlobAnywhere(root/%s) = error %v", tc.pattern, err)
			}

			var want []string
			for _, rel := range tc.want {
				want = append(want, filepath.Join(root, filepath.FromSlash(rel)))
			}
			slices.Sort(want)
			if !slices.Equal(slices.Sorted(slices.Values(inRepo)), want) {
				t.Errorf("GlobFlagPath(root, %q) is not the expected set\n%s%s", tc.pattern, reportPaths("got", inRepo), reportPaths("want", want))
			}
			if !slices.Equal(slices.Sorted(slices.Values(anywhere)), slices.Sorted(slices.Values(inRepo))) {
				t.Errorf("GlobAnywhere and GlobFlagPath disagree on %q\n%s%s", tc.pattern, reportPaths("anywhere", anywhere), reportPaths("in repo", inRepo))
			}
		})
	}
}

func TestGlobInRepoDoesNotCleanThePattern(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{"a/**/../*.yml", "a/*/../*.yml", "a/b/../**/*.yml"} {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()

			root, _ := newRepo(t, "a/x.yml", "a/b/y.yml")

			got, err := fsguard.GlobInRepo(root, pattern)
			if err != nil {
				t.Fatalf("GlobInRepo(root, %q) = error %v", pattern, err)
			}
			if len(got) != 0 {
				t.Errorf("GlobInRepo(root, %q) matched\n%s want nothing: only the -f flag cleans the pattern", pattern, reportPaths("got", got))
			}
		})
	}
}
