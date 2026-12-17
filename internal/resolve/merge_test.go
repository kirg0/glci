package resolve_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestIncludeMergesTheRootOverTheIncludedFilesByKey(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "variables:\n" +
			"  WINNER: a\n" +
			"  FROM_A: a\n" +
			"production:\n" +
			"  stage: production\n" +
			"  script:\n" +
			"    - install_dependencies\n" +
			"    - deploy\n" +
			"  environment:\n" +
			"    name: production\n" +
			"    url: https://example.com\n",
		"ci/b.yml": "variables:\n" +
			"  WINNER: b\n" +
			"production:\n" +
			"  environment:\n" +
			"    name: production-b\n",
	})

	res, diags := run(t, root, "include:\n"+
		"  - local: /ci/a.yml\n"+
		"  - local: /ci/b.yml\n"+
		"variables:\n"+
		"  FROM_ROOT: root\n"+
		"production:\n"+
		"  environment:\n"+
		"    url: https://domain.com\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}

	scalars := map[string]string{
		"variables.WINNER":            "b",
		"variables.FROM_A":            "a",
		"variables.FROM_ROOT":         "root",
		"production.environment.url":  "https://domain.com",
		"production.environment.name": "production-b",
		"production.stage":            "production",
	}
	for path, want := range scalars {
		if got := text(t, res.Body, strings.Split(path, ".")...); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	wantScript := []string{"install_dependencies", "deploy"}
	if diff := cmp.Diff(wantScript, list(t, res.Body, "production", "script")); diff != "" {
		t.Errorf("production.script (-want +got):\n%s\nthe root overrides an included job by key; replacing it whole drops the script and the job never runs (ADR-0030)", diff)
	}
}

func TestIncludeReplacesSequencesWholeRatherThanMergingThem(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
		src   string
		path  []string
		want  []string
	}{
		{
			name: "the root stages: displaces the included one, it does not extend it",
			files: map[string]string{
				"ci/a.yml": "stages:\n  - build\n  - only-in-include\n  - deploy\n",
			},
			src:  "include: /ci/a.yml\nstages:\n  - build\n  - deploy\n",
			path: []string{"stages"},
			want: []string{"build", "deploy"},
		},
		{
			name: "a sequence written by two includes is the later one, not both",
			files: map[string]string{
				"ci/a.yml": "job:\n  script:\n    - echo a-1\n    - echo a-2\n",
				"ci/b.yml": "job:\n  script:\n    - echo b-1\n",
			},
			src:  "include:\n  - local: /ci/a.yml\n  - local: /ci/b.yml\n",
			path: []string{"job", "script"},
			want: []string{"echo b-1"},
		},
		{
			name: "an included sequence nobody contests survives whole",
			files: map[string]string{
				"ci/a.yml": "stages:\n  - build\n  - only-in-include\n",
			},
			src:  "include: /ci/a.yml\njob:\n  stage: build\n",
			path: []string{"stages"},
			want: []string{"build", "only-in-include"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, tt.files)

			res, diags := run(t, root, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff(tt.want, list(t, res.Body, tt.path...)); diff != "" {
				t.Errorf("%s (-want +got):\n%s", strings.Join(tt.path, "."), diff)
			}
		})
	}
}

func TestIncludeAppliesANestedIncludeBeforeTheFileThatIncludedIt(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/base.yml": "variables:\n  LAYER: base\n  ONLY_BASE: base\n",
		"ci/mid.yml":  "include: /ci/base.yml\nvariables:\n  LAYER: mid\n",
	})

	res, diags := run(t, root, "include: /ci/mid.yml\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	wantFiles := []string{"ci/base.yml", "ci/mid.yml"}
	if diff := cmp.Diff(wantFiles, names(res)); diff != "" {
		t.Errorf("fetched files (-want +got):\n%s", diff)
	}
	if got := text(t, res.Body, "variables", "LAYER"); got != "mid" {
		t.Errorf("variables.LAYER = %q, want %q: the file that wrote the include overrides what it pulled in", got, "mid")
	}
	if got := text(t, res.Body, "variables", "ONLY_BASE"); got != "base" {
		t.Errorf("variables.ONLY_BASE = %q, want %q", got, "base")
	}
}

func TestIncludeMergesAFileAttachedTwiceTwice(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "variables:\n  WINNER: a\n",
		"ci/b.yml": "variables:\n  WINNER: b\n",
	})

	res, diags := run(t, root, "include:\n  - local: /ci/a.yml\n  - local: /ci/b.yml\n  - local: /ci/a.yml\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	wantFiles := []string{"ci/a.yml", "ci/b.yml", "ci/a.yml"}
	if diff := cmp.Diff(wantFiles, names(res)); diff != "" {
		t.Errorf("fetched files (-want +got):\n%s", diff)
	}
	if got := text(t, res.Body, "variables", "WINNER"); got != "a" {
		t.Errorf("variables.WINNER = %q, want %q: the last attachment of a file wins, and a file attached twice is merged twice", got, "a")
	}
}

func TestIncludeConsumesTheIncludeKeyOnlyWhenSomethingWasAttached(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		files     map[string]string
		src       string
		wantKept  bool
		wantDiags int
	}{
		{
			name:      "a file that is not there attaches nothing, so the key stays",
			files:     map[string]string{"ci/a.yml": "a:\n  script: echo a\n"},
			src:       "include:\n  - local: ci/nosuch.yml\nroot:\n  script: echo root\n",
			wantKept:  true,
			wantDiags: 1,
		},
		{
			name:      "an expansion that matched nothing attaches nothing either",
			files:     map[string]string{"ci/a.yml": "a:\n  script: echo a\n"},
			src:       "include:\n  - local: nowhere/*.yml\nroot:\n  script: echo root\n",
			wantKept:  true,
			wantDiags: 1,
		},
		{
			name:     "one attached file consumes the key of the root",
			files:    map[string]string{"ci/a.yml": "a:\n  script: echo a\n"},
			src:      "include: /ci/a.yml\nroot:\n  script: echo root\n",
			wantKept: false,
		},
		{
			name: "the key of an included file is consumed too",
			files: map[string]string{
				"ci/a.yml": "include: /ci/b.yml\na:\n  script: echo a\n",
				"ci/b.yml": "b:\n  script: echo b\n",
			},
			src:      "include: /ci/a.yml\nroot:\n  script: echo root\n",
			wantKept: false,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, tt.files)

			res, diags := run(t, root, tt.src)

			if diags.Len() != tt.wantDiags {
				t.Fatalf("phase 3 = %v, want %d diagnostics", diags, tt.wantDiags)
			}
			if got := has(t, res.Body, "include"); got != tt.wantKept {
				t.Errorf("include: present in the merged tree = %v, want %v; the keys are %v",
					got, tt.wantKept, keysOf(t, res.Body))
			}
			if !has(t, res.Body, "root") {
				t.Errorf("merged keys = %v, want the root's own job among them", keysOf(t, res.Body))
			}
		})
	}
}

func TestIncludeReturnsTheCallerTreeItselfWhenNothingWasAttached(t *testing.T) {
	t.Parallel()

	root := repo(t, nil)
	body := phase12(t, rootFile, "include:\n  - local: ci/nosuch.yml\nroot:\n  script: echo root\n")

	res, diags := includeOver(t, rootFile, body, nil, gitlabver.Target{}, includeOptions{Loader: resolve.NewLocalLoader(root)})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want the one diagnostic about the missing file", diags)
	}
	if res.Body != body {
		t.Errorf("merged tree is a different node from the one phase 3d was handed; nothing was attached, so nothing was merged")
	}
}

func TestIncludeStopsAtCIMaxIncludes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		max      int
		files    int
		crossing string
		hint     string
	}{
		{name: "the whole budget is spent and nothing is said", max: 3, files: 3},
		{
			name: "one file too many refuses the configuration", max: 3, files: 4,
			crossing: "local: /ci/f3.yml",
			hint:     "GitLab refuses the pipeline: Maximum of 3 nested includes are allowed!",
		},
		{
			name: "everything past the line is refused once, at the first entry over it", max: 3, files: 9,
			crossing: "local: /ci/f3.yml",
			hint:     "GitLab refuses the pipeline: Maximum of 3 nested includes are allowed!",
		},
		{name: "zero takes the default of 150, which 150 files fit", max: 0, files: 150},
		{
			name: "zero takes the default of 150, which 151 files cross", max: 0, files: 151,
			crossing: "local: /ci/f150.yml",
			hint:     "GitLab refuses the pipeline: Maximum of 150 nested includes are allowed!",
		},
		{
			name: "a negative number takes the default too", max: -1, files: 151,
			crossing: "local: /ci/f150.yml",
			hint:     "GitLab refuses the pipeline: Maximum of 150 nested includes are allowed!",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root, src := chain(t, tt.files)

			res, diags := runWith(t, root, rootFile, src, includeOptions{MaxIncludes: tt.max})

			if res.Warnings.Len() != 0 {
				t.Errorf("warnings = %v, want none: past ci_max_includes is an inc.limits refusal, not a cfg.limits warning", res.Warnings)
			}
			if tt.crossing == "" {
				if !diags.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no diagnostics", diags)
				}
				if res.Refused {
					t.Error("phase 3 halted the run under the budget")
				}
				if diff := cmp.Diff(chainNames(tt.files), names(res)); diff != "" {
					t.Errorf("fetched files (-want +got):\n%s", diff)
				}

				return
			}
			wantLimitRefusal(t, diags, res, siteOf(t, rootFile, src, tt.crossing), tt.hint)
			if got := names(res); len(got) != 0 {
				t.Errorf("fetched files = %v, want none: the root level crossed the line before any of its files was loaded", got)
			}
		})
	}
}

func TestIncludeCountsEveryAttachmentOfTheSameFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})
	src := "include:\n" + strings.Repeat("  - local: /ci/a.yml\n", 4)

	res, diags := runWith(t, root, rootFile, src, includeOptions{MaxIncludes: 3})

	wantLimitRefusal(t, diags, res, nthSiteOf(t, rootFile, src, "local: /ci/a.yml", 4),
		"GitLab refuses the pipeline: Maximum of 3 nested includes are allowed!")
	if got := names(res); len(got) != 0 {
		t.Errorf("fetched files = %v, want none: one file attached four times spends four of the budget (ADR-0109, ADR-0219)", got)
	}
}

func TestIncludeSaysNothingAboutWhatItNeverLookedAt(t *testing.T) {
	t.Parallel()

	root, src := chain(t, 3, "ci/nosuch.yml")

	res, diags := runWith(t, root, rootFile, src, includeOptions{MaxIncludes: 2})

	wantLimitRefusal(t, diags, res, siteOf(t, rootFile, src, "local: /ci/f2.yml"),
		"GitLab refuses the pipeline: Maximum of 2 nested includes are allowed!")
	if res.Warnings.Len() != 0 {
		t.Errorf("warnings = %v, want none", res.Warnings)
	}
}

func TestIncludeRecordsWhereEveryMergedKeyCameFrom(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "variables:\n  FROM_A: a\n  CONTESTED: a\n",
		"ci/b.yml": "variables:\n  FROM_B: b\n  CONTESTED: b\n",
	})
	origins := provenance.NewBuilder()

	res, diags := runWith(t, root, rootFile,
		"include:\n  - local: /ci/a.yml\n  - local: /ci/b.yml\n"+
			"variables:\n  CONTESTED: root\n  FROM_ROOT: root\n",
		includeOptions{Sink: origins})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if got := text(t, res.Body, "variables", "CONTESTED"); got != "root" {
		t.Fatalf("variables.CONTESTED = %q, want %q; the origins below describe a merge that did not happen", got, "root")
	}

	cases := []struct {
		path string
		kind model.OriginKind
		file string
		line int
		col  int
	}{
		{path: "variables.FROM_A", kind: model.OriginIncludeLocal, file: "ci/a.yml", line: 2, col: 3},
		{path: "variables.FROM_B", kind: model.OriginIncludeLocal, file: "ci/b.yml", line: 2, col: 3},
		{path: "variables.FROM_ROOT", kind: model.OriginRoot, file: rootFile, line: 6, col: 3},
		{path: "variables.CONTESTED", kind: model.OriginRoot, file: rootFile, line: 5, col: 3},
	}
	for _, tt := range cases {
		got, ok := origins.Lookup(tt.path)
		if !ok {
			t.Errorf("no origin recorded for %s; provenance cannot be recomputed after the merge (ADR-0037)", tt.path)

			continue
		}
		if got.Kind != tt.kind {
			t.Errorf("%s came from %s, want %s", tt.path, got.Kind, tt.kind)
		}
		if got.Position.File != tt.file {
			t.Errorf("%s is attributed to %q, want %q - the name the repository knows the file by", tt.path, got.Position.File, tt.file)
		}
		if got.Position.Line != tt.line || got.Position.Col != tt.col {
			t.Errorf("%s is attributed to %s:%d:%d, want line %d column %d",
				tt.path, tt.file, got.Position.Line, got.Position.Col, tt.line, tt.col)
		}
	}
}

func TestIncludeMergesTheSameTreeWithoutASink(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - local: /ci/a.yml\n  - local: /ci/b.yml\nvariables:\n  CONTESTED: root\n"
	files := map[string]string{
		"ci/a.yml": "variables:\n  FROM_A: a\n  CONTESTED: a\n",
		"ci/b.yml": "variables:\n  FROM_B: b\n  CONTESTED: b\n",
	}

	withSink, diags := runWith(t, repo(t, files), rootFile, src,
		includeOptions{Sink: provenance.NewBuilder()})
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 with a sink = %v, want no diagnostics", diags)
	}
	withoutSink, diags := runWith(t, repo(t, files), rootFile, src, includeOptions{})
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 without a sink = %v, want no diagnostics", diags)
	}

	if diff := cmp.Diff(withSink.Body.String(), withoutSink.Body.String()); diff != "" {
		t.Errorf("merged tree without a sink (-with +without):\n%s", diff)
	}
}

func TestIncludeRefusesAnIncludedFileThatIsNotAMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
	}{
		{name: "sequence", body: "- one\n- two\n"},
		{name: "scalar", body: "just a string\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/a.yml": tt.body})

			res, diags := run(t, root, "include:\n  - local: /ci/a.yml\nroot:\n  script: echo root\n")

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want the single diagnostic about the document that cannot be merged", diags)
			}
			if got := diags.Errs[0].Code; got != "cfg.schema" {
				t.Errorf("code = %q, want cfg.schema - the file was found and parsed, so this is not inc.local", got)
			}
			if pos := diags.Errs[0].Pos; pos.File != "ci/a.yml" || pos.Line == 0 {
				t.Errorf("position = %+v, want ci/a.yml with a line: the document knows where it starts (ARCHITECTURE §6)", pos)
			}
			if got := names(res); len(got) != 0 {
				t.Errorf("fetched files = %v, want none: a document that cannot be merged is not attached", got)
			}
			if !has(t, res.Body, "include") {
				t.Errorf("merged tree = %v, want the include: key still there, because nothing was attached", keysOf(t, res.Body))
			}
		})
	}
}

func TestIncludeRefusesAnEmptyIncludedFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		code string
		msg  string
	}{
		{
			name: "whitespace", body: " \t\n\v\f\r\n",
			code: "inc.local", msg: `local file "ci/a.yml" is empty`,
		},
		{
			name: "zero_bytes", body: "",
			code: "inc.local", msg: `local file "ci/a.yml" is empty`,
		},
		{
			name: "false", body: "false\n",
			code: "cfg.schema", msg: `included file "ci/a.yml" holds no document: every document in it is blank`,
		},
		{
			name: "comment", body: "# nothing here any more\n",
			code: "cfg.schema", msg: `included file "ci/a.yml" holds no document: every document in it is blank`,
		},
		{
			name: "empty_mapping", body: "{}\n",
			code: "cfg.schema", msg: `included file "ci/a.yml" holds no document: every document in it is blank`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/a.yml": tt.body})

			res, diags := run(t, root, "include:\n  - local: /ci/a.yml\nroot:\n  script: echo root\n")

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want the single diagnostic about the empty file", diags)
			}
			if got := diags.Errs[0].Code; got != tt.code {
				t.Errorf("code = %q, want %q", got, tt.code)
			}
			if got := diags.Errs[0].Msg; got != tt.msg {
				t.Errorf("message = %q, want %q", got, tt.msg)
			}
			if pos := diags.Errs[0].Pos; pos.File != rootFile || pos.Line != 2 {
				t.Errorf("position = %+v, want the include: entry of %s at line 2: the empty file has no line to point at", pos, rootFile)
			}
			if !res.Refused {
				t.Error("the result is not marked refused; the server sends no merged_yaml for this configuration, so there is nothing to snapshot (ADR-0139)")
			}
		})
	}
}

func TestIncludeReadsTheRestOfTheBlockPastAnEmptyFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "", "ci/c.yml": "c:\n  script: echo c\n"})

	const src = "include:\n" +
		"  - local: /ci/a.yml\n" +
		"  - local: /ci/nosuch.yml\n" +
		"  - local: /ci/c.yml\n" +
		"root:\n  script: echo root\n"

	res, diags := run(t, root, src)

	if got, want := codes(diags), []string{"inc.local", "inc.local"}; !cmp.Equal(got, want) {
		t.Fatalf("diagnostics = %v, want %v: the empty file and the missing one, both reported in one run", diags, want)
	}
	if got, want := diags.Errs[1].Msg, `local file "ci/nosuch.yml" does not exist`; got != want {
		t.Errorf("second diagnostic = %q, want %q", got, want)
	}
	if !res.Refused {
		t.Error("the result is not marked refused; an empty include refuses the configuration whatever else the block holds")
	}
	if got := names(res); !slices.Contains(got, "ci/c.yml") {
		t.Errorf("fetched files = %v, want the entry after the empty one read too", got)
	}
}

func codes(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, e.Code)
	}

	return out
}

func TestIncludeStillReportsAMalformedEntryPastTheLimit(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/f0.yml": "f0:\n  script: echo f0\n",
		"ci/f1.yml": "f1:\n  script: echo f1\n",
		"ci/f2.yml": "f2:\n  script: echo f2\n",
	})
	const src = "include:\n" +
		"  - local: /ci/f0.yml\n" +
		"  - local: /ci/f1.yml\n" +
		"  - local: /ci/f2.yml\n" +
		"  - local: /ci/nosuch.yml\n" +
		"  - nosuchform: x\n" +
		"root:\n  script: echo root\n"

	res, diags := runWith(t, root, rootFile, src, includeOptions{MaxIncludes: 2})

	want := []string{"inc.form", "inc.limits"}
	if diff := cmp.Diff(want, codes(diags)); diff != "" {
		t.Fatalf("phase 3 codes (-want +got):\n%s\nthe shape of an entry is known without fetching it, "+
			"and the count runs over the read list: %v", diff, diags)
	}
	if got, want := diags.Errs[0].Pos, siteOf(t, rootFile, src, ": x"); got != want {
		t.Errorf("inc.form pos = %s, want %s, the colon of the entry mapping", got, want)
	}
	if got, want := diags.Errs[1].Pos, siteOf(t, rootFile, src, "local: /ci/f2.yml"); got != want {
		t.Errorf("inc.limits pos = %s, want %s, the entry that crossed the line", got, want)
	}
	if res.Warnings.Len() != 0 {
		t.Errorf("warnings = %v, want none", res.Warnings)
	}
	if !res.Refused {
		t.Error("phase 3 did not halt the run past ci_max_includes")
	}
	if got := names(res); len(got) != 0 {
		t.Errorf("fetched files = %v, want none", got)
	}
}

func chain(t *testing.T, n int, tail ...string) (root, src string) {
	t.Helper()

	files := make(map[string]string, n)
	var block strings.Builder
	block.WriteString("include:\n")
	for _, name := range chainNames(n) {
		job := strings.TrimSuffix(strings.TrimPrefix(name, "ci/"), ".yml")
		files[name] = job + ":\n  script: echo " + job + "\n"
		block.WriteString("  - local: /" + name + "\n")
	}
	for _, name := range tail {
		block.WriteString("  - local: " + name + "\n")
	}
	block.WriteString("root:\n  script: echo root\n")

	return repo(t, files), block.String()
}

func chainNames(n int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, "ci/f"+strconv.Itoa(i)+".yml")
	}

	return out
}

func phase12(t *testing.T, file, src string) yamlutil.Node {
	t.Helper()

	parsed, diags := resolve.Parse(file, []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, diags)
	}
	body, diags := resolve.ExpandAnchors(file, parsed.Body, yamlutil.NewAliasBudget())
	if !diags.IsEmpty() {
		t.Fatalf("ExpandAnchors(%q) = %v, want no diagnostics", src, diags)
	}

	return body
}

func at(t *testing.T, body yamlutil.Node, path ...string) yamlutil.Node {
	t.Helper()

	node := body
	for i, key := range path {
		entries, isMapping := yamlutil.Mapping(rootFile, node)
		if !isMapping {
			t.Fatalf("%s is not a mapping, so %s is unreachable", strings.Join(path[:i], "."), strings.Join(path, "."))
		}
		found := false
		for _, e := range entries {
			if e.Key == key {
				node, found = e.Value, true
			}
		}
		if !found {
			t.Fatalf("nothing at %s; the keys there are %v", strings.Join(path[:i+1], "."), keyNames(entries))
		}
	}

	return node
}

func text(t *testing.T, body yamlutil.Node, path ...string) string {
	t.Helper()

	s, isScalar := yamlutil.Scalar(at(t, body, path...))
	if !isScalar {
		t.Fatalf("%s is not a scalar", strings.Join(path, "."))
	}

	return s
}

func list(t *testing.T, body yamlutil.Node, path ...string) []string {
	t.Helper()

	items, isSeq := yamlutil.Sequence(at(t, body, path...))
	if !isSeq {
		t.Fatalf("%s is not a sequence", strings.Join(path, "."))
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, _ := yamlutil.Scalar(item)
		out = append(out, s)
	}

	return out
}

func has(t *testing.T, body yamlutil.Node, key string) bool {
	t.Helper()

	for _, got := range keysOf(t, body) {
		if got == key {
			return true
		}
	}

	return false
}

func keysOf(t *testing.T, body yamlutil.Node) []string {
	t.Helper()

	entries, isMapping := yamlutil.Mapping(rootFile, body)
	if !isMapping {
		t.Fatalf("the merged tree is not a mapping")
	}

	return keyNames(entries)
}

func keyNames(entries []yamlutil.Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Key)
	}

	return out
}
