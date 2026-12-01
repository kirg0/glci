package resolve_test

// Tables, not goldens: the oracle answers the tree before phase 6 (ADR-0016, testdata/resolve/README.md)

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/schema"
	"github.com/kiril/glci/internal/yamlutil"
)

// Written out, not read from the dictionary: a list copied from the code under test ratifies it
func inheritableKeys() []string {
	return []string{
		"after_script",
		"artifacts",
		"before_script",
		"cache",
		"hooks",
		"id_tokens",
		"image",
		"interruptible",
		"retry",
		"services",
		"tags",
		"timeout",
	}
}

func TestTheInheritableKeysAreTheTwelveOfSpecNineSix(t *testing.T) {
	t.Parallel()

	d := schema.New()
	k, ok := d.Lookup("top.default")
	if !ok {
		t.Fatal("the dictionary holds no top.default; phase 6 reads the inheritable keys from it, and with no entry there no job inherits anything")
	}

	got := make([]string, 0, len(k.Children))
	for _, c := range k.Children {
		got = append(got, strings.TrimPrefix(c.Path, "top.default."))
	}
	slices.Sort(got)

	want := inheritableKeys()
	slices.Sort(want)

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("the children of top.default differ from the twelve keys of SPEC §9.6 (-spec +dictionary):\n%s\n"+
			"The list is ALLOWED_KEYS of lib/gitlab/ci/config/entry/default.rb: a key added here is handed to every job, and one missing never arrives.", diff)
	}

	t.Logf("inheritable keys: %d in SPEC §9.6, %d under top.default in the dictionary", len(inheritableKeys()), len(k.Children))
}

func TestDefaultsHandsEveryInheritableKeyToAJobThatSaidNothing(t *testing.T) {
	t.Parallel()

	const job = "job:\n  script: echo job\n"

	for _, tt := range inheritedKeyCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "default:\n" + tt.decl + job
			want := src + tt.decl

			body, diags := applyDefaults(t, src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: a job inheriting %s is the ordinary case (%s)", messages(diags), tt.name, tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s: %s\nALLOWED_KEYS of lib/gitlab/ci/config/entry/default.rb", diff, tt.name, tt.why)
			}
		})
	}
}

type inheritedKeyCase struct {
	name string
	decl string
	why  string
}

func inheritedKeyCases() []inheritedKeyCase {
	return []inheritedKeyCase{
		{
			name: "after_script",
			decl: "  after_script:\n    - echo done\n",
			why:  "a sequence of scalars, the plainest shape of the twelve",
		},
		{
			name: "artifacts",
			decl: "  artifacts:\n    paths:\n      - out/\n",
			why:  "a nested mapping: the phase has to carry a subtree and not a scalar",
		},
		{
			name: "before_script",
			decl: "  before_script:\n    - echo start\n",
			why:  "the counterpart of after_script; both are in ALLOWED_KEYS and script:, which sits between them in a job, is not",
		},
		{
			name: "cache",
			decl: "  cache:\n    key: shared\n    paths:\n      - vendor/\n",
			why:  "a mapping of two keys of different shapes",
		},
		{
			name: "hooks",
			decl: "  hooks:\n    pre_get_sources_script:\n      - echo hook\n",
			why:  "the key most easily left out of a reimplementation's list: it arrived late and is rarely written by hand",
		},
		{
			name: "id_tokens",
			decl: "  id_tokens:\n    ID_TOKEN:\n      aud: \"https://gitlab.example.com\"\n",
			why:  "the names below it belong to the author and not to GitLab (SPEC §9.8); the phase carries the subtree without reading into it",
		},
		{
			name: "image",
			decl: "  image: \"alpine:3.20\"\n",
			why:  "a plain scalar, and the one case every implementation gets right",
		},
		{
			name: "interruptible",
			decl: "  interruptible: true\n",
			why:  "a boolean: a phase that carries strings, lists and maps drops exactly this one",
		},
		{
			name: "retry",
			decl: "  retry: 2\n",
			why:  "a number, for the same reason",
		},
		{
			name: "services",
			decl: "  services:\n    - \"postgres:15\"\n",
			why:  "a sequence that is not a list of the job's own commands",
		},
		{
			name: "tags",
			decl: "  tags:\n    - docker\n",
			why:  "the key that decides which runner picks the job up, so a default that fails to arrive is a job that never starts",
		},
		{
			name: "timeout",
			decl: "  timeout: 1 hour\n",
			why:  "a scalar with a space in it, which is one string and not two tokens",
		},
	}
}

func TestTheTableOfInheritedKeysCoversTheTwelve(t *testing.T) {
	t.Parallel()

	rows := inheritedKeyCases()
	covered := make([]string, 0, len(rows))
	for _, r := range rows {
		covered = append(covered, r.name)
	}
	slices.Sort(covered)

	want := inheritableKeys()
	slices.Sort(want)

	if diff := cmp.Diff(want, covered); diff != "" {
		t.Errorf("the table of inherited keys does not cover SPEC §9.6 (-spec +covered):\n%s", diff)
	}

	for _, r := range rows {
		if r.decl == "" || r.why == "" {
			t.Errorf("the row for %q carries decl=%q why=%q; a row with nothing to hand over covers its key in name only", r.name, r.decl, r.why)
		}
	}

	t.Logf("inheritable keys: %d in SPEC §9.6, %d covered by a row", len(want), len(covered))
}

func TestDefaultsReplacesTheKeyWholeAndDoesNotMergeIntoIt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "two mappings with no key in common",
			src: "default:\n" +
				"  artifacts:\n" +
				"    expire_in: 1 hour\n" +
				"job:\n" +
				"  artifacts:\n" +
				"    paths:\n" +
				"      - out/\n",
			want: "default:\n" +
				"  artifacts:\n" +
				"    expire_in: 1 hour\n" +
				"job:\n" +
				"  artifacts:\n" +
				"    paths:\n" +
				"      - out/\n",
			why: "the job keeps paths: and never gains expire_in:; a key-by-key merge would give it both",
		},
		{
			name: "two mappings that share a key",
			src: "default:\n" +
				"  cache:\n" +
				"    key: shared\n" +
				"    paths:\n" +
				"      - vendor/\n" +
				"job:\n" +
				"  cache:\n" +
				"    key: mine\n",
			want: "default:\n" +
				"  cache:\n" +
				"    key: shared\n" +
				"    paths:\n" +
				"      - vendor/\n" +
				"job:\n" +
				"  cache:\n" +
				"    key: mine\n",
			why: "the job's key: wins and the default's paths: does not come along behind it",
		},
		{
			name: "two sequences",
			src: "default:\n" +
				"  before_script:\n" +
				"    - echo default\n" +
				"job:\n" +
				"  before_script:\n" +
				"    - echo mine\n",
			want: "default:\n" +
				"  before_script:\n" +
				"    - echo default\n" +
				"job:\n" +
				"  before_script:\n" +
				"    - echo mine\n",
			why: "a sequence is not appended to, which is also what phases 3 and 4 do with one (ADR-0030)",
		},
		{
			name: "a mapping in the default and a scalar in the job",
			src: "default:\n" +
				"  image:\n" +
				"    name: \"alpine:3.20\"\n" +
				"    entrypoint:\n" +
				"      - /bin/sh\n" +
				"job:\n" +
				"  image: busybox\n",
			want: "default:\n" +
				"  image:\n" +
				"    name: \"alpine:3.20\"\n" +
				"    entrypoint:\n" +
				"      - /bin/sh\n" +
				"job:\n" +
				"  image: busybox\n",
			why: "the two sides need not have the same shape, and the job's scalar is not decorated with the default's entrypoint",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nEntry::Processable#overwrite_entry substitutes the entry: \"Default configuration does not merge with job configuration\".", diff, tt.why)
			}
		})
	}
}

func TestDefaultsAsksWhetherTheValueIsNilAndNotWhetherTheKeyIsWritten(t *testing.T) {
	t.Parallel()

	const declared = "default:\n  cache:\n    key: shared\n"

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "an empty mapping is a value the job chose",
			src:  declared + "job:\n  cache: {}\n",
			want: declared + "job:\n  cache: {}\n",
			why:  "{} is not nil, so specified? is true and overwrite_entry leaves the job alone",
		},
		{
			name: "an empty sequence is a value the job chose",
			src:  declared + "job:\n  cache: []\n",
			want: declared + "job:\n  cache: []\n",
			why:  "[] is not nil either: the job asked for no caches, and the default must not put one back",
		},
		{
			name: "a key with no value is not a value",
			src:  declared + "job:\n  cache:\n  script: echo job\n",
			want: declared + "job:\n  cache:\n    key: shared\n  script: echo job\n",
			why:  "the row that separates this phase from yamlutil.MergeUnder, whose documented rule is that a key with an empty value counts as present",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nGitlab::Config::Entry::Factory#create! with Entry::Unspecified#specified?", diff, tt.why)
			}
		})
	}
}

func TestDefaultsFollowsInheritDefault(t *testing.T) {
	t.Parallel()

	// Three keys, so a row can name two and leave one: with one, [image] and true agree
	const declared = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"  tags:\n" +
		"    - docker\n" +
		"  timeout: 1 hour\n"

	cases := []struct {
		name string
		job  string
		want string
		why  string
	}{
		{
			name: "inherit default false",
			job:  "job:\n  inherit:\n    default: false\n  script: echo job\n",
			want: "job:\n  inherit:\n    default: false\n  script: echo job\n",
			why:  "false inherits nothing at all - not one of the twelve",
		},
		{
			name: "inherit default true",
			job:  "job:\n  inherit:\n    default: true\n  script: echo job\n",
			want: "job:\n  inherit:\n    default: true\n  script: echo job\n" +
				"  image: \"alpine:3.20\"\n  tags:\n    - docker\n  timeout: 1 hour\n",
			why: "true is what an absent inherit: already means, spelled out",
		},
		{
			name: "no inherit key at all",
			job:  "job:\n  script: echo job\n",
			want: "job:\n  script: echo job\n" +
				"  image: \"alpine:3.20\"\n  tags:\n    - docker\n  timeout: 1 hour\n",
			why: "the common case: a pipeline that never heard of inherit: inherits everything",
		},
		{
			name: "inherit default is an empty list",
			job:  "job:\n  inherit:\n    default: []\n  script: echo job\n",
			want: "job:\n  inherit:\n    default: []\n  script: echo job\n",
			why:  "an empty list names nobody, which is false as a generator writes it",
		},
		{
			name: "inherit default names two of the twelve",
			job:  "job:\n  inherit:\n    default:\n      - image\n      - tags\n  script: echo job\n",
			want: "job:\n  inherit:\n    default:\n      - image\n      - tags\n  script: echo job\n" +
				"  image: \"alpine:3.20\"\n  tags:\n    - docker\n",
			why: "the two named arrive and timeout: does not; a list is a filter and not a hint",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, declared+tt.job)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, declared+tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nlib/gitlab/ci/config/entry/inherit/default.rb", diff, tt.why)
			}
		})
	}
}

// Pins a silence: GitLab reports the name at phase 8, in a wording not yet measured
func TestDefaultsSaysNothingAboutANameOutsideTheTwelve(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"  tags:\n" +
		"    - docker\n" +
		"job:\n" +
		"  inherit:\n" +
		"    default:\n" +
		"      - nonexistent\n" +
		"  script: echo job\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said: the diagnostic about a name outside the twelve belongs to phase 8, and its wording has not been read off an instance", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, src)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\nA list naming nothing known hands over nothing: falling back to all twelve would make a typo inherit more than the name it was meant to inherit.", diff)
	}
}

func TestDefaultsPassesHiddenJobsBy(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		".template:\n" +
		"  script: echo template\n" +
		"job:\n" +
		"  script: echo job\n"

	const want = src + "  image: \"alpine:3.20\"\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\nEntry::Hidden does not include Processable: the hidden job stays in the tree and stays as it was written.", diff)
	}
}

func TestDefaultsDoesNotTreatAReservedTopLevelKeyAsAJob(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  tags:\n" +
		"    - docker\n" +
		"stages:\n" +
		"  - build\n" +
		"workflow:\n" +
		"  rules:\n" +
		"    - if: $CI_COMMIT_BRANCH\n" +
		"variables:\n" +
		"  GLOBAL: \"1\"\n" +
		"cache:\n" +
		"  key: global\n" +
		"job:\n" +
		"  stage: build\n" +
		"  script: echo job\n"

	const want = src + "  cache:\n    key: global\n  tags:\n    - docker\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said: tags: is declared once, and cache: is declared at the root only", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\nOnly a key the dictionary does not know is a job; workflow:, variables: and the root cache: are mappings and are not jobs.", diff)
	}
}

func TestDefaultsLeavesTheRootDefaultWhereItStands(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"  artifacts:\n" +
		"    paths:\n" +
		"      - out/\n" +
		"first:\n" +
		"  script: echo first\n" +
		"second:\n" +
		"  script: echo second\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}
	if !has(t, body, "default") {
		t.Fatalf("the tree no longer holds default:; its keys are %v, and removing it is phase 8's work, after the parity point", keysOf(t, body))
	}
	want := documentValue(t, at(t, parseFor(t, src), "default"))
	if diff := cmp.Diff(want, documentValue(t, at(t, body, "default"))); diff != "" {
		t.Errorf("default: (-as written +after phase 6):\n%s\nmerged_yaml carries the root default:, so the merged form has to carry it too (ADR-0016)", diff)
	}
}

func TestDefaultsLeavesTheInheritKeyForPhaseSeven(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"job:\n" +
		"  inherit:\n" +
		"    default: false\n" +
		"    variables: false\n" +
		"  script: echo job\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}
	if !has(t, at(t, body, "job"), "inherit") {
		t.Fatalf("job no longer holds inherit:; its keys are %v, and phase 7 reads inherit: variables: out of that same mapping", keysOf(t, at(t, body, "job")))
	}
	want := documentValue(t, at(t, parseFor(t, src), "job", "inherit"))
	if diff := cmp.Diff(want, documentValue(t, at(t, body, "job", "inherit"))); diff != "" {
		t.Errorf("job.inherit (-as written +after phase 6):\n%s", diff)
	}
}

func TestDefaultsChangesNothingWhenThereIsNothingToHandOut(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		why  string
	}{
		{
			name: "no default key at all",
			src:  "job:\n  script: echo job\n",
			why:  "the majority of real pipelines: nothing to hand out and nothing to record",
		},
		{
			name: "default is a scalar",
			src:  "default: alpine\njob:\n  script: echo job\n",
			why:  "a default: that is not a mapping holds no keys to hand out; complaining about it is phase 8's (SPEC §9.8)",
		},
		{
			name: "default is a sequence",
			src:  "default:\n  - image\njob:\n  script: echo job\n",
			why:  "the same, in the shape a generator leaves when a list was interpolated where a mapping was meant",
		},
		{
			name: "default has no value",
			src:  "default:\njob:\n  script: echo job\n",
			why:  "an empty default: is nil, not a mapping of twelve empty keys",
		},
		{
			name: "default is an empty mapping",
			src:  "default: {}\njob:\n  script: echo job\n",
			why:  "a mapping with nothing in it hands out nothing",
		},
		{
			name: "a key inside default: has no value",
			src:  "default:\n  image:\njob:\n  script: echo job\n",
			why: "specified? reads the same on both sides of the hand-out: Factory#create! makes an Entry::Unspecified only when @value.nil?, " +
				"so \"image:\" with nothing after it is not an offer and overwrite_entry's \"inherited_entry unless current_entry.specified?\" has nothing to return. " +
				"A phase asking \"is the key present\" instead plants a null node into every job that said nothing (SPEC §9.6, ADR-0126)",
		},
		{
			name: "default holds only keys outside the twelve",
			src:  "default:\n  script: echo default\n  stage: build\njob:\n  script: echo job\n",
			why:  "script: and stage: are not in ALLOWED_KEYS; a phase copying every key of default: would give the job a stage nobody asked for",
		},
		{
			name: "the job already set the only key on offer",
			src:  "default:\n  image: \"alpine:3.20\"\njob:\n  image: busybox\n",
			why:  "nothing is handed over, so nothing is recorded and the job's own value keeps its own origin",
		},
		{
			name: "there are no jobs to hand anything to",
			src:  "default:\n  image: \"alpine:3.20\"\nstages:\n  - build\n",
			why:  "a document of nothing but configuration: the reserved keys are not jobs",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			origins := provenance.NewBuilder()

			body, diags := applyDefaultsWith(t, tt.src, origins)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.src)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-before +after):\n%s\n%s", diff, tt.why)
			}
			if origins.Len() != 0 {
				t.Errorf("the phase recorded %+v, want nothing: it handed nothing out (%s)", origins.Entries(), tt.why)
			}
		})
	}
}

func TestDefaultsPassesOverWhatCannotHoldAKeyAndSaysNothing(t *testing.T) {
	t.Parallel()

	const (
		declared  = "default:\n  image: \"alpine:3.20\"\n"
		healthy   = "job:\n  script: echo job\n"
		inherited = "  image: \"alpine:3.20\"\n"
	)

	cases := []struct {
		name   string
		broken string
		why    string
	}{
		{
			name:   "a job that is a scalar",
			broken: "odd: alpine\n",
			why:    "a name whose value is a string is not a mapping, and phase 8 answers for it",
		},
		{
			name:   "a job that is a sequence",
			broken: "odd:\n  - one\n  - two\n",
			why:    "the same, in the shape an anchor fragment leaves behind",
		},
		{
			name:   "a job with no value",
			broken: "odd:\n",
			why:    "nil is not a mapping either: writing image: into it would build a job out of an empty line",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := declared + tt.broken + healthy
			want := src + inherited

			body, diags := applyDefaults(t, src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s", diff, tt.why)
			}
		})
	}
}

func TestDefaultsOnADocumentThatIsNotAPipeline(t *testing.T) {
	t.Parallel()

	t.Run("an empty document", func(t *testing.T) {
		t.Parallel()

		body, diags := applyPhase(t, resolve.NewDefaultsPhase(), rootFile, nil, nil)

		if !diags.IsEmpty() {
			t.Fatalf("phase 6 = %v, want nothing said about a file that says nothing", messages(diags))
		}
		if body != nil {
			t.Errorf("the tree is %s, want it to stay empty", body)
		}
	})

	cases := []struct {
		name string
		src  string
	}{
		{name: "a root that is a sequence", src: "- build\n- test\n"},
		{name: "a root that is a scalar", src: "just some text\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: a root that is not a mapping is phase 8's to refuse", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.src)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDefaultsRecordsWhereTheInheritedValueCameFrom(t *testing.T) {
	t.Parallel()

	origins := provenance.NewBuilder()

	const src = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"  artifacts:\n" +
		"    paths:\n" +
		"      - out/\n" +
		"job:\n" +
		"  script: echo job\n"

	_, diags := applyDefaultsWith(t, src, origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}

	for _, path := range []string{"job.image", "job.artifacts"} {
		recorded := originsUnder(origins, path)
		if len(recorded) == 0 {
			t.Errorf("nothing recorded for %s; the table holds %+v", path, origins.Entries())

			continue
		}
		for _, e := range recorded {
			if e.Origin.Kind != model.OriginDefault {
				t.Errorf("%s is attributed to %v, want %v: the job did not write this value, default: did (SPEC §10.4, ADR-0037)",
					e.Key, e.Origin.Kind, model.OriginDefault)
			}
			if e.Origin.Position.File != rootFile {
				t.Errorf("%s is attributed to file %q, want %s - the file the default was written in", e.Key, e.Origin.Position.File, rootFile)
			}
		}
	}
}

// Containers only: yamlutil.DeepCopy shares scalars by contract
func TestDefaultsGivesEachJobItsOwnNodes(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  artifacts:\n" +
		"    paths:\n" +
		"      - out/\n" +
		"    reports:\n" +
		"      junit: report.xml\n" +
		"first:\n" +
		"  script: echo first\n" +
		"second:\n" +
		"  script: echo second\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}

	first := containersUnder(at(t, body, "first", "artifacts"))
	second := containersUnder(at(t, body, "second", "artifacts"))
	root := containersUnder(at(t, body, "default", "artifacts"))

	if shared := sharedNodes(first, second); len(shared) != 0 {
		t.Errorf("first and second share %d containers of artifacts: %v\n"+
			"A default handed to two jobs has to be two copies: later phases mutate jobs in place, and a shared node makes an edit to one job appear in the other.",
			len(shared), shared)
	}
	if shared := sharedNodes(first, root); len(shared) != 0 {
		t.Errorf("first shares %d containers with the root default:: %v\n"+
			"default: stays in the tree and is part of the merged form (ADR-0016); a job holding its mappings rewrites it.",
			len(shared), shared)
	}
	if shared := sharedNodes(second, root); len(shared) != 0 {
		t.Errorf("second shares %d containers with the root default:: %v", len(shared), shared)
	}
}

func rootDoubleKeys() []string {
	return []string{
		"after_script",
		"before_script",
		"cache",
		"image",
		"services",
	}
}

func TestTheRootDoublesOfDefaultAreTheFiveOfSpecNineSix(t *testing.T) {
	t.Parallel()

	const job = "job:\n  script: echo job\n"

	arrived := make([]string, 0, len(rootDoubleKeys()))
	for _, tt := range inheritedKeyCases() {
		src := atRoot(tt.decl) + job

		body, diags := applyDefaults(t, src)

		if !diags.IsEmpty() {
			t.Errorf("phase 6 = %v on a document declaring %s at the root and no default: block, want nothing said: there is no second declaration to collide with", messages(diags), tt.name)

			continue
		}
		if has(t, at(t, body, "job"), tt.name) {
			arrived = append(arrived, tt.name)
		}
	}
	slices.Sort(arrived)

	want := rootDoubleKeys()
	slices.Sort(want)

	if diff := cmp.Diff(want, arrived); diff != "" {
		t.Errorf("the keys handed out from the root differ from the five of SPEC §9.6 (-spec +handed out):\n%s\n"+
			"The five are Root::ALLOWED_KEYS intersected with Entry::Default's; the other seven have no root spelling, so a top-level artifacts: is a job name.", diff)
	}

	dict := schema.New()
	for _, tt := range inheritedKeyCases() {
		_, known := dict.Lookup("top." + tt.name)
		twin := slices.Contains(rootDoubleKeys(), tt.name)
		if known != twin {
			t.Errorf("the dictionary knows top.%s = %t, want %t: a name it knows at the top level is configuration, and a name it does not is a job (SPEC §9.8)", tt.name, known, twin)
		}
	}

	t.Logf("root twins: %d in SPEC §9.6, %d handed out by the phase, out of %d inheritable keys", len(rootDoubleKeys()), len(arrived), len(inheritedKeyCases()))
}

func TestDefaultsHandsEveryRootDoubleToAJobThatSaidNothing(t *testing.T) {
	t.Parallel()

	const job = "job:\n  script: echo job\n"

	for _, tt := range rootDoubleCases(t) {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := atRoot(tt.decl) + job
			want := src + tt.decl

			body, diags := applyDefaults(t, src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: a job inheriting a root %s is the ordinary case (%s)", messages(diags), tt.name, tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s: %s\nEntry::Default includes Inheritable and its overwrite_entry reads deps[key] off the Root (ADR-0127)", diff, tt.name, tt.why)
			}
		})
	}
}

func TestDefaultsHandsOutNothingFromTheSevenKeysWithNoRootSpelling(t *testing.T) {
	t.Parallel()

	const job = "job:\n  script: echo job\n"

	for _, tt := range inheritedKeyCases() {
		if slices.Contains(rootDoubleKeys(), tt.name) {
			continue
		}

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := atRoot(tt.decl) + job

			body, diags := applyDefaults(t, src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: %s at the top level is a job name, and what is wrong with it is phase 8's to say", messages(diags), tt.name)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, src)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-before +after):\n%s\n%s is not in Root::ALLOWED_KEYS: nothing is inherited from a name that is not a default", diff, tt.name)
			}
		})
	}
}

func TestDefaultsLeavesAJobThatWroteTheKeyAloneWhenTheValueCameFromTheRoot(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "the job wrote a scalar of its own",
			src:  "image: \"alpine:3.20\"\njob:\n  image: busybox\n  script: echo job\n",
			want: "image: \"alpine:3.20\"\njob:\n  image: busybox\n  script: echo job\n",
			why:  "current_entry.specified? is true, so overwrite_entry hands nothing over and the job keeps busybox",
		},
		{
			name: "the job wrote an empty mapping",
			src:  "cache:\n  key: shared\njob:\n  cache: {}\n  script: echo job\n",
			want: "cache:\n  key: shared\njob:\n  cache: {}\n  script: echo job\n",
			why:  "{} is not nil: the job asked for no cache, and the root must not put one back",
		},
		{
			name: "the job wrote an empty sequence",
			src:  "before_script:\n  - echo root\njob:\n  before_script: []\n  script: echo job\n",
			want: "before_script:\n  - echo root\njob:\n  before_script: []\n  script: echo job\n",
			why:  "[] is a value the job chose, which is how a job says it runs nothing before its script",
		},
		{
			name: "the job wrote the key with no value",
			src:  "cache:\n  key: shared\njob:\n  cache:\n  script: echo job\n",
			want: "cache:\n  key: shared\njob:\n  cache:\n    key: shared\n  script: echo job\n",
			why:  "Factory#create! sees nil, Entry::Unspecified#specified? is false, and the root value arrives",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nGitlab::Config::Entry::Factory#create! with Entry::Unspecified#specified?", diff, tt.why)
			}
		})
	}
}

func TestDefaultsAsksWhetherTheRootValueItselfIsSpecified(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "a root key with no value is not a source",
			src:  "image:\njob:\n  script: echo job\n",
			want: "image:\njob:\n  script: echo job\n",
			why:  "nil is Entry::Unspecified: there is nothing to hand out and no default: to fall back on",
		},
		{
			name: "a root key with no value is not a conflict either",
			src:  "image:\ndefault:\n  image: \"alpine:3.20\"\njob:\n  script: echo job\n",
			want: "image:\ndefault:\n  image: \"alpine:3.20\"\njob:\n  script: echo job\n  image: \"alpine:3.20\"\n",
			why:  "InheritError needs inherited_entry.specified? && current_entry.specified?; the first is false, so default: stands unopposed",
		},
		{
			name: "an empty sequence at the root is a value",
			src:  "before_script: []\njob:\n  script: echo job\n",
			want: "before_script: []\njob:\n  script: echo job\n  before_script: []\n",
			why:  "[] is not nil, so it is a declared default - \"run nothing before any job\", written down",
		},
		{
			name: "an unspecified key inside default: lets the root value through",
			src:  "image: \"alpine:3.20\"\ndefault:\n  image:\njob:\n  script: echo job\n",
			want: "image: \"alpine:3.20\"\ndefault:\n  image:\njob:\n  script: echo job\n  image: \"alpine:3.20\"\n",
			why:  "current_entry.specified? is false, so overwrite_entry returns inherited_entry - the root's - and says nothing",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nlib/gitlab/ci/config/entry/default.rb, overwrite_entry", diff, tt.why)
			}
		})
	}
}

func TestDefaultsRefusesAKeyDeclaredAtTheRootAndInDefault(t *testing.T) {
	t.Parallel()

	cases := []struct {
		key string
		// Two values: with one, "neither side won" and "the winner looked like the loser" read the same
		root      string
		inDefault string
	}{
		{
			key:       "after_script",
			root:      "after_script:\n  - echo root\n",
			inDefault: "  after_script:\n    - echo default\n",
		},
		{
			key:       "before_script",
			root:      "before_script:\n  - echo root\n",
			inDefault: "  before_script:\n    - echo default\n",
		},
		{
			key:       "cache",
			root:      "cache:\n  key: root\n",
			inDefault: "  cache:\n    key: default\n",
		},
		{
			key:       "image",
			root:      "image: \"alpine:3.20\"\n",
			inDefault: "  image: busybox\n",
		},
		{
			key:       "services",
			root:      "services:\n  - \"postgres:15\"\n",
			inDefault: "  services:\n    - \"redis:7\"\n",
		},
	}

	covered := make([]string, 0, len(cases))
	for _, tt := range cases {
		covered = append(covered, tt.key)
	}
	if diff := cmp.Diff(rootDoubleKeys(), covered); diff != "" {
		t.Errorf("the table of conflicts does not cover the five root twins (-spec +covered):\n%s\n"+
			"A key that can be declared twice and has no row here is a key whose conflict nothing reports.", diff)
	}

	for _, tt := range cases {
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()

			src := tt.root + "default:\n" + tt.inDefault + "job:\n  script: echo job\n"

			body, diags := applyDefaults(t, src)

			if diags.Len() != 1 {
				t.Fatalf("phase 6 = %v (%d diagnostics), want exactly one: %s is declared at the root and under default:", messages(diags), diags.Len(), tt.key)
			}
			got := diags.Errs[0]
			if want := inheritConflict(tt.key); got.Msg != want {
				t.Errorf("message = %q, want %q\n"+
					"lib/gitlab/ci/config/entry/default.rb raises InheritError with \"#{key} is defined in top-level and `default:` entry\": the key bare, backticks around default: only, no period (ADR-0007)", got.Msg, want)
			}
			if got.Code != "cfg.inherit" {
				t.Errorf("code = %q, want %q: the ID is in the registry of SPEC §5.4 with Severity block, and it is what --skip-checks, --fail-on and the JSON stream name", got.Code, "cfg.inherit")
			}
			if got.Pos.IsZero() {
				t.Errorf("the diagnostic carries no position: a configuration error has a place in a file, and both declarations are in %s", rootFile)
			}
			if got.Pos.File != rootFile {
				t.Errorf("the diagnostic points at file %q, want %s", got.Pos.File, rootFile)
			}

			if diff := cmp.Diff(documentValue(t, parseFor(t, src)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-before +after):\n%s\n"+
					"InheritError descends from Gitlab::Config::Loader::FormatError: the configuration is refused, so %s reaches the job from neither side.", diff, tt.key)
			}
			if has(t, at(t, body, "job"), tt.key) {
				t.Errorf("job holds %s after the conflict; its keys are %v, and neither the root nor default: wins one", tt.key, keysOf(t, at(t, body, "job")))
			}
		})
	}
}

func TestDefaultsReportsAConflictKeyByKeyAndNotDocumentByDocument(t *testing.T) {
	t.Parallel()

	t.Run("one key collides and the other is handed out", func(t *testing.T) {
		t.Parallel()

		const src = "" +
			"image: \"alpine:3.20\"\n" +
			"default:\n" +
			"  image: busybox\n" +
			"  before_script:\n" +
			"    - echo start\n" +
			"job:\n" +
			"  script: echo job\n"

		const want = src + "  before_script:\n    - echo start\n"

		body, diags := applyDefaults(t, src)

		if diff := cmp.Diff([]string{inheritConflict("image")}, messages(diags)); diff != "" {
			t.Errorf("diagnostics (-want +got):\n%s\nOnly image: is declared twice; before_script: is declared once and is nobody's error.", diff)
		}
		if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
			t.Errorf("document (-want +got):\n%s\nA refused key does not refuse its neighbours: overwrite_entry runs per key (ARCHITECTURE §6)", diff)
		}
	})

	t.Run("two sources naming different keys are not a conflict", func(t *testing.T) {
		t.Parallel()

		const src = "" +
			"image: \"alpine:3.20\"\n" +
			"default:\n" +
			"  before_script:\n" +
			"    - echo start\n" +
			"job:\n" +
			"  script: echo job\n"

		const want = src + "  before_script:\n    - echo start\n  image: \"alpine:3.20\"\n"

		body, diags := applyDefaults(t, src)

		if !diags.IsEmpty() {
			t.Fatalf("phase 6 = %v, want nothing said: the root declares image: and default: declares before_script:, and no key is declared twice", messages(diags))
		}
		if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
			t.Errorf("document (-want +got):\n%s\nBoth sources feed the same Entry::Default, so the job receives both keys", diff)
		}
	})
}

func TestDefaultsReportsConflictsInTheOrderOfTheDictionary(t *testing.T) {
	t.Parallel()

	// Written image, cache, before_script: not the dictionary's order
	const src = "" +
		"image: \"alpine:3.20\"\n" +
		"cache:\n" +
		"  key: root\n" +
		"before_script:\n" +
		"  - echo root\n" +
		"default:\n" +
		"  image: busybox\n" +
		"  cache:\n" +
		"    key: default\n" +
		"  before_script:\n" +
		"    - echo default\n" +
		"job:\n" +
		"  script: echo job\n"

	want := []string{
		inheritConflict("before_script"),
		inheritConflict("cache"),
		inheritConflict("image"),
	}

	const runs = 16
	for run := range runs {
		_, diags := applyDefaults(t, src)

		if diff := cmp.Diff(want, messages(diags)); diff != "" {
			t.Fatalf("diagnostics on run %d of %d (-want +got):\n%s\n"+
				"The order is the dictionary's (internal/schema, ARCHITECTURE §5.4) and not the document's, and above all it is the same every run: ranging over a map here makes two identical runs print differently.", run+1, runs, diff)
		}
	}
}

func TestDefaultsFollowsInheritDefaultForRootKeysToo(t *testing.T) {
	t.Parallel()

	const declared = "" +
		"image: \"alpine:3.20\"\n" +
		"cache:\n" +
		"  key: shared\n"

	cases := []struct {
		name string
		job  string
		want string
		why  string
	}{
		{
			name: "inherit default false keeps the root keys out",
			job:  "job:\n  inherit:\n    default: false\n  script: echo job\n",
			want: "job:\n  inherit:\n    default: false\n  script: echo job\n",
			why:  "the root value is handed over by Processable#overwrite_entry, which the flag gates; where the value was written is not part of the question",
		},
		{
			name: "inherit default names one of the root keys",
			job:  "job:\n  inherit:\n    default:\n      - image\n  script: echo job\n",
			want: "job:\n  inherit:\n    default:\n      - image\n  script: echo job\n  image: \"alpine:3.20\"\n",
			why:  "a list is a filter: the root image: passes it and the root cache: does not",
		},
		{
			name: "no inherit key at all takes both",
			job:  "job:\n  script: echo job\n",
			want: "job:\n  script: echo job\n  cache:\n    key: shared\n  image: \"alpine:3.20\"\n",
			why:  "the common case, and the one that says the root really is a source",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaults(t, declared+tt.job)

			if !diags.IsEmpty() {
				t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, declared+tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nlib/gitlab/ci/config/entry/inherit/default.rb through Processable#overwrite_entry", diff, tt.why)
			}
		})
	}
}

func TestDefaultsPassesHiddenJobsByForRootKeysToo(t *testing.T) {
	t.Parallel()

	const src = "" +
		"image: \"alpine:3.20\"\n" +
		".template:\n" +
		"  script: echo template\n" +
		"job:\n" +
		"  script: echo job\n"

	const want = src + "  image: \"alpine:3.20\"\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\nEntry::Hidden does not include Processable, so no overwrite_entry runs on it whatever the value's source.", diff)
	}
}

func TestDefaultsRecordsARootValueAsGlobal(t *testing.T) {
	t.Parallel()

	origins := provenance.NewBuilder()

	const src = "" +
		"image: \"alpine:3.20\"\n" +
		"default:\n" +
		"  before_script:\n" +
		"    - echo start\n" +
		"job:\n" +
		"  script: echo job\n"

	_, diags := applyDefaultsWith(t, src, origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}

	cases := []struct {
		path string
		kind model.OriginKind
		why  string
	}{
		{
			path: "job.image",
			kind: model.OriginGlobal,
			why:  "the value was written at the top level, and \"a top-level value inherited by a job\" is what OriginGlobal is for",
		},
		{
			path: "job.before_script",
			kind: model.OriginDefault,
			why:  "the value was written inside default:, which is the case TestDefaultsRecordsWhereTheInheritedValueCameFrom already holds",
		},
	}

	for _, tt := range cases {
		recorded := originsUnder(origins, tt.path)
		if len(recorded) == 0 {
			t.Errorf("nothing recorded for %s; the table holds %+v", tt.path, origins.Entries())

			continue
		}
		for _, e := range recorded {
			if e.Origin.Kind != tt.kind {
				t.Errorf("%s is attributed to %v, want %v: %s (SPEC §10.4, ADR-0037)", e.Key, e.Origin.Kind, tt.kind, tt.why)
			}
			if e.Origin.Position.File != rootFile {
				t.Errorf("%s is attributed to file %q, want %s - the file the value was written in", e.Key, e.Origin.Position.File, rootFile)
			}
		}
	}
}

func TestDefaultsLeavesTheRootKeyWhereItStands(t *testing.T) {
	t.Parallel()

	const src = "" +
		"image: \"alpine:3.20\"\n" +
		"stages:\n" +
		"  - build\n" +
		"default:\n" +
		"  before_script:\n" +
		"    - echo start\n" +
		"job:\n" +
		"  stage: build\n" +
		"  script: echo job\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}

	before := parseFor(t, src)
	if diff := cmp.Diff(keysOf(t, before), keysOf(t, body)); diff != "" {
		t.Errorf("top-level keys (-as written +after phase 6):\n%s\n"+
			"The root key is inherited, not moved: merged_yaml is @config frozen before compose!, and it shows image: at the root (ADR-0127)", diff)
	}
	if diff := cmp.Diff(documentValue(t, at(t, before, "image")), documentValue(t, at(t, body, "image"))); diff != "" {
		t.Errorf("the root image: (-as written +after phase 6):\n%s", diff)
	}
	if diff := cmp.Diff(documentValue(t, at(t, before, "default")), documentValue(t, at(t, body, "default"))); diff != "" {
		t.Errorf("default: (-as written +after phase 6):\n%s\n"+
			"A root twin is not copied into default: on the way past: the block comes out as it was written, or the merged form parts company with merged_yaml", diff)
	}
}

func TestDefaultsGivesEachJobItsOwnNodesWhenTheValueCameFromTheRoot(t *testing.T) {
	t.Parallel()

	const src = "" +
		"cache:\n" +
		"  key: shared\n" +
		"  paths:\n" +
		"    - vendor/\n" +
		"first:\n" +
		"  script: echo first\n" +
		"second:\n" +
		"  script: echo second\n"

	body, diags := applyDefaults(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}

	first := containersUnder(at(t, body, "first", "cache"))
	second := containersUnder(at(t, body, "second", "cache"))
	root := containersUnder(at(t, body, "cache"))

	if shared := sharedNodes(first, second); len(shared) != 0 {
		t.Errorf("first and second share %d containers of cache: %v\n"+
			"A root value handed to two jobs has to be two copies: later phases mutate jobs in place, and a shared node makes an edit to one job appear in the other.",
			len(shared), shared)
	}
	if shared := sharedNodes(first, root); len(shared) != 0 {
		t.Errorf("first shares %d containers with the root cache:: %v\n"+
			"The root key stays in the tree and is part of the merged form (ADR-0016, ADR-0127); a job holding its mappings rewrites it.",
			len(shared), shared)
	}
	if shared := sharedNodes(second, root); len(shared) != 0 {
		t.Errorf("second shares %d containers with the root cache:: %v", len(shared), shared)
	}
}

func applyDefaults(t *testing.T, src string) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyDefaultsWith(t, src, nil)
}

func applyDefaultsWith(t *testing.T, src string, origins *provenance.Builder) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyPhase(t, resolve.NewDefaultsPhase(), rootFile, parseFor(t, src), origins)
}

func containersUnder(n yamlutil.Node) map[yamlutil.Node]struct{} {
	out := make(map[yamlutil.Node]struct{})

	var walk func(yamlutil.Node)
	walk = func(node yamlutil.Node) {
		if node == nil {
			return
		}
		if entries, isMapping := yamlutil.Mapping(rootFile, node); isMapping {
			out[node] = struct{}{}
			for _, e := range entries {
				walk(e.Value)
			}

			return
		}
		if items, isSeq := yamlutil.Sequence(node); isSeq {
			out[node] = struct{}{}
			for _, item := range items {
				walk(item)
			}
		}
	}
	walk(n)

	return out
}

func sharedNodes(a, b map[yamlutil.Node]struct{}) []string {
	var out []string
	for n := range a {
		if _, both := b[n]; both {
			out = append(out, n.String())
		}
	}
	slices.Sort(out)

	return out
}

func atRoot(decl string) string {
	lines := strings.Split(strings.TrimSuffix(decl, "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, "  ")
	}

	return strings.Join(lines, "\n") + "\n"
}

func rootDoubleCases(t *testing.T) []inheritedKeyCase {
	t.Helper()

	want := rootDoubleKeys()
	out := make([]inheritedKeyCase, 0, len(want))
	for _, row := range inheritedKeyCases() {
		if slices.Contains(want, row.name) {
			out = append(out, row)
		}
	}
	if len(out) != len(want) {
		t.Fatalf("the table of inherited keys holds %d of the %d root twins %v; the two lists have parted company", len(out), len(want), want)
	}

	return out
}

func inheritConflict(key string) string {
	return key + " is defined in top-level and `default:` entry"
}
