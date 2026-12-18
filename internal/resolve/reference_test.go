package resolve_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

// Nested, not flattened as GitLab docs suggest: flattening is Entry::Commands, past the parity point (ADR-0121)
func TestReferenceNestsASequenceInsteadOfFlatteningIt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		src      string
		path     []string
		want     any
		wantKeys []string
	}{
		{
			name: "a reference among other items, as in testdata/resolve/extends.reference",
			src: "" +
				".snippets:\n" +
				"  script:\n" +
				"    - echo snippet-1\n" +
				"    - echo snippet-2\n" +
				"build:\n" +
				"  script:\n" +
				"    - !reference [.snippets, script]\n" +
				"    - echo build-own\n",
			path:     []string{"build", "script"},
			want:     []any{[]any{"echo snippet-1", "echo snippet-2"}, "echo build-own"},
			wantKeys: []string{".snippets", "build"},
		},
		{
			name: "a reference as the only item, as in testdata/resolve/hidden.jobs",
			src: "" +
				".referenced:\n" +
				"  script:\n" +
				"    - echo referenced\n" +
				".orphan:\n" +
				"  script:\n" +
				"    - echo orphan\n" +
				"visible:\n" +
				"  stage: test\n" +
				"  script:\n" +
				"    - !reference [.referenced, script]\n",
			path:     []string{"visible", "script"},
			want:     []any{[]any{"echo referenced"}},
			wantKeys: []string{".referenced", ".orphan", "visible"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyReferences(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
			}
			if diff := cmp.Diff(tt.want, valueAt(t, body, tt.path...)); diff != "" {
				t.Errorf("%s (-want +got):\n%s\nthe referenced sequence is nested, not spliced: flattening happens at phase 8 and after the parity point (SPEC §9.5, ADR-0121)",
					strings.Join(tt.path, "."), diff)
			}
			if diff := cmp.Diff(tt.wantKeys, keysOf(t, body)); diff != "" {
				t.Errorf("top-level keys (-want +got):\n%s\nthe referenced job is a key of merged_yaml too (testdata/resolve/hidden.jobs)", diff)
			}
		})
	}
}

func TestReferenceSubstitutesTheWholeNodeAsAValue(t *testing.T) {
	t.Parallel()

	const src = "" +
		".snippets:\n" +
		"  after_script:\n" +
		"    - echo snippet-after\n" +
		"  variables:\n" +
		"    FROM_SNIPPETS: indeed\n" +
		"    ALSO: here\n" +
		"build:\n" +
		"  after_script: !reference [.snippets, after_script]\n" +
		"  variables: !reference [.snippets, variables]\n"

	body, diags := applyReferences(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
	}
	if diff := cmp.Diff([]any{"echo snippet-after"}, valueAt(t, body, "build", "after_script")); diff != "" {
		t.Errorf("build.after_script (-want +got):\n%s", diff)
	}
	want := map[string]any{"FROM_SNIPPETS": "indeed", "ALSO": "here"}
	if diff := cmp.Diff(want, valueAt(t, body, "build", "variables")); diff != "" {
		t.Errorf("build.variables (-want +got):\n%s", diff)
	}
}

func TestReferenceWalksThePathIntoTheTarget(t *testing.T) {
	t.Parallel()

	const src = "" +
		".template:\n" +
		"  image: alpine\n" +
		"  artifacts:\n" +
		"    when: always\n" +
		"    paths:\n" +
		"      - out/\n" +
		"job:\n" +
		"  whole: !reference [.template]\n" +
		"  two: !reference [.template, artifacts]\n" +
		"  three: !reference [.template, artifacts, paths]\n"

	body, diags := applyReferences(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
	}
	cases := []struct {
		key  string
		want any
	}{
		{
			key: "whole",
			want: map[string]any{
				"image":     "alpine",
				"artifacts": map[string]any{"when": "always", "paths": []any{"out/"}},
			},
		},
		{key: "two", want: map[string]any{"when": "always", "paths": []any{"out/"}}},
		{key: "three", want: []any{"out/"}},
	}
	for _, tt := range cases {
		if diff := cmp.Diff(tt.want, valueAt(t, body, "job", tt.key)); diff != "" {
			t.Errorf("job.%s (-want +got):\n%s", tt.key, diff)
		}
	}
}

func TestReferenceSeesAKeyTheTargetOnlyHasThroughExtends(t *testing.T) {
	t.Parallel()

	const src = "" +
		".base:\n" +
		"  after_script:\n" +
		"    - echo from-base\n" +
		".target:\n" +
		"  extends: .base\n" +
		"  script:\n" +
		"    - echo target-own\n" +
		"job:\n" +
		"  after_script: !reference [.target, after_script]\n"

	extended, diags := applyExtends(t, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", messages(diags))
	}
	body, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile, extended, nil)
	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics: the key exists on .target after phase 4", messages(diags))
	}
	if diff := cmp.Diff([]any{"echo from-base"}, valueAt(t, body, "job", "after_script")); diff != "" {
		t.Errorf("job.after_script (-want +got):\n%s\nthe target is the inherited body, which is why phase 5 runs after phase 4 (SPEC §9.5)", diff)
	}

	_, alone := applyReferences(t, src)
	want := []string{`!reference [".target", "after_script"] could not be found`}
	if diff := cmp.Diff(want, messages(alone)); diff != "" {
		t.Errorf("phase 5 without phase 4 (-want +got):\n%s\nthe order of §9 is not an implementation detail of the pipeline", diff)
	}
}

func TestReferencePointsIntoAnIncludedFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/snippets.yml": ".snippets:\n  script:\n    - echo from-include\n",
	})
	const src = "" +
		"include:\n" +
		"  - local: /ci/snippets.yml\n" +
		"job:\n" +
		"  script:\n" +
		"    - !reference [.snippets, script]\n"

	res, diags := run(t, root, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want the file attached", messages(diags))
	}
	body, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile, res.Body, nil)
	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics: the target is a job of the merged tree", messages(diags))
	}
	if diff := cmp.Diff([]any{[]any{"echo from-include"}}, valueAt(t, body, "job", "script")); diff != "" {
		t.Errorf("job.script (-want +got):\n%s\na !reference crosses an include: boundary where an anchor does not (SPEC §9.5)", diff)
	}
}

func TestReferenceResolvesAChainOfReferences(t *testing.T) {
	t.Parallel()

	const src = "" +
		".a:\n" +
		"  script:\n" +
		"    - echo a\n" +
		".b:\n" +
		"  script: !reference [.a, script]\n" +
		".c:\n" +
		"  script: !reference [.b, script]\n" +
		"job:\n" +
		"  script:\n" +
		"    - !reference [.c, script]\n" +
		"    - echo own\n"

	body, diags := applyReferences(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
	}
	if diff := cmp.Diff([]any{[]any{"echo a"}, "echo own"}, valueAt(t, body, "job", "script")); diff != "" {
		t.Errorf("job.script (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]any{"echo a"}, valueAt(t, body, ".c", "script")); diff != "" {
		t.Errorf(".c.script (-want +got):\n%s", diff)
	}
	if got := body.String(); strings.Contains(got, "!reference") {
		t.Errorf("the resolved tree still holds a tag:\n%s\nphase 6 onwards has no idea what one is", got)
	}
}

// The 10 levels of GitLab docs are the script: family's, phase 8 (ADR-0122)
func TestReferenceHasNoNestingLimit(t *testing.T) {
	t.Parallel()

	const links = 15
	var src strings.Builder
	src.WriteString(".n0:\n  script:\n    - echo terminal\n")
	for i := 1; i < links; i++ {
		src.WriteString(".n" + strconv.Itoa(i) + ":\n  script: !reference [.n" + strconv.Itoa(i-1) + ", script]\n")
	}
	src.WriteString("job:\n  script: !reference [.n" + strconv.Itoa(links-1) + ", script]\n")

	body, diags := applyReferences(t, src.String())

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics: the phase has no depth limit, and the 10 that used to be written here belongs to phase 8 (ADR-0122)", messages(diags))
	}
	if diff := cmp.Diff([]any{"echo terminal"}, valueAt(t, body, "job", "script")); diff != "" {
		t.Errorf("job.script through %d links (-want +got):\n%s", links, diff)
	}
}

func TestReferenceResolvesADiamondOnce(t *testing.T) {
	t.Parallel()

	const src = "" +
		".shared:\n" +
		"  script:\n" +
		"    - echo shared\n" +
		".left:\n" +
		"  script: !reference [.shared, script]\n" +
		".right:\n" +
		"  script: !reference [.shared, script]\n" +
		"job:\n" +
		"  script:\n" +
		"    - !reference [.left, script]\n" +
		"    - !reference [.right, script]\n"

	body, diags := applyReferences(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics: two paths to one target are a diamond and not a cycle (SPEC §9.5)", messages(diags))
	}
	want := []any{[]any{"echo shared"}, []any{"echo shared"}}
	if diff := cmp.Diff(want, valueAt(t, body, "job", "script")); diff != "" {
		t.Errorf("job.script (-want +got):\n%s", diff)
	}
}

// goccy refuses a tagged key outright, so the key here only spells a reference
func TestReferenceLeavesMappingKeysAlone(t *testing.T) {
	t.Parallel()

	const src = "" +
		".a:\n" +
		"  script:\n" +
		"    - echo a\n" +
		"job:\n" +
		"  variables:\n" +
		"    \"!reference [.a, nope]\": kept\n"

	body, diags := applyReferences(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics: a key is never a tag (SPEC §9.5)", messages(diags))
	}
	if got := text(t, body, "job", "variables", "!reference [.a, nope]"); got != "kept" {
		t.Errorf("the key came back holding %q, want kept; keys are copied and not walked", got)
	}
}

func TestReferenceReportsATargetItCannotFind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		src      string
		wantMsg  string
		wantLine int
	}{
		{
			name:     "the last component names no key of the target",
			src:      ".a:\n  script:\n    - echo a\njob:\n  after_script: !reference [.a, nope]\n",
			wantMsg:  `!reference [".a", "nope"] could not be found`,
			wantLine: 5,
		},
		{
			name:     "the first component names no job",
			src:      ".a:\n  script:\n    - echo a\njob:\n  after_script: !reference [.nosuch, script]\n",
			wantMsg:  `!reference [".nosuch", "script"] could not be found`,
			wantLine: 5,
		},
		{
			name:     "a path of one component naming no job",
			src:      "job:\n  after_script: !reference [.nosuch]\n",
			wantMsg:  `!reference [".nosuch"] could not be found`,
			wantLine: 2,
		},
		{
			name:     "the path runs into a scalar halfway",
			src:      ".a:\n  image: alpine\njob:\n  after_script: !reference [.a, image, deeper]\n",
			wantMsg:  `!reference [".a", "image", "deeper"] could not be found`,
			wantLine: 4,
		},
		{
			name:     "the key is there and was written with nothing after it",
			src:      ".a:\n  script:\njob:\n  after_script: !reference [.a, script]\n",
			wantMsg:  `!reference [".a", "script"] could not be found`,
			wantLine: 4,
		},
		{
			name:     "the key is there and holds an explicit null",
			src:      ".a:\n  script: null\njob:\n  after_script: !reference [.a, script]\n",
			wantMsg:  `!reference [".a", "script"] could not be found`,
			wantLine: 4,
		},
		{
			name:     "the key is there and holds false",
			src:      ".a:\n  interruptible: false\njob:\n  x: !reference [.a, interruptible]\n",
			wantMsg:  `!reference [".a", "interruptible"] could not be found`,
			wantLine: 4,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := applyReferences(t, tt.src)

			got := onlyDiag(t, diags)
			if got.Msg != tt.wantMsg {
				t.Errorf("message = %q, want %q - the server's text, byte for byte", got.Msg, tt.wantMsg)
			}
			if got.Pos.File != rootFile || got.Pos.Line != tt.wantLine {
				t.Errorf("position = %+v, want %s line %d, where the tag is", got.Pos, rootFile, tt.wantLine)
			}
		})
	}
}

func TestReferenceLooksUpTheDocumentAsItWasWritten(t *testing.T) {
	t.Parallel()

	const target = ".base:\n  script:\n    - echo base\n"
	const mid = ".mid:\n  inner: !reference [.base]\n"

	cases := []struct {
		name    string
		src     string
		wantMsg string
	}{
		{
			name:    "the intermediate tag is declared before the job",
			src:     target + mid + "job:\n  script: !reference [.mid, inner, script]\n",
			wantMsg: `!reference [".mid", "inner", "script"] could not be found`,
		},
		{
			name:    "the intermediate tag is declared after the job",
			src:     target + "job:\n  script: !reference [.mid, inner, script]\n" + mid,
			wantMsg: `!reference [".mid", "inner", "script"] could not be found`,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := applyReferences(t, tt.src)
			if got := messages(diags); len(got) != 1 || got[0] != tt.wantMsg {
				t.Errorf("phase 5 = %v, want exactly [%q]", got, tt.wantMsg)
			}
		})
	}

	t.Run("a tag as the last component is resolved, not refused", func(t *testing.T) {
		t.Parallel()

		src := target + mid + "job:\n  whole: !reference [.mid, inner]\n"
		body, diags := applyReferences(t, src)
		if !diags.IsEmpty() {
			t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
		}
		want := map[string]any{"script": []any{"echo base"}}
		if diff := cmp.Diff(want, valueAt(t, body, "job", "whole")); diff != "" {
			t.Errorf("job.whole (-want +got):\n%s", diff)
		}
	})
}

func TestReferenceResolvesATargetThatIsEmptyButTruthy(t *testing.T) {
	t.Parallel()

	const src = "" +
		".a:\n" +
		"  empty_string: \"\"\n" +
		"  empty_sequence: []\n" +
		"  empty_mapping: {}\n" +
		"job:\n" +
		"  from_string: !reference [.a, empty_string]\n" +
		"  from_sequence: !reference [.a, empty_sequence]\n" +
		"  from_mapping: !reference [.a, empty_mapping]\n"

	body, diags := applyReferences(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics: \"\", [] and {} are truthy in Ruby and resolve normally (SPEC §9.5)", messages(diags))
	}
	cases := []struct {
		key  string
		want any
	}{
		{key: "from_string", want: ""},
		{key: "from_sequence", want: []any{}},
		{key: "from_mapping", want: map[string]any{}},
	}
	for _, tt := range cases {
		if diff := cmp.Diff(tt.want, valueAt(t, body, "job", tt.key)); diff != "" {
			t.Errorf("job.%s (-want +got):\n%s", tt.key, diff)
		}
	}
}

func TestReferenceReportsACircularChain(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		src       string
		wantOneOf []string
	}{
		{
			name:      "a job referencing its own key",
			src:       ".a:\n  script: !reference [.a, script]\njob:\n  script: !reference [.a, script]\n",
			wantOneOf: []string{`!reference [".a", "script"] is part of a circular chain`},
		},
		{
			name: "two jobs referencing each other",
			src:  ".a:\n  script: !reference [.b, script]\n.b:\n  script: !reference [.a, script]\n",
			wantOneOf: []string{
				`!reference [".a", "script"] is part of a circular chain`,
				`!reference [".b", "script"] is part of a circular chain`,
			},
		},
		{
			name: "a cycle of three",
			src:  ".a:\n  script: !reference [.b, script]\n.b:\n  script: !reference [.c, script]\n.c:\n  script: !reference [.a, script]\n",
			wantOneOf: []string{
				`!reference [".a", "script"] is part of a circular chain`,
				`!reference [".b", "script"] is part of a circular chain`,
				`!reference [".c", "script"] is part of a circular chain`,
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := applyReferences(t, tt.src)

			if diags.IsEmpty() {
				t.Fatalf("phase 5 said nothing about a cycle; the resolution of such a document either terminates with a diagnostic or does not terminate")
			}
			for _, e := range diags.Errs {
				if e.Code != "cfg.reference" {
					t.Errorf("code = %q, want cfg.reference (SPEC §5.4)", e.Code)
				}
				if !slices.Contains(tt.wantOneOf, e.Msg) {
					t.Errorf("message = %q, want one of %q - the server's text about a member of the cycle", e.Msg, tt.wantOneOf)
				}
				if e.Pos.File != rootFile || e.Pos.Line == 0 {
					t.Errorf("position = %+v, want %s with a line", e.Pos, rootFile)
				}
			}
		})
	}
}

// Measured: a tagged scalar loads as a String and prints quoted, a sequence item keeps its type
func TestReferenceReportsAnArgumentItCannotRead(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		src     string
		wantMsg string
	}{
		{
			name:    "an empty sequence",
			src:     "job:\n  script: !reference []\n",
			wantMsg: `!reference [] is not valid`,
		},
		{
			name:    "a bare scalar",
			src:     "job:\n  script: !reference str\n",
			wantMsg: `!reference "str" is not valid`,
		},
		{
			name:    "a quoted scalar",
			src:     "job:\n  script: !reference \"str\"\n",
			wantMsg: `!reference "str" is not valid`,
		},
		{
			name:    "a number written as a scalar, which the tag makes a string",
			src:     "job:\n  script: !reference 1\n",
			wantMsg: `!reference "1" is not valid`,
		},
		{
			name:    "a number written as an item, which keeps its type",
			src:     "job:\n  script: !reference [1]\n",
			wantMsg: `!reference [1] is not valid`,
		},
		{
			name:    "a number standing among strings",
			src:     "job:\n  script: !reference [.a, 1]\n",
			wantMsg: `!reference [".a", 1] is not valid`,
		},
		{
			name:    "a mapping",
			src:     "job:\n  script: !reference {b: c}\n",
			wantMsg: `!reference {"b"=>"c"} is not valid`,
		},
		{
			name:    "a string that Ruby inspects with an escaped hash and raw format and space characters",
			src:     "job:\n  script: !reference \"a#{b}\\u200B\\u00A0\"\n",
			wantMsg: "!reference \"a\\#{b}\u200b\u00a0\" is not valid",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := applyReferences(t, tt.src)

			got := onlyDiag(t, diags)
			if got.Msg != tt.wantMsg {
				t.Errorf("message = %q, want %q - the server's text, and its rendering of the argument", got.Msg, tt.wantMsg)
			}
			if got.Pos.File != rootFile || got.Pos.Line != 2 {
				t.Errorf("position = %+v, want %s line 2, where the tag is", got.Pos, rootFile)
			}
		})
	}
}

func TestReferenceChecksTheFormBeforeTheCycle(t *testing.T) {
	t.Parallel()

	t.Run("a tag whose malformed path leads back to itself", func(t *testing.T) {
		t.Parallel()

		_, diags := applyReferences(t, ".a:\n  x: !reference [.a, x, 1]\n")

		got := onlyDiag(t, diags)
		if want := `!reference [".a", "x", 1] is not valid`; got.Msg != want {
			t.Errorf("message = %q, want %q: valid? is tested before resolving? (SPEC §9.5)", got.Msg, want)
		}
	})

	t.Run("a malformed tag inside a chain of two", func(t *testing.T) {
		t.Parallel()

		_, diags := applyReferences(t, ".a:\n  x: !reference [.b, x]\n.b:\n  x: !reference [.a, x, 1]\n")

		if diags.IsEmpty() {
			t.Fatalf("phase 5 said nothing, want the malformed argument reported")
		}
		want := `!reference [".a", "x", 1] is not valid`
		if !slices.Contains(messages(diags), want) {
			t.Errorf("diagnostics = %q, want %q among them", messages(diags), want)
		}
		for _, e := range diags.Errs {
			if strings.Contains(e.Msg, "circular chain") {
				t.Errorf("message = %q: the chain is only a cycle if the malformed component is read as a path component, and it is not one", e.Msg)
			}
		}
	})
}

func TestReferenceReportsEveryDefectiveTagInOnePass(t *testing.T) {
	t.Parallel()

	body, diags := applyReferences(t, ""+
		".a:\n"+
		"  script:\n"+
		"    - echo a\n"+
		"missing:\n"+
		"  script: !reference [.a, nope]\n"+
		"malformed:\n"+
		"  script: !reference []\n"+
		"loop:\n"+
		"  script: !reference [loop, script]\n"+
		"fine:\n"+
		"  script: !reference [.a, script]\n")

	want := []string{
		`!reference [".a", "nope"] could not be found`,
		`!reference [] is not valid`,
		`!reference ["loop", "script"] is part of a circular chain`,
	}
	got := messages(diags)
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("diagnostics (-want +got):\n%s\nevery defective tag is reported in one pass (ARCHITECTURE §6, SPEC §9.5)", diff)
	}
	for _, e := range diags.Errs {
		if e.Code != "cfg.reference" {
			t.Errorf("code = %q, want cfg.reference for every diagnostic of this phase", e.Code)
		}
	}
	if diff := cmp.Diff([]any{"echo a"}, valueAt(t, body, "fine", "script")); diff != "" {
		t.Errorf("fine.script (-want +got):\n%s\na job whose neighbours are broken still gets its reference", diff)
	}
}

func TestReferenceLeavesATagItCouldNotResolveInTheTree(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "a path that leads nowhere", src: ".a:\n  script:\n    - echo a\njob:\n  script: !reference [.a, nope]\n"},
		{name: "an argument that is not a path", src: "job:\n  script: !reference []\n"},
		{name: "a tag that references itself", src: "job:\n  script: !reference [job, script]\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyReferences(t, tt.src)

			if diags.IsEmpty() {
				t.Fatalf("phase 5 = no diagnostics, want the defect reported; the case asserts what happens to the tree afterwards")
			}
			if body == nil {
				t.Fatalf("phase 5 returned no tree alongside its diagnostics; the phases after it still have to run (ARCHITECTURE §6)")
			}
			got := at(t, body, "job", "script").String()
			if !strings.Contains(got, "!reference") {
				t.Errorf("job.script = %q, want the tag left where it was: an unresolved reference is not a null", got)
			}
		})
	}
}

func TestReferenceReturnsADocumentWithoutTagsUntouched(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{
			name: "a pipeline that references nothing",
			src:  "stages:\n  - build\nbuild:\n  stage: build\n  script:\n    - echo build\n",
		},
		{
			name: "a document whose top level is a sequence",
			src:  "- one\n- two\n",
		},
		{
			name: "a document whose top level is a scalar",
			src:  "just-a-string\n",
		},
		{
			name: "a job key whose text spells the tag",
			src:  "job:\n  variables:\n    REF: \"!reference [.a, script]\"\n",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before := parseFor(t, tt.src).String()
			// Substitution alone: the first row declares stages:, which the injection would wrap (ADR-0125)
			st := stateOver(rootFile, parseFor(t, tt.src), nil)
			diags := resolve.ResolveReferences(st)
			body := st.Body()

			if !diags.IsEmpty() {
				t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
			}
			if diff := cmp.Diff(before, body.String()); diff != "" {
				t.Errorf("tree (-before +after):\n%s", diff)
			}
		})
	}
}

func TestReferenceRecordsWhereTheSubstitutedValueCameFrom(t *testing.T) {
	t.Parallel()

	const src = "" +
		".snippets:\n" +
		"  variables:\n" +
		"    FROM_TARGET: from-target\n" +
		"job:\n" +
		"  variables: !reference [.snippets, variables]\n"

	origins := provenance.NewBuilder()
	body, diags := applyReferencesWith(t, src, origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
	}
	if got := text(t, body, "job", "variables", "FROM_TARGET"); got != "from-target" {
		t.Fatalf("job.variables.FROM_TARGET = %q, want from-target; the origins below describe a substitution that did not happen", got)
	}

	under := originsUnder(origins, "job.variables")
	if len(under) == 0 {
		t.Fatalf("nothing recorded under job.variables; the builder holds %+v. Provenance cannot be recomputed after the substitution (ADR-0037)", origins.Entries())
	}
	for _, e := range under {
		if e.Origin.Kind != model.OriginReference {
			t.Errorf("%s came from %s, want %s", e.Key, e.Origin.Kind, model.OriginReference)
		}
		if e.Origin.Position.File != rootFile {
			t.Errorf("%s is attributed to %q, want %s - the file the target was written in", e.Key, e.Origin.Position.File, rootFile)
		}
		if e.Origin.Position.Line != 3 {
			t.Errorf("%s is attributed to line %d, want line 3, where the target is: the reader is sent to the value and not to the tag (SPEC §10.4)",
				e.Key, e.Origin.Position.Line)
		}
	}
}

func TestReferenceNamesTheFileTheTargetWasWrittenIn(t *testing.T) {
	t.Parallel()

	const src = "" +
		".snippets:\n" +
		"  variables:\n" +
		"    FROM_TARGET: from-target\n" +
		"job:\n" +
		"  variables: !reference [.snippets, variables]\n"

	cases := []struct {
		name     string
		seed     map[string]model.Origin
		wantFile string
		why      string
	}{
		{
			name: "a table that answers about the target",
			seed: map[string]model.Origin{
				".snippets":                       includedAtLine("ci/snippets.yml", 1),
				".snippets.variables":             includedAtLine("ci/snippets.yml", 2),
				".snippets.variables.FROM_TARGET": includedAtLine("ci/snippets.yml", 3),
			},
			wantFile: "ci/snippets.yml",
			why:      "the target came from an included file, and that is the file --explain has to name",
		},
		{
			name:     "a table with nothing about the target",
			seed:     map[string]model.Origin{"job.script": includedAtLine("ci/job.yml", 9)},
			wantFile: rootFile,
			why:      "a miss is indistinguishable from a single-file configuration, so the phase falls back to the file being resolved",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			origins := provenance.NewBuilder()
			for path, o := range tt.seed {
				origins.Record(path, o)
			}

			_, diags := applyReferencesWith(t, src, origins)
			if !diags.IsEmpty() {
				t.Fatalf("phase 5 = %v, want no diagnostics", messages(diags))
			}

			under := originsUnder(origins, "job.variables")
			if len(under) == 0 {
				t.Fatalf("nothing recorded under job.variables; the builder holds %+v", origins.Entries())
			}
			for _, e := range under {
				if e.Origin.Kind != model.OriginReference {
					t.Errorf("%s came from %s, want %s", e.Key, e.Origin.Kind, model.OriginReference)
				}
				if e.Origin.Position.File != tt.wantFile {
					t.Errorf("%s is attributed to %q, want %q: %s", e.Key, e.Origin.Position.File, tt.wantFile, tt.why)
				}
			}
		})
	}
}

func TestReferenceResolvesTheSameTreeWithoutASink(t *testing.T) {
	t.Parallel()

	const src = "" +
		".a:\n" +
		"  script:\n" +
		"    - echo a\n" +
		".b:\n" +
		"  script: !reference [.a, script]\n" +
		"job:\n" +
		"  script:\n" +
		"    - !reference [.b, script]\n" +
		"    - echo own\n"

	withSink, diags := applyReferencesWith(t, src, provenance.NewBuilder())
	if !diags.IsEmpty() {
		t.Fatalf("phase 5 with a sink = %v, want no diagnostics", messages(diags))
	}
	withoutSink, diags := applyReferencesWith(t, src, nil)
	if !diags.IsEmpty() {
		t.Fatalf("phase 5 without a sink = %v, want no diagnostics", messages(diags))
	}

	if diff := cmp.Diff(withSink.String(), withoutSink.String()); diff != "" {
		t.Errorf("resolved tree without a sink (-with +without):\n%s", diff)
	}
}

func applyReferences(t *testing.T, src string) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyReferencesWith(t, src, nil)
}

func applyReferencesWith(t *testing.T, src string, origins *provenance.Builder) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyPhase(t, resolve.NewReferencePhase(), rootFile, parseFor(t, src), origins)
}

func valueAt(t *testing.T, body yamlutil.Node, path ...string) any {
	t.Helper()

	v, ok := yamlutil.Value(at(t, body, path...))
	if !ok {
		t.Fatalf("%s could not be decoded; it is %s", strings.Join(path, "."), at(t, body, path...).String())
	}

	return v
}

func onlyDiag(t *testing.T, diags errs.List) errs.Error {
	t.Helper()

	if diags.Len() != 1 {
		t.Fatalf("phase 5 = %q, want exactly one diagnostic: one defective tag is one defect", messages(diags))
	}
	got := diags.Errs[0]
	if got.Code != "cfg.reference" {
		t.Errorf("code = %q, want cfg.reference (SPEC §5.4)", got.Code)
	}

	return got
}

func originsUnder(b *provenance.Builder, path string) []provenance.EntryWithKey {
	var out []provenance.EntryWithKey
	for _, e := range b.Entries() {
		if e.Key == path || strings.HasPrefix(e.Key, path+".") || strings.HasPrefix(e.Key, path+"[") {
			out = append(out, e)
		}
	}

	return out
}

func includedAtLine(file string, line int) model.Origin {
	return model.Origin{Kind: model.OriginIncludeLocal, Position: model.Position{File: file, Line: line, Col: 1}}
}
