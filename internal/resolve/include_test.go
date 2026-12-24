package resolve_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestIncludeLocalResolvesFromTheRepositoryRoot(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "include:\n  - local: /ci/b.yml\na:\n  script: echo a\n",
		"ci/b.yml": "b:\n  script: echo b\n",
	})

	res, diags := run(t, root, "include:\n  - local: /ci/a.yml\n  - local: /ci/b.yml\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	want := []string{"ci/b.yml", "ci/a.yml", "ci/b.yml"}
	if got := names(res); !equal(got, want) {
		t.Errorf("fetched files = %v, want %v", got, want)
	}
}

func TestIncludeLocalAcceptsEverySpelling(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "the short form, one bare path",
			src:  "include: ci/a.yml\n",
			want: []string{"ci/a.yml"},
		},
		{
			name: "a mapping naming the form",
			src:  "include:\n  local: ci/a.yml\n",
			want: []string{"ci/a.yml"},
		},
		{
			name: "a sequence of both",
			src:  "include:\n  - ci/a.yml\n  - local: /ci/b.yml\n",
			want: []string{"ci/a.yml", "ci/b.yml"},
		},
		{
			name: "a leading slash is the root of the repository, not of the disk",
			src:  "include:\n  - local: /ci/b.yml\n  - local: ci/b.yml\n",
			want: []string{"ci/b.yml", "ci/b.yml"},
		},
		{
			name: "no include: block at all",
			src:  "build:\n  script: echo\n",
			want: nil,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				"ci/a.yml": "a:\n  script: echo a\n",
				"ci/b.yml": "b:\n  script: echo b\n",
			})

			res, diags := run(t, root, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if got := names(res); !equal(got, tt.want) {
				t.Errorf("fetched files = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIncludeLocalReportsWhatItCannotFetch(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		code string
		says string
	}{
		{
			name: "a file that is not in the repository",
			src:  "include:\n  - local: ci/nosuch.yml\n",
			code: "inc.local",
			says: "does not exist",
		},
		{
			name: "a path that walks out of the repository",
			src:  "include:\n  - local: ../outside.yml\n",
			code: "inc.local",
			says: "escapes the repository root",
		},
		{
			name: "an empty path",
			src:  "include:\n  - local: ''\n",
			code: "inc.form",
			says: "does not have a valid subkey for include",
		},
		{
			name: "an entry that names no form",
			src:  "include:\n  - ref: main\n",
			code: "inc.form",
			says: "`{\"ref\":\"main\"}` does not have a valid subkey for include. Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`",
		},
		{
			name: "an entry that names two forms",
			src:  "include:\n  - local: ci/a.yml\n    template: Jobs/Build.gitlab-ci.yml\n",
			code: "inc.form",
			says: "one entry is one include",
		},
		{
			name: "a form whose value is a list",
			src:  "include:\n  - local:\n      - ci/a.yml\n",
			code: "inc.local",
			says: "is not a path",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})

			res, diags := run(t, root, tt.src)

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != tt.code {
				t.Errorf("code = %q, want %q", got.Code, tt.code)
			}
			if !strings.Contains(got.Msg, tt.says) {
				t.Errorf("message = %q, want it to say %q", got.Msg, tt.says)
			}
			if got.Pos.File != rootFile || got.Pos.Line == 0 {
				t.Errorf("pos = %+v, want the including file and a line in it", got.Pos)
			}
			if len(res.Files) != 0 {
				t.Errorf("fetched %v, want nothing", names(res))
			}
		})
	}
}

func TestIncludeLocalStopsAtTheFirstBrokenEntry(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})

	_, diags := run(t, root, "include:\n  - local: ci/one.yml\n  - local: ci/a.yml\n  - local: ci/two.yml\n")

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want one diagnostic: the first broken entry ends the block", messages(diags))
	}
	got := diags.Errs[0]
	if got.Code != "inc.local" {
		t.Errorf("code = %q, want inc.local", got.Code)
	}
	if !strings.Contains(got.Msg, "ci/one.yml") || strings.Contains(got.Msg, "ci/two.yml") {
		t.Errorf("message = %q, want the first missing file and not the second", got.Msg)
	}
}

func TestIncludeLocalRunsACycleIntoCIMaxIncludes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		files  map[string]string
		src    string
		atFile string
		at     string
	}{
		{
			name:   "a file that includes itself",
			files:  map[string]string{"ci/a.yml": "include: /ci/a.yml\n"},
			src:    "include: /ci/a.yml\n",
			atFile: "ci/a.yml",
			at:     "/ci/a.yml",
		},
		{
			name: "two files that include each other",
			files: map[string]string{
				"ci/a.yml": "include: /ci/b.yml\n",
				"ci/b.yml": "include: /ci/a.yml\n",
			},
			src:    "include: /ci/a.yml\n",
			atFile: "ci/a.yml",
			at:     "/ci/b.yml",
		},
		{
			name: "the root file included from an included file",
			files: map[string]string{
				"ci/a.yml": "include: .gitlab-ci.yml\n",
				rootFile:   "include: /ci/a.yml\n",
			},
			src:    "include: /ci/a.yml\n",
			atFile: "ci/a.yml",
			at:     ".gitlab-ci.yml",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, tt.files)

			res, diags := runWith(t, root, rootFile, tt.src, includeOptions{MaxIncludes: 3})

			for _, e := range diags.Errs {
				if strings.Contains(e.Msg, "includes itself") {
					t.Errorf("diagnostic %+v: GitLab has no cycle detector for include:local (ADR-0219)", e)
				}
			}
			wantLimitRefusal(t, diags, res, siteOf(t, tt.atFile, tt.files[tt.atFile], tt.at),
				"GitLab refuses the pipeline: Maximum of 3 nested includes are allowed!")
		})
	}
}

func TestIncludeWarnsAboutTheFormsItDoesNotFetch(t *testing.T) {
	t.Parallel()

	const src = "include:\n" +
		"  - remote: https://example.com/ci.yml\n" +
		"  - template: Jobs/Build.gitlab-ci.yml\n" +
		"  - project: group/proj\n" +
		"    file: /ci/x.yml\n" +
		"  - component: example.com/group/comp@1.0\n"

	root := repo(t, nil)

	res, diags := run(t, root, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no blocking diagnostics; an unfetched form is not a broken configuration", diags)
	}
	if res.Warnings.Len() != 4 {
		t.Fatalf("warnings = %v, want one per form that is not fetched", res.Warnings)
	}
	for _, e := range res.Warnings.Errs {
		if e.Code != "inc.skipped" {
			t.Errorf("code = %q, want inc.skipped", e.Code)
		}
		want := "not fetched in this release"
		if strings.HasPrefix(e.Msg, "include: project") {
			want = "gitlab.url is not set"
		}
		if strings.HasPrefix(e.Msg, "include: component") {
			continue
		}
		if !strings.Contains(e.Msg, want) {
			t.Errorf("message = %q, want it to contain %q", e.Msg, want)
		}
	}
}

func TestIncludeExpandsAnchorsInsideTheIncludedFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": ".base: &base\n  image: alpine\na:\n  <<: *base\n  script: echo a\n",
	})

	res, diags := run(t, root, "include: /ci/a.yml\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if len(res.Files) != 1 {
		t.Fatalf("fetched %v, want one file", names(res))
	}
	got := res.Files[0].Body.String()
	if !strings.Contains(got, "image: alpine") {
		t.Errorf("included tree = %q, want the anchor expanded inside the file", got)
	}
	if strings.Contains(got, "<<") || strings.Contains(got, "*base") {
		t.Errorf("included tree = %q, want the merge key and the alias resolved", got)
	}
}

func TestIncludeCarriesTheSpecHeaderOfAnIncludedFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "spec:\n  inputs:\n    stage:\n      default: test\n---\na:\n  stage: $[[ inputs.stage ]]\n",
	})

	res, diags := run(t, root, "include: /ci/a.yml\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if len(res.Files) != 1 {
		t.Fatalf("fetched %v, want one file", names(res))
	}
	specs := res.Files[0].Specs
	if specs == nil {
		t.Fatal("the spec: header of the included file was dropped; phase 3b has nothing to read")
	}
	read, diags := resolve.Spec(specs, resolve.SpecOptions{})
	if !diags.IsEmpty() {
		t.Fatalf("phase 3b read the carried header as %v, want no diagnostics", diags)
	}
	if read.Spec == nil || read.Spec.Inputs["stage"] == nil {
		t.Errorf("the carried header declares %v, want the input of the included file", read.Spec)
	}
}

func TestIncludeReportsABrokenIncludedFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: [unclosed\n"})

	_, diags := run(t, root, "include: /ci/a.yml\n")

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want one diagnostic", diags)
	}
	got := diags.Errs[0]
	if got.Code != "cfg.yaml" {
		t.Errorf("code = %q, want cfg.yaml", got.Code)
	}
	if got.Pos.File != "ci/a.yml" {
		t.Errorf("pos = %+v, want the included file, named as the repository names it", got.Pos)
	}
}

// configs/**/*.yml matches configs/a.yml too, against the wording of GitLab docs: ADR-0107
func TestIncludeLocalExpandsTheThreeGlobForms(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		want    []string
	}{
		{
			name:    "one star is the directory only",
			pattern: "configs/*.yml",
			want:    []string{"configs/a.yml"},
		},
		{
			name:    "two stars are the directory and everything under it",
			pattern: "configs/**.yml",
			want:    []string{"configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"},
		},
		{
			name:    "two stars, a separator and a star are the same set, not the subdirectories only",
			pattern: "configs/**/*.yml",
			want:    []string{"configs/a.yml", "configs/sub/b.yml", "configs/sub/deep/c.yml"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				"configs/a.yml":          "a:\n  script: echo a\n",
				"configs/sub/b.yml":      "b:\n  script: echo b\n",
				"configs/sub/deep/c.yml": "c:\n  script: echo c\n",
				"other/d.yml":            "d:\n  script: echo d\n",
			})

			res, diags := run(t, root, "include: "+strconv.Quote(tt.pattern)+"\n")

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if got := names(res); !equal(got, tt.want) {
				t.Errorf("fetched files = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIncludeLocalGlobStarIsNotAPathComponent(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		want    []string
	}{
		{
			name:    "two stars run into the rest of the name",
			pattern: "configs/**b.yml",
			want:    []string{"configs/b.yml", "configs/sub/xb.yml"},
		},
		{
			name:    "two stars and a separator do not",
			pattern: "configs/**/b.yml",
			want:    []string{"configs/b.yml"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				"configs/b.yml":      "b:\n  script: echo b\n",
				"configs/sub/xb.yml": "xb:\n  script: echo xb\n",
			})

			res, diags := run(t, root, "include: "+strconv.Quote(tt.pattern)+"\n")

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if got := names(res); !equal(got, tt.want) {
				t.Errorf("fetched files = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIncludeLocalExpandsInSortedOrder(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"z/a.yml": "za:\n  script: echo za\n",
		"b.yml":   "b:\n  script: echo b\n",
		"a.yml":   "a:\n  script: echo a\n",
	})

	res, diags := run(t, root, "include: '**.yml'\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	want := []string{"a.yml", "b.yml", "z/a.yml"}
	if got := names(res); !equal(got, want) {
		t.Errorf("fetched files = %v, want %v in this order", got, want)
	}
}

func TestIncludeLocalFiltersAGlobAgainstWhatIsAlreadyIncluded(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
		src   string
		want  []string
	}{
		{
			name: "the root file is included once by its own pattern, it is not in expandset",
			files: map[string]string{
				rootFile: "include: '*.yml'\n",
				"b.yml":  "b:\n  script: echo b\n",
			},
			src:  "include: '*.yml'\n",
			want: []string{rootFile, "b.yml"},
		},
		{
			name: "an included file is not included by its own pattern, it is in expandset",
			files: map[string]string{
				"ci/a.yml": "include: 'ci/*.yml'\na:\n  script: echo a\n",
				"ci/b.yml": "b:\n  script: echo b\n",
				"ci/c.yml": "c:\n  script: echo c\n",
			},
			src:  "include: /ci/a.yml\n",
			want: []string{"ci/b.yml", "ci/c.yml", "ci/a.yml"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, tt.files)

			res, diags := runWith(t, root, rootFile, tt.src, includeOptions{MaxIncludes: 10})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics; a filtered match is dropped, not refused", diags)
			}
			if got := names(res); !equal(got, tt.want) {
				t.Errorf("fetched files = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIncludeLocalReportsAnEmptyExpansion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
		src   string
	}{
		{
			name:  "a pattern that matches nothing",
			files: map[string]string{"ci/a.yml": "a:\n  script: echo a\n"},
			src:   "include:\n  - local: configs/*.yml\n",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, tt.files)

			res, diags := run(t, root, tt.src)

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.local" {
				t.Errorf("code = %q, want inc.local", got.Code)
			}
			if got.Pos.File != rootFile || got.Pos.Line == 0 {
				t.Errorf("pos = %+v, want the directive in the including file", got.Pos)
			}
			if len(res.Files) != 0 {
				t.Errorf("fetched %v, want nothing", names(res))
			}
		})
	}
}

func TestIncludeEmptyExpansionSaysThatGitLabDisagrees(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})

	_, diags := run(t, root, "include:\n  - local: configs/*.yml\n")

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	if got := diags.Errs[0]; !strings.Contains(got.Msg, divergenceFromGitLab) {
		t.Errorf("message = %q, want it to say %q: ADR-0105 makes the diagnostic name the divergence, not only the fact", got.Msg, divergenceFromGitLab)
	}
}

const divergenceFromGitLab = "GitLab accepts this silently"

func TestIncludeLocalExpandsOnlyOnAStar(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		target string
		want   []string
		says   string
	}{
		{
			// Brackets, not "?": Windows refuses "?" in a file name
			name:   "a bracket expression names a file called that",
			target: "configs/[a-z].yml",
			want:   []string{"configs/[a-z].yml"},
		},
		{
			name:   "braces name a file that is not there, and it is a missing file",
			target: "configs/{a,b}.yml",
			says:   "does not exist",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				"configs/[a-z].yml": "bracket:\n  script: echo bracket\n",
				"configs/a.yml":     "a:\n  script: echo a\n",
			})

			res, diags := run(t, root, "include: "+strconv.Quote(tt.target)+"\n")

			if tt.says == "" {
				if !diags.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no diagnostics", diags)
				}
				if got := names(res); !equal(got, tt.want) {
					t.Errorf("fetched files = %v, want %v", got, tt.want)
				}

				return
			}
			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.local" || !strings.Contains(got.Msg, tt.says) {
				t.Errorf("diagnostic = %+v, want inc.local saying %q", got, tt.says)
			}
			if strings.Contains(got.Msg, divergenceFromGitLab) {
				t.Errorf("diagnostic = %+v, want a missing file and not an empty expansion", got)
			}
		})
	}
}

func TestIncludeLocalRefusesAPatternThatLeavesTheRepository(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		target string
	}{
		{name: "a pattern rooted above the repository", target: "../*.yml"},
		{name: "a pattern that climbs out through its own wildcard", target: "**/../../*.yml"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})

			res, diags := run(t, root, "include: "+strconv.Quote(tt.target)+"\n")

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.local" {
				t.Errorf("code = %q, want inc.local", got.Code)
			}
			if !strings.Contains(got.Msg, "escapes the repository root") {
				t.Errorf("message = %q, want the sandbox's refusal", got.Msg)
			}
			if got.Pos.File != rootFile || got.Pos.Line == 0 {
				t.Errorf("pos = %+v, want the directive in the including file", got.Pos)
			}
			if len(res.Files) != 0 {
				t.Errorf("fetched %v, want nothing", names(res))
			}
		})
	}
}

func TestIncludeLocalExpandsToFilesOnly(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"configs/a.yml":            "a:\n  script: echo a\n",
		"configs/dir.yml/keep.txt": "not yaml\n",
	})

	res, diags := run(t, root, "include: 'configs/*.yml'\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics; a directory is not a match", diags)
	}
	want := []string{"configs/a.yml"}
	if got := names(res); !equal(got, want) {
		t.Errorf("fetched files = %v, want %v", got, want)
	}
}

func TestIncludeLocalEndsACycleThroughAnExpansionWhenTheGlobHasNothingNew(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "include: 'ci/*.yml'\na:\n  script: echo a\n",
		"ci/b.yml": "include: /ci/a.yml\nb:\n  script: echo b\n",
	})

	res, diags := runWith(t, root, rootFile, "include: /ci/a.yml\n", includeOptions{MaxIncludes: 10})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics: the explicit path back to a.yml is added, "+
			"and the glob of that second a.yml finds only files already in expandset (ADR-0219 D2)", diags)
	}
	if res.Refused {
		t.Error("phase 3 halted the run")
	}
	want := []string{"ci/a.yml", "ci/b.yml", "ci/a.yml"}
	if fetched := names(res); !equal(fetched, want) {
		t.Errorf("fetched files = %v, want %v, the shape of testdata/resolve/include.glob-self", fetched, want)
	}
}

func TestIncludeLocalIncludesTheRootFileOnceHoweverItWasSpelled(t *testing.T) {
	t.Parallel()

	for _, tt := range rootSpellings() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				rootFile: "include: '*.yml'\n",
				"b.yml":  "b:\n  script: echo b\n",
			})

			res, diags := runWith(t, root, tt.write(root), "include: '*.yml'\n", includeOptions{MaxIncludes: 10})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			want := []string{rootFile, "b.yml"}
			if got := names(res); !equal(got, want) {
				t.Errorf("fetched files = %v, want %v: the root is not in expandset, its own pattern "+
					"includes it once, and the pattern of that copy finds nothing new (ADR-0219 D3 (ii))", got, want)
			}
		})
	}
}

func TestIncludeLocalReentersTheRootFileWithoutACycleHoweverItWasSpelled(t *testing.T) {
	t.Parallel()

	for _, tt := range rootSpellings() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				rootFile: "include: '*.yml'\n",
				"b.yml":  "include: .gitlab-ci.yml\nb:\n  script: echo b\n",
			})

			res, diags := runWith(t, root, tt.write(root), "include: '*.yml'\n", includeOptions{MaxIncludes: 10})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics: no cycle detector, and every glob past the root "+
					"level finds only files already in expandset (ADR-0219 D1)", diags)
			}
			want := []string{rootFile, rootFile, "b.yml"}
			if fetched := names(res); !equal(fetched, want) {
				t.Errorf("fetched files = %v, want %v", fetched, want)
			}
		})
	}
}

func TestIncludeLocalExpandsInFullWhenTheCallerHasNoNameHere(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		write func(root string) string
	}{
		{
			name:  "a caller with no name at all",
			write: func(string) string { return "" },
		},
		{
			name:  "a caller outside the repository",
			write: func(root string) string { return filepath.Join(filepath.Dir(root), "outside.yml") },
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				rootFile: "root:\n  script: echo root\n",
				"b.yml":  "b:\n  script: echo b\n",
			})

			res, diags := runAs(t, root, tt.write(root), "include: '*.yml'\n")

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics; a caller without a name here is not a broken expansion", diags)
			}
			want := []string{rootFile, "b.yml"}
			if got := names(res); !equal(got, want) {
				t.Errorf("fetched files = %v, want %v: nothing is dropped when there is no caller to drop", got, want)
			}
		})
	}
}

const rootFile = ".gitlab-ci.yml"

func run(t *testing.T, root, src string) (*includeResult, errs.List) {
	t.Helper()

	return runAs(t, root, rootFile, src)
}

func runAs(t *testing.T, root, file, src string) (*includeResult, errs.List) {
	t.Helper()

	return runWith(t, root, file, src, includeOptions{})
}

func runWith(t *testing.T, root, file, src string, opts includeOptions) (*includeResult, errs.List) {
	t.Helper()

	parsed, diags := resolve.Parse(file, []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, diags)
	}
	body, diags := resolve.ExpandAnchors(file, parsed.Body, yamlutil.NewAliasBudget())
	if !diags.IsEmpty() {
		t.Fatalf("ExpandAnchors(%q) = %v, want no diagnostics", src, diags)
	}
	if opts.Loader == nil {
		opts.Loader = resolve.NewLocalLoader(root)
	}
	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	if opts.Target != nil {
		target = *opts.Target
	}

	return includeOver(t, file, body, parsed.Specs, target, opts)
}

type includeOptions struct {
	Loader      resolve.Loader
	Sink        *provenance.Builder
	MaxIncludes int
	Variables   resolve.ConfigVariables
	StrictVars  bool
	Remote      resolve.Remote
	Project     resolve.Project
	Template    resolve.Template
	FQDN        string
	Target      *gitlabver.Target
	Changes     func() *rules.Changes
	Exists      func() *rules.Exists
	Rules       []resolve.IncludeRule
	Pinned      bool
}

type includeResult struct {
	Body      yamlutil.Node
	Files     []*resolve.File
	Spec      *model.Spec
	Warnings  errs.List
	Refused   bool
	Skipped   []resolve.SkippedInclude
	Unfetched []resolve.UnfetchedInclude
	Routes    []resolve.RoutedInclude
	Includes  []resolve.IncludeNode
	Asked     []resolve.Form
	Closed    []resolve.Form
	PinnedRan bool
}

func includeOver(t *testing.T, file string, body yamlutil.Node, specs *yamlutil.SpecHeader, target gitlabver.Target, opts includeOptions) (*includeResult, errs.List) {
	t.Helper()

	st := stateOver(file, body, opts.Sink)
	st.Specs = specs
	st.Target = target
	st.Target.Limits.CIMaxIncludes = opts.MaxIncludes
	options := []resolve.IncludeOption{resolve.WithRemote(opts.Remote), resolve.WithProject(opts.Project), resolve.WithTemplate(opts.Template), resolve.WithInstanceFQDN(opts.FQDN), resolve.WithStrategies(opts.Rules)}
	if opts.Pinned {
		options = append(options, resolve.WithPinnedSources())
	}
	ph := resolve.NewIncludePhase(opts.Loader, nil, resolve.IncludeVariables{
		Collection: opts.Variables,
		Strict:     opts.StrictVars,
		Changes:    opts.Changes,
		Exists:     opts.Exists,
	}, options...)

	files, diags := resolve.RunIncludePhase(ph, st)

	return &includeResult{
		Body:      st.Body(),
		Files:     files,
		Spec:      st.Spec,
		Warnings:  st.Warnings,
		Refused:   st.Halted(),
		Skipped:   st.Skipped,
		Unfetched: st.Unfetched,
		Routes:    st.Routes,
		Includes:  st.Includes,
		Asked:     st.Asked,
		Closed:    st.StoreClosed,
		PinnedRan: st.PinnedChecked,
	}, diags
}

type spelling struct {
	name  string
	write func(root string) string
}

func rootSpellings() []spelling {
	return []spelling{
		{
			name:  "the bare name, which is what the flag defaults to",
			write: func(string) string { return rootFile },
		},
		{
			name:  "a leading ./, which is how SPEC §4.2 writes that default",
			write: func(string) string { return "./" + rootFile },
		},
		{
			name:  `a leading .\, which is what a Windows shell completes`,
			write: func(string) string { return `.\` + rootFile },
		},
		{
			name:  "the full path of the file inside the repository",
			write: func(root string) string { return filepath.Join(root, rootFile) },
		},
	}
}

func repo(t *testing.T, files map[string]string) string {
	t.Helper()

	root := filepath.Join(testfs.TempDir(t), "repo")
	if err := os.MkdirAll(root, 0o777); err != nil {
		t.Fatalf("creating the repository root: %v", err)
	}
	for rel, src := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
			t.Fatalf("writing %s: %v", rel, err)
		}
	}

	return root
}

func names(res *includeResult) []string {
	var out []string
	for _, f := range res.Files {
		out = append(out, f.Name)
	}

	return out
}

func TestIncludeInterpolatesBeforeItReadsTheIncludeBlock(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "a:\n  script: echo a\n",
	})
	const src = "spec:\n  inputs:\n    f:\n      default: /ci/a.yml\n---\n" +
		"include:\n  - local: $[[ inputs.f ]]\n"

	res, diags := run(t, root, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want the interpolated target attached", messages(diags))
	}
	if got := names(res); len(got) != 1 || got[0] != "ci/a.yml" {
		t.Fatalf("fetched %v, want ci/a.yml - the file the input names", got)
	}
	if body := res.Body.String(); !strings.Contains(body, "script: echo a") {
		t.Errorf("the merged tree is %q, want the attached file in it", body)
	}
}

func TestIncludeLeavesAHeaderlessFileLiteral(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "a:\n  script: $[[ inputs.nosuch ]]\n",
	})
	const src = "include:\n  - local: /ci/a.yml\n"

	res, diags := run(t, root, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics: a file without a header is not interpolated", messages(diags))
	}
	if body := res.Body.String(); !strings.Contains(body, "$[[ inputs.nosuch ]]") {
		t.Errorf("the merged tree is %q, want the block left as text", body)
	}
}

func TestIncludeSubstitutesIntoTheIncludedBodyBeforeTheMerge(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "spec:\n  inputs:\n    steps:\n      type: array\n      default: [x]\n---\n" +
			"a:\n  script: $[[ inputs.steps ]]\n",
	})
	const src = "include:\n  - local: /ci/a.yml\n    inputs:\n      steps: [make build, make test]\n"

	res, diags := run(t, root, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	body := res.Body.String()
	for _, want := range []string{"- make build", "- make test"} {
		if !strings.Contains(body, want) {
			t.Errorf("the merged tree is %q, want it to contain %q", body, want)
		}
	}
	if strings.Contains(body, "$[[") {
		t.Errorf("the merged tree is %q, want no block left in it", body)
	}
}

func TestIncludeCarriesTheRootDeclarationsOut(t *testing.T) {
	t.Parallel()

	root := repo(t, nil)
	const src = "spec:\n  inputs:\n    stage:\n      default: test\n---\njob:\n  stage: $[[ inputs.stage ]]\n"

	res, diags := run(t, root, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	if res.Spec == nil || res.Spec.Inputs["stage"] == nil {
		t.Fatalf("State.Spec = %v, want the declarations of the root file", res.Spec)
	}
	if body := res.Body.String(); !strings.Contains(body, "stage: test") {
		t.Errorf("the tree is %q, want the root file interpolated too", body)
	}
}
