package resolve_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/yamlutil"
)

func TestExtendsReplacesASequenceRatherThanAppendingToIt(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".parent:\n"+
		"  script:\n"+
		"    - echo x\n"+
		"    - echo y\n"+
		"  before_script:\n"+
		"    - echo before\n"+
		"job:\n"+
		"  extends: .parent\n"+
		"  script:\n"+
		"    - echo a\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{"echo a"}, list(t, body, "job", "script")); diff != "" {
		t.Errorf("job.script (-want +got):\n%s\nsequences are replaced whole and never appended to (SPEC §9.4, ADR-0030)", diff)
	}
	if diff := cmp.Diff([]string{"echo before"}, list(t, body, "job", "before_script")); diff != "" {
		t.Errorf("job.before_script (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"echo x", "echo y"}, list(t, body, ".parent", "script")); diff != "" {
		t.Errorf(".parent.script (-want +got):\n%s\nthe parent is a job of the pipeline too and the merge must not rewrite it", diff)
	}
}

func TestExtendsMergesMappingsKeyByKey(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".parent:\n"+
		"  variables:\n"+
		"    FROM_PARENT: parent\n"+
		"    CONTESTED: parent\n"+
		"job:\n"+
		"  extends: .parent\n"+
		"  variables:\n"+
		"    FROM_JOB: job\n"+
		"    CONTESTED: job\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	want := map[string]string{
		"job.variables.FROM_PARENT": "parent",
		"job.variables.FROM_JOB":    "job",
		"job.variables.CONTESTED":   "job",
	}
	for path, value := range want {
		if got := text(t, body, strings.Split(path, ".")...); got != value {
			t.Errorf("%s = %q, want %q; mappings merge by key and the heir wins the keys it wrote (SPEC §9.4)", path, got, value)
		}
	}
}

func TestExtendsFlattensAChainOfSeveralLevels(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".a:\n"+
		"  image: from-a\n"+
		"  stage: from-a\n"+
		"  variables:\n"+
		"    LEVEL: a\n"+
		"    ONLY_A: a\n"+
		".b:\n"+
		"  extends: .a\n"+
		"  stage: from-b\n"+
		"  variables:\n"+
		"    LEVEL: b\n"+
		"    ONLY_B: b\n"+
		".c:\n"+
		"  extends: .b\n"+
		"  variables:\n"+
		"    LEVEL: c\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	want := []struct {
		path []string
		want string
	}{
		{path: []string{".c", "image"}, want: "from-a"},
		{path: []string{".c", "stage"}, want: "from-b"},
		{path: []string{".c", "variables", "LEVEL"}, want: "c"},
		{path: []string{".c", "variables", "ONLY_A"}, want: "a"},
		{path: []string{".c", "variables", "ONLY_B"}, want: "b"},
		{path: []string{".b", "image"}, want: "from-a"},
		{path: []string{".b", "stage"}, want: "from-b"},
		{path: []string{".b", "variables", "LEVEL"}, want: "b"},
		{path: []string{".b", "variables", "ONLY_A"}, want: "a"},
	}
	for _, tt := range want {
		if got := text(t, body, tt.path...); got != tt.want {
			t.Errorf("%s = %q, want %q", strings.Join(tt.path, "."), got, tt.want)
		}
	}
}

func TestExtendsRanksTheNamesOfAListLeftToRight(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".a:\n"+
		"  image: from-a\n"+
		"  stage: from-a\n"+
		"  only_a: a\n"+
		".b:\n"+
		"  image: from-b\n"+
		"  stage: from-b\n"+
		"  only_b: b\n"+
		"job:\n"+
		"  extends:\n"+
		"    - .a\n"+
		"    - .b\n"+
		"  stage: from-job\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	want := map[string]string{
		"image":  "from-b",
		"stage":  "from-job",
		"only_a": "a",
		"only_b": "b",
	}
	for key, value := range want {
		if got := text(t, body, "job", key); got != value {
			t.Errorf("job.%s = %q, want %q; extends: [a, b] ranks job > b > a (SPEC §9.4)", key, got, value)
		}
	}
}

func TestExtendsInheritsFromAHiddenJobAndLeavesItInTheTree(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".base:\n"+
		"  image: alpine\n"+
		"  script:\n"+
		"    - echo base\n"+
		".orphan:\n"+
		"  script:\n"+
		"    - echo orphan\n"+
		"job:\n"+
		"  extends: .base\n"+
		"  stage: test\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	if got := text(t, body, "job", "image"); got != "alpine" {
		t.Errorf("job.image = %q, want alpine: a hidden job is a legal parent (SPEC §9.4)", got)
	}
	wantKeys := []string{".base", ".orphan", "job"}
	if diff := cmp.Diff(wantKeys, keysOf(t, body)); diff != "" {
		t.Errorf("top-level keys (-want +got):\n%s\nhidden jobs are dropped at phase 8, not here (testdata/resolve/hidden.jobs)", diff)
	}
	if got := text(t, body, ".base", "image"); got != "alpine" {
		t.Errorf(".base.image = %q, want alpine: the parent survives being inherited from", got)
	}
}

func TestExtendsLeavesTheExtendsKeyInTheHeir(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".base:\n"+
		"  image: alpine\n"+
		"job:\n"+
		"  extends: .base\n"+
		"  stage: test\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	if got := text(t, body, "job", "extends"); got != ".base" {
		t.Errorf("job.extends = %q, want %q: the key survives the phase (testdata/resolve/extends.reference)", got, ".base")
	}
}

func TestExtendsLeavesAReferenceTagForPhaseFive(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".snippets:\n"+
		"  after_script:\n"+
		"    - echo snippet-after\n"+
		".base:\n"+
		"  after_script: !reference [.snippets, after_script]\n"+
		"job:\n"+
		"  extends: .base\n"+
		"  stage: test\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	got := at(t, body, "job", "after_script").String()
	if !strings.Contains(got, "!reference") {
		t.Errorf("job.after_script = %q, want the !reference tag intact: phase 5 runs after phase 4 (SPEC §9)", got)
	}
	if !strings.Contains(got, ".snippets") {
		t.Errorf("job.after_script = %q, want the target of the reference carried with it", got)
	}
}

func TestExtendsReportsACycleWithTheChainInTheHint(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		src       string
		wantMsg   string
		wantChain []string
	}{
		{
			name:      "two jobs extending each other",
			src:       "a:\n  extends: b\nb:\n  extends: a\n",
			wantMsg:   "a: circular dependency detected in `extends`",
			wantChain: []string{"a", "b", "a"},
		},
		{
			name:      "a job extending itself",
			src:       "a:\n  extends: a\n",
			wantMsg:   "a: circular dependency detected in `extends`",
			wantChain: []string{"a", "a"},
		},
		{
			name:      "a cycle of three",
			src:       "a:\n  extends: b\nb:\n  extends: c\nc:\n  extends: a\n",
			wantMsg:   "a: circular dependency detected in `extends`",
			wantChain: []string{"a", "b", "c", "a"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := applyExtends(t, tt.src)

			if diags.Len() != 1 {
				t.Fatalf("phase 4 = %v, want exactly one diagnostic about the cycle", diags)
			}
			got := diags.Errs[0]
			if got.Code != "cfg.extends" {
				t.Errorf("code = %q, want cfg.extends (SPEC §5.4)", got.Code)
			}
			if got.Msg != tt.wantMsg {
				t.Errorf("message = %q, want %q - the server's text, byte for byte", got.Msg, tt.wantMsg)
			}
			if got.Pos.File != rootFile || got.Pos.Line == 0 {
				t.Errorf("position = %+v, want %s with a line", got.Pos, rootFile)
			}
			if got.Hint == "" {
				t.Fatalf("hint is empty, want the inheritance chain: SPEC §9.4 asks for it to be printed")
			}
			if diff := cmp.Diff(tt.wantChain, chainOf(got.Hint)); diff != "" {
				t.Errorf("chain in the hint %q (-want +got):\n%s", got.Hint, diff)
			}
		})
	}
}

func TestExtendsCountsTheChainAndNotTheOrderOfDeclaration(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		nodes   int
		tail    chainTail
		wantMsg string
	}{
		{
			name:  "a job and five ancestors",
			nodes: 6,
			tail:  plainTail,
		},
		{
			name:  "twelve nodes ending in a plain template: nobody measures the twelfth",
			nodes: 12,
			tail:  plainTail,
		},
		{
			name:    "twelve nodes ending in an empty extends: the twelfth measures itself",
			nodes:   12,
			tail:    emptyListTail,
			wantMsg: "n11: nesting too deep in `extends`",
		},
		{
			name:    "the same, written as an extends: key with nothing after it",
			nodes:   12,
			tail:    emptyValueTail,
			wantMsg: "n11: nesting too deep in `extends`",
		},
		{
			name:  "eleven nodes ending in an empty extends: is the last chain that fits",
			nodes: 11,
			tail:  emptyListTail,
		},
		{
			name:    "thirteen nodes: the twelfth is named, not the last",
			nodes:   13,
			tail:    plainTail,
			wantMsg: "n11: nesting too deep in `extends`",
		},
		{
			name:    "far past the ceiling, still one diagnostic and still the twelfth node",
			nodes:   20,
			tail:    plainTail,
			wantMsg: "n11: nesting too deep in `extends`",
		},
	}

	for _, tt := range cases {
		for _, order := range []string{"heir first", "chain root first"} {
			t.Run(tt.name+", "+order, func(t *testing.T) {
				t.Parallel()

				body, diags := applyExtends(t, depthChain(tt.nodes, tt.tail, order == "chain root first"))

				if tt.wantMsg == "" {
					if !diags.IsEmpty() {
						t.Fatalf("phase 4 = %v, want no diagnostics: no node of this chain both holds an extends: key and stands twelfth or deeper", diags)
					}
					if got := text(t, body, "n0", "script"); got != "echo terminal" {
						t.Errorf("n0.script = %q, want the key of the base %d hops up", got, tt.nodes-1)
					}

					return
				}

				if diags.Len() != 1 {
					t.Fatalf("phase 4 = %v, want exactly one diagnostic: one chain that is too long is one defect", diags)
				}
				got := diags.Errs[0]
				if got.Code != "cfg.extends" {
					t.Errorf("code = %q, want cfg.extends", got.Code)
				}
				if got.Msg != tt.wantMsg {
					t.Errorf("message = %q, want %q - the server's text, and the first node whose ancestors pass the ceiling", got.Msg, tt.wantMsg)
				}
				if got.Pos.File != rootFile || got.Pos.Line == 0 {
					t.Errorf("position = %+v, want %s with a line", got.Pos, rootFile)
				}
				if diff := cmp.Diff(depthChainNames(12), chainOf(got.Hint)); diff != "" {
					t.Errorf("chain in the hint %q (-want +got):\n%s", got.Hint, diff)
				}
			})
		}
	}
}

func TestExtendsGivesTheSameAnswerWhicheverOrderTheChainIsDeclared(t *testing.T) {
	t.Parallel()

	tails := map[string]chainTail{
		"a plain template":                plainTail,
		"an empty extends: on the tail":   emptyListTail,
		"an empty extends: value on tail": emptyValueTail,
	}

	for name, tail := range tails {
		for _, nodes := range []int{10, 11, 12, 13} {
			t.Run(strconv.Itoa(nodes)+" nodes ending in "+name, func(t *testing.T) {
				t.Parallel()

				_, down := applyExtends(t, depthChain(nodes, tail, false))
				_, up := applyExtends(t, depthChain(nodes, tail, true))

				if diff := cmp.Diff(messages(down), messages(up)); diff != "" {
					t.Errorf("diagnostics (-heir first +chain root first):\n%s\nthe order a file lists its jobs in is not a property of the pipeline", diff)
				}
			})
		}
	}
}

func TestExtendsMeasuresTheLongestPathToANode(t *testing.T) {
	t.Parallel()

	var src strings.Builder
	for i := range 11 {
		src.WriteString("c" + strconv.Itoa(i) + ":\n  extends: c" + strconv.Itoa(i+1) + "\n")
	}
	src.WriteString("c11:\n  script: echo terminal\n")
	src.WriteString("d:\n  extends: [c11, c0]\n")

	_, diags := applyExtends(t, src.String())

	want := []string{"c10: nesting too deep in `extends`"}
	if diff := cmp.Diff(want, messages(diags)); diff != "" {
		t.Errorf("diagnostics (-want +got):\n%s\nthe depth of a node is the longest path that reaches it, not the first one walked", diff)
	}
}

func TestExtendsCountsABranchAndNotTheLengthOfTheList(t *testing.T) {
	t.Parallel()

	var src strings.Builder
	const depth = 6
	for i := range depth {
		n := strconv.Itoa(i)
		src.WriteString("b" + n + ":\n")
		src.WriteString("  extends: [b" + strconv.Itoa(i+1) + ", .side" + n + "a, .side" + n + "b]\n")
		src.WriteString("  own" + n + ": " + n + "\n")
	}
	src.WriteString("b" + strconv.Itoa(depth) + ":\n  script: echo terminal\n")
	for i := range depth {
		n := strconv.Itoa(i)
		src.WriteString(".side" + n + "a:\n  side" + n + "a: branch" + n + "a\n")
		src.WriteString(".side" + n + "b:\n  side" + n + "b: branch" + n + "b\n")
	}

	body, diags := applyExtends(t, src.String())

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics: %d hops with three names each is %d levels, not %d (ADR-0119)", diags, depth, depth, depth*3)
	}
	if got := text(t, body, "b0", "script"); got != "echo terminal" {
		t.Errorf("b0.script = %q, want the terminal base's key at the bottom of the chain", got)
	}
	for i := range depth {
		n := strconv.Itoa(i)
		if got, want := text(t, body, "b0", "side"+n+"a"), "branch"+n+"a"; got != want {
			t.Errorf("b0.side%sa = %q, want the branch of level %s merged in", n, got, n)
		}
	}
}

func TestExtendsReportsNamesItCannotFind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		src     string
		wantMsg string
	}{
		{
			name:    "one name",
			src:     "job:\n  extends: .nowhere\n",
			wantMsg: "job: unknown keys in `extends` (.nowhere)",
		},
		{
			name:    "two names, joined by a comma and a space, unquoted",
			src:     "job:\n  extends: [.nowhere, .neither]\n",
			wantMsg: "job: unknown keys in `extends` (.nowhere, .neither)",
		},
		{
			name:    "the names that are there are not listed with the ones that are not",
			src:     ".base:\n  image: alpine\njob:\n  extends: [.base, .nowhere]\n",
			wantMsg: "job: unknown keys in `extends` (.nowhere)",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := applyExtends(t, tt.src)

			if diags.Len() != 1 {
				t.Fatalf("phase 4 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "cfg.extends" {
				t.Errorf("code = %q, want cfg.extends", got.Code)
			}
			if got.Msg != tt.wantMsg {
				t.Errorf("message = %q, want %q", got.Msg, tt.wantMsg)
			}
			if got.Pos.File != rootFile || got.Pos.Line == 0 {
				t.Errorf("position = %+v, want %s with a line", got.Pos, rootFile)
			}
		})
	}
}

func TestExtendsRefusesABaseThatIsNotAMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		src     string
		wantMsg string
	}{
		{
			name:    "a sequence at the top level",
			src:     "stages:\n  - build\njob:\n  extends: stages\n",
			wantMsg: "job: invalid base hashes in `extends` (stages)",
		},
		{
			name:    "a scalar at the top level",
			src:     "image: alpine\njob:\n  extends: image\n",
			wantMsg: "job: invalid base hashes in `extends` (image)",
		},
		{
			name:    "unknown is reported before invalid, as on the server",
			src:     "stages:\n  - build\njob:\n  extends: [stages, .nowhere]\n",
			wantMsg: "job: unknown keys in `extends` (.nowhere)",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := applyExtends(t, tt.src)

			if diags.Len() != 1 {
				t.Fatalf("phase 4 = %v, want exactly one diagnostic", diags)
			}
			if got := diags.Errs[0]; got.Code != "cfg.extends" || got.Msg != tt.wantMsg {
				t.Errorf("diagnostic = %s: %q, want cfg.extends: %q", got.Code, got.Msg, tt.wantMsg)
			}
		})
	}
}

func TestExtendsReportsEveryOffendingJobInOnePass(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		"stages:\n"+
		"  - build\n"+
		".base:\n"+
		"  image: alpine\n"+
		"first:\n"+
		"  extends: .nowhere\n"+
		"second:\n"+
		"  extends: stages\n"+
		"third:\n"+
		"  extends: third\n"+
		"fine:\n"+
		"  extends: .base\n")

	want := []string{
		"first: unknown keys in `extends` (.nowhere)",
		"second: invalid base hashes in `extends` (stages)",
		"third: circular dependency detected in `extends`",
	}
	if diff := cmp.Diff(want, messages(diags)); diff != "" {
		t.Errorf("diagnostics (-want +got):\n%s\nevery offending job is reported in one pass (ARCHITECTURE §6)", diff)
	}
	if got := text(t, body, "fine", "image"); got != "alpine" {
		t.Errorf("fine.image = %q, want alpine: a job whose neighbours are broken still inherits", got)
	}
}

func TestExtendsAcceptsAnExtendsKeyThatNamesNobody(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "an empty value", src: "job:\n  extends:\n  script: echo\n"},
		{name: "an empty sequence", src: "job:\n  extends: []\n  script: echo\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before := parseFor(t, tt.src).String()
			body, diags := applyExtends(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 4 = %v, want no diagnostics: extends: naming nobody is a no-op", diags)
			}
			if diff := cmp.Diff(before, body.String()); diff != "" {
				t.Errorf("tree (-before +after):\n%s", diff)
			}
		})
	}
}

func TestExtendsReturnsADocumentWithoutExtendsUntouched(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{
			name: "a pipeline nobody inherits in",
			src:  "stages:\n  - build\nbuild:\n  stage: build\n  script:\n    - echo build\n",
		},
		{
			name: "a document whose top level is a sequence",
			src:  "- one\n- two\n",
		},
		{
			name: "a job key spelled like the phase but nested deeper",
			src:  "job:\n  variables:\n    extends: not-a-key-of-this-phase\n",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before := parseFor(t, tt.src).String()
			body, diags := applyExtends(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 4 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff(before, body.String()); diff != "" {
				t.Errorf("tree (-before +after):\n%s", diff)
			}
		})
	}
}

// Reads like a bug and is the server's: extendable.rb walks each_key, default: included (ADR-0119)
func TestExtendsWalksEveryTopLevelMappingIncludingDefault(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".base:\n"+
		"  image: alpine\n"+
		"  before_script:\n"+
		"    - echo base\n"+
		"default:\n"+
		"  extends: .base\n"+
		"  after_script:\n"+
		"    - echo default\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	if got := text(t, body, "default", "image"); got != "alpine" {
		t.Errorf("default.image = %q, want alpine: extendable.rb walks every top-level key, reserved names included", got)
	}
	if diff := cmp.Diff([]string{"echo base"}, list(t, body, "default", "before_script")); diff != "" {
		t.Errorf("default.before_script (-want +got):\n%s", diff)
	}
}

func TestExtendsMergesADiamondOnce(t *testing.T) {
	t.Parallel()

	body, diags := applyExtends(t, ""+
		".a:\n"+
		"  image: from-a\n"+
		"  variables:\n"+
		"    FROM_A: a\n"+
		".b:\n"+
		"  extends: .a\n"+
		"  variables:\n"+
		"    FROM_B: b\n"+
		".c:\n"+
		"  extends: .a\n"+
		"  variables:\n"+
		"    FROM_C: c\n"+
		"d:\n"+
		"  extends:\n"+
		"    - .b\n"+
		"    - .c\n")

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	want := map[string]string{
		"d.image":            "from-a",
		"d.variables.FROM_A": "a",
		"d.variables.FROM_B": "b",
		"d.variables.FROM_C": "c",
	}
	for path, value := range want {
		if got := text(t, body, strings.Split(path, ".")...); got != value {
			t.Errorf("%s = %q, want %q", path, got, value)
		}
	}
}

func TestExtendsRecordsWhereAnInheritedKeyCameFrom(t *testing.T) {
	t.Parallel()

	origins := provenance.NewBuilder()
	base := model.Origin{Kind: model.OriginIncludeLocal, Position: model.Position{File: "ci/base.yml", Line: 1, Col: 1}}
	own := model.Origin{Kind: model.OriginIncludeLocal, Position: model.Position{File: "ci/job.yml", Line: 4, Col: 3}}
	origins.Record(".base", base)
	origins.Record("job.script", own)

	body, diags := applyExtendsWith(t, ""+
		".base:\n"+
		"  image: alpine\n"+
		"  variables:\n"+
		"    FROM_BASE: base\n"+
		"job:\n"+
		"  extends: .base\n"+
		"  script: echo own\n",
		origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 4 = %v, want no diagnostics", diags)
	}
	if got := text(t, body, "job", "image"); got != "alpine" {
		t.Fatalf("job.image = %q, want alpine; the origins below describe a merge that did not happen", got)
	}

	inherited := []struct {
		path string
		line int
		col  int
	}{
		{path: "job.image", line: 2, col: 3},
		{path: "job.variables.FROM_BASE", line: 4, col: 5},
	}
	for _, tt := range inherited {
		got, ok := origins.Lookup(tt.path)
		if !ok {
			t.Errorf("no origin recorded for %s; provenance cannot be recomputed after the merge (ADR-0037)", tt.path)

			continue
		}
		if got.Kind != model.OriginExtend {
			t.Errorf("%s came from %s, want %s", tt.path, got.Kind, model.OriginExtend)
		}
		if got.Position.File != "ci/base.yml" {
			t.Errorf("%s is attributed to %q, want ci/base.yml - the file the parent was written in", tt.path, got.Position.File)
		}
		if got.Position.Line != tt.line || got.Position.Col != tt.col {
			t.Errorf("%s is attributed to line %d column %d, want line %d column %d",
				tt.path, got.Position.Line, got.Position.Col, tt.line, tt.col)
		}
	}

	got, ok := origins.Lookup("job.script")
	if !ok {
		t.Fatalf("the origin of job.script disappeared; phase 4 records what it merged and touches nothing else")
	}
	if got != own {
		t.Errorf("job.script = %+v, want %+v: a key the job wrote itself did not arrive through extends:", got, own)
	}
}

func TestExtendsMergesTheSameTreeWithoutASink(t *testing.T) {
	t.Parallel()

	const src = ".a:\n  image: from-a\n.b:\n  extends: .a\n  stage: from-b\njob:\n  extends: .b\n  script: echo own\n"

	withSink, diags := applyExtendsWith(t, src, provenance.NewBuilder())
	if !diags.IsEmpty() {
		t.Fatalf("phase 4 with a sink = %v, want no diagnostics", diags)
	}
	withoutSink, diags := applyExtendsWith(t, src, nil)
	if !diags.IsEmpty() {
		t.Fatalf("phase 4 without a sink = %v, want no diagnostics", diags)
	}

	if diff := cmp.Diff(withSink.String(), withoutSink.String()); diff != "" {
		t.Errorf("merged tree without a sink (-with +without):\n%s", diff)
	}
}

// Pins a deliberate wrong answer: with no record for the parent, an included parent is attributed to the current file
func TestExtendsAttributesToTheCurrentFileWhenTheTableCannotAnswer(t *testing.T) {
	t.Parallel()

	const src = ".base:\n  image: alpine\njob:\n  extends: .base\n  script: echo own\n"

	cases := []struct {
		name     string
		build    func() (*provenance.Builder, func(string) (model.Origin, bool))
		wantFile string
		why      string
	}{
		{
			name: "a table with no entry for the parent",
			build: func() (*provenance.Builder, func(string) (model.Origin, bool)) {
				origins := provenance.NewBuilder()
				origins.Record("job.script", model.Origin{
					Kind:     model.OriginIncludeLocal,
					Position: model.Position{File: "ci/job.yml", Line: 5, Col: 3},
				})

				return origins, origins.Lookup
			},
			wantFile: rootFile,
			why:      "the lookup misses, and a miss is indistinguishable from a single-file configuration, so the phase falls back to the file being resolved",
		},
		{
			name: "a table that answers about the parent",
			build: func() (*provenance.Builder, func(string) (model.Origin, bool)) {
				origins := provenance.NewBuilder()
				origins.Record(".base", model.Origin{
					Kind:     model.OriginIncludeLocal,
					Position: model.Position{File: "ci/base.yml", Line: 1, Col: 1},
				})

				return origins, origins.Lookup
			},
			wantFile: "ci/base.yml",
			why:      "the table answers about the parent, and that answer is the one --explain needs",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sink, recorded := tt.build()
			body, diags := applyExtendsWith(t, src, sink)

			if !diags.IsEmpty() {
				t.Fatalf("phase 4 = %v, want no diagnostics", diags)
			}
			if got := text(t, body, "job", "image"); got != "alpine" {
				t.Fatalf("job.image = %q, want alpine; the origin below describes a merge that did not happen", got)
			}

			got, ok := recorded("job.image")
			if !ok {
				t.Fatalf("no origin recorded for job.image; the sink is written to whether or not it can be read back (ADR-0037)")
			}
			if got.Kind != model.OriginExtend {
				t.Errorf("job.image came from %s, want %s", got.Kind, model.OriginExtend)
			}
			if got.Position.File != tt.wantFile {
				t.Errorf("job.image is attributed to %q, want %q: %s", got.Position.File, tt.wantFile, tt.why)
			}
			if got.Position.Line != 2 || got.Position.Col != 3 {
				t.Errorf("job.image is attributed to line %d column %d, want line 2 column 3: only the file degrades, the position is the parent node's own",
					got.Position.Line, got.Position.Col)
			}
		})
	}
}

// Marks a debt, not approval: GitLab refuses these documents, and the type of extends: is phase 8's to judge
func TestExtendsPassesANonScalarExtendsOnToPhaseEight(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		src       string
		unchanged bool
		inherited string
	}{
		{
			name:      "a sequence holding a mapping",
			src:       ".base:\n  image: alpine\njob:\n  extends:\n    - a: 1\n  script: echo own\n",
			unchanged: true,
		},
		{
			name:      "extends: whose value is a mapping",
			src:       ".base:\n  image: alpine\njob:\n  extends:\n    a: 1\n  script: echo own\n",
			unchanged: true,
		},
		{
			name:      "a mapping standing among the names",
			src:       ".base:\n  image: alpine\njob:\n  extends:\n    - .base\n    - a: 1\n  script: echo own\n",
			inherited: "alpine",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before := parseFor(t, tt.src).String()
			body, diags := applyExtends(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 4 = %v, want no diagnostics today: the type of extends: is phase 8's to judge (SPEC §5.4, cfg.schema), and a diagnostic here means the debt above was paid one phase early, which is one dictionary too many (ARCHITECTURE §4)", diags)
			}
			if tt.unchanged {
				if diff := cmp.Diff(before, body.String()); diff != "" {
					t.Errorf("tree (-before +after):\n%s\nnothing here names a parent, so nothing is merged and no parent called %q is invented", diff, "")
				}
			}
			if tt.inherited != "" {
				if got := text(t, body, "job", "image"); got != tt.inherited {
					t.Errorf("job.image = %q, want %q: the scalar name of the list is applied and the item that is not one is dropped in silence", got, tt.inherited)
				}
			}
		})
	}
}

func applyExtends(t *testing.T, src string) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyExtendsWith(t, src, nil)
}

func applyExtendsWith(t *testing.T, src string, origins *provenance.Builder) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyPhase(t, resolve.NewExtendsPhase(), rootFile, parseFor(t, src), origins)
}

func parseFor(t *testing.T, src string) yamlutil.Node {
	t.Helper()

	parsed, diags := resolve.Parse(rootFile, []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, diags)
	}

	return parsed.Body
}

type chainTail int

const (
	plainTail chainTail = iota
	emptyListTail
	emptyValueTail
)

func depthChain(nodes int, tail chainTail, reverse bool) string {
	jobs := make([]string, 0, nodes)
	for i := range nodes - 1 {
		jobs = append(jobs, "n"+strconv.Itoa(i)+":\n  extends: n"+strconv.Itoa(i+1)+"\n  own"+strconv.Itoa(i)+": "+strconv.Itoa(i)+"\n")
	}

	last := "n" + strconv.Itoa(nodes-1) + ":\n"
	switch tail {
	case emptyListTail:
		last += "  extends: []\n"
	case emptyValueTail:
		last += "  extends:\n"
	case plainTail:
	}
	jobs = append(jobs, last+"  script: echo terminal\n")

	if reverse {
		for i, j := 0, len(jobs)-1; i < j; i, j = i+1, j-1 {
			jobs[i], jobs[j] = jobs[j], jobs[i]
		}
	}

	return strings.Join(jobs, "")
}

func depthChainNames(n int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, "n"+strconv.Itoa(i))
	}

	return out
}

func chainOf(hint string) []string {
	_, arrow, found := strings.Cut(hint, ":")
	if !found {
		return nil
	}
	out := strings.Split(arrow, "->")
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}

	return out
}
