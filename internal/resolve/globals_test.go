package resolve_test

// Tables, not goldens: GitLab merges the globals while seeding the pipeline, past merged_yaml (ADR-0016)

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

// Three names: with one, "the list named it" and "the gate was open" give the same document
const globalBlock = "" +
	"variables:\n" +
	"  ALPHA: \"1\"\n" +
	"  BETA: \"2\"\n" +
	"  GAMMA: \"3\"\n"

const allGlobals = "" +
	"  variables:\n" +
	"    ALPHA: \"1\"\n" +
	"    BETA: \"2\"\n" +
	"    GAMMA: \"3\"\n"

// Written out, not read from the dictionary: a list copied from the code under test ratifies it
func rootVariableDataKeys() []string {
	return []string{"description", "expand", "options", "value"}
}

func jobVariableDataKeys() []string {
	return []string{"expand", "value"}
}

func TestTheDataKeysOfAVariableAreTheFourAtTheRootAndTheTwoInAJob(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path string
		want []string
		why  string
	}{
		{
			path: "top.variables",
			want: rootVariableDataKeys(),
			why:  "allowed_value_data of the variables entry of root.rb: %i[value description expand options]",
		},
		{
			path: "job.variables",
			want: jobVariableDataKeys(),
			why:  "allowed_value_data of processable.rb: %i[value expand], enforced by Entry::Variable's \"uses invalid data keys\"",
		},
	}

	dict := schema.New()
	for _, tt := range cases {
		k, known := dict.Lookup(tt.path)
		if !known {
			t.Fatalf("the dictionary holds no %s; phase 7 reads the data keys of a variable from it, and with no entry there the object form cannot be carried at all", tt.path)
		}

		got := make([]string, 0, len(k.Children))
		for _, c := range k.Children {
			got = append(got, c.Path[strings.LastIndexByte(c.Path, '.')+1:])
		}
		slices.Sort(got)

		want := slices.Clone(tt.want)
		slices.Sort(want)

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("the children of %s differ from SPEC §9.7 (-spec +dictionary):\n%s\n%s", tt.path, diff, tt.why)
		}
	}

	for _, name := range jobVariableDataKeys() {
		if !slices.Contains(rootVariableDataKeys(), name) {
			t.Errorf("the job's data key %q is not one the root allows; phase 7 reduces the root's four to the job's two, so the second list has to be a subset of the first", name)
		}
	}

	t.Logf("variable data keys: %d at the root, %d in a job, %d dropped on the way",
		len(rootVariableDataKeys()), len(jobVariableDataKeys()), len(rootVariableDataKeys())-len(jobVariableDataKeys()))
}

func TestGlobalsMergesByNameAndLetsTheJobWin(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "a job with no variables at all",
			src:  globalBlock + "job:\n  script: echo job\n",
			want: globalBlock + "job:\n  script: echo job\n" + allGlobals,
			why:  "the common case: new_vars is blank, so merge_variables returns current_vars whole",
		},
		{
			name: "a job that wrote a name of its own",
			src:  globalBlock + "job:\n  script: echo job\n  variables:\n    OWN: \"x\"\n",
			want: globalBlock + "job:\n  script: echo job\n  variables:\n    OWN: \"x\"\n" +
				"    ALPHA: \"1\"\n    BETA: \"2\"\n    GAMMA: \"3\"\n",
			why: "declaring one variable is not declaring a set: the three globals arrive beside it",
		},
		{
			name: "a job that wrote one of the global names",
			src:  globalBlock + "job:\n  script: echo job\n  variables:\n    BETA: \"mine\"\n",
			want: globalBlock + "job:\n  script: echo job\n  variables:\n    BETA: \"mine\"\n" +
				"    ALPHA: \"1\"\n    GAMMA: \"3\"\n",
			why: "uniq keeps the first occurrence and the job's is first: BETA stays \"mine\" and the other two still arrive",
		},
		{
			name: "a job that wrote every global name",
			src: globalBlock + "job:\n  script: echo job\n  variables:\n" +
				"    ALPHA: \"a\"\n    BETA: \"b\"\n    GAMMA: \"c\"\n",
			want: globalBlock + "job:\n  script: echo job\n  variables:\n" +
				"    ALPHA: \"a\"\n    BETA: \"b\"\n    GAMMA: \"c\"\n",
			why: "every global is shadowed, and the document comes out as it went in",
		},
		{
			name: "two jobs, one of which collides",
			src: globalBlock +
				"first:\n  script: echo first\n  variables:\n    ALPHA: \"mine\"\n" +
				"second:\n  script: echo second\n",
			want: globalBlock +
				"first:\n  script: echo first\n  variables:\n    ALPHA: \"mine\"\n    BETA: \"2\"\n    GAMMA: \"3\"\n" +
				"second:\n  script: echo second\n" + allGlobals,
			why: "the merge is per job: what one job shadows it shadows for itself alone",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyGlobals(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nGitlab::Ci::Variables::Helpers.merge_variables: (new_vars + current_vars).uniq { |var| var[:key] }", diff, tt.why)
			}
		})
	}
}

func TestGlobalsReplacesAVariableWholeAndDoesNotMergeItsDataKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "an object in the root and an object in the job",
			src: "variables:\n  ALPHA:\n    value: \"theirs\"\n    expand: false\n" +
				"job:\n  script: echo job\n  variables:\n    ALPHA:\n      value: \"mine\"\n",
			want: "variables:\n  ALPHA:\n    value: \"theirs\"\n    expand: false\n" +
				"job:\n  script: echo job\n  variables:\n    ALPHA:\n      value: \"mine\"\n",
			why: "the job's entry replaces the global's whole: expand: false does not come along behind it",
		},
		{
			name: "an object in the root and a scalar in the job",
			src: "variables:\n  ALPHA:\n    value: \"theirs\"\n    description: \"d\"\n" +
				"job:\n  script: echo job\n  variables:\n    ALPHA: \"mine\"\n",
			want: "variables:\n  ALPHA:\n    value: \"theirs\"\n    description: \"d\"\n" +
				"job:\n  script: echo job\n  variables:\n    ALPHA: \"mine\"\n",
			why: "the two sides need not have the same shape; uniq compares names and never values",
		},
		{
			name: "a scalar in the root and an object in the job",
			src: "variables:\n  ALPHA: \"theirs\"\n" +
				"job:\n  script: echo job\n  variables:\n    ALPHA:\n      value: \"mine\"\n      expand: false\n",
			want: "variables:\n  ALPHA: \"theirs\"\n" +
				"job:\n  script: echo job\n  variables:\n    ALPHA:\n      value: \"mine\"\n      expand: false\n",
			why: "the same in the other direction: the job's object is not overwritten by the root's scalar",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyGlobals(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nuniq { |var| var[:key] } drops the whole entry, not the keys it shares", diff, tt.why)
			}
		})
	}
}

func TestGlobalsPutsTheJobsOwnNamesFirstAndKeepsTheRootsOrder(t *testing.T) {
	t.Parallel()

	// Out of alphabetical order: sorted output cannot be told from document order on a sorted document
	const declared = "variables:\n  ZETA: \"z\"\n  ALPHA: \"a\"\n  MU: \"m\"\n"

	cases := []struct {
		name string
		job  string
		want []string
		why  string
	}{
		{
			name: "a job that wrote nothing takes the root's order",
			job:  "job:\n  script: echo job\n",
			want: []string{"ZETA", "ALPHA", "MU"},
			why:  "current_vars is the root block as written; nothing sorts it on the way",
		},
		{
			name: "a job's own names come first",
			job:  "job:\n  script: echo job\n  variables:\n    OWN: \"own\"\n    ALPHA: \"mine\"\n",
			want: []string{"OWN", "ALPHA", "ZETA", "MU"},
			why: "new_vars + current_vars is OWN, ALPHA, ZETA, ALPHA, MU and uniq keeps the first of each: " +
				"the shadowed ALPHA does not reappear in the global's position either",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyGlobals(t, declared+tt.job)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(tt.want, keysOf(t, at(t, body, "job", "variables"))); diff != "" {
				t.Errorf("job.variables in order (-want +got):\n%s\n%s", diff, tt.why)
			}
		})
	}
}

func TestGlobalsAsksWhetherTheNameIsWrittenAndNotWhetherItHasAValue(t *testing.T) {
	t.Parallel()

	const declared = "variables:\n  ALPHA: \"1\"\n  BETA: \"2\"\n"

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "a name written with nothing after it",
			src:  declared + "job:\n  script: echo job\n  variables:\n    ALPHA:\n",
			want: declared + "job:\n  script: echo job\n  variables:\n    ALPHA:\n    BETA: \"2\"\n",
			why: "config.nil? ? {} : config - the name is in job_variables all the same, so the global ALPHA is dropped by uniq " +
				"and only BETA arrives. This is the row that separates phase 7 from phase 6 (defaults_test.go:409)",
		},
		{
			name: "a name written as the empty string",
			src:  declared + "job:\n  script: echo job\n  variables:\n    ALPHA: \"\"\n",
			want: declared + "job:\n  script: echo job\n  variables:\n    ALPHA: \"\"\n    BETA: \"2\"\n",
			why:  "an empty string is a value on any reading; the row is here so that the row above is not the only one of its shape",
		},
		{
			name: "a name written as an empty object",
			src:  declared + "job:\n  script: echo job\n  variables:\n    ALPHA: {}\n",
			want: declared + "job:\n  script: echo job\n  variables:\n    ALPHA: {}\n    BETA: \"2\"\n",
			why:  "the object form with no data keys is still a declared name: ComposableHash builds an entry for it, and uniq sees the key",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyGlobals(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nGitlab::Config::Entry::ComposableHash#compose!", diff, tt.why)
			}
		})
	}
}

func TestPhasesSixAndSevenReadAnEmptyKeyDifferently(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"job:\n" +
		"  script: echo job\n" +
		"  image:\n" +
		"  variables:\n" +
		"    ALPHA:\n"

	const want = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"job:\n" +
		"  script: echo job\n" +
		"  image: \"alpine:3.20\"\n" +
		"  variables:\n" +
		"    ALPHA:\n"

	body, diags := applyDefaultsThenGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phases 6 and 7 said %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\n"+
			"\"image:\" with nothing after it is not a value (Factory#create! with Entry::Unspecified) and the default arrives; "+
			"\"ALPHA:\" with nothing after it is a declared name (ComposableHash#compose!) and the global does not. "+
			"One predicate for both phases gets one of these two lines wrong.", diff)
	}
}

func TestGlobalsHandsEverythingOverWhenTheJobWroteNoNames(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "the job has no variables key",
			src:  globalBlock + "job:\n  script: echo job\n",
			want: globalBlock + "job:\n  script: echo job\n" + allGlobals,
			why:  "the key is created by the phase, since there is nowhere else for the globals to go",
		},
		{
			name: "the job wrote an empty mapping",
			src:  globalBlock + "job:\n  script: echo job\n  variables: {}\n",
			want: globalBlock + "job:\n  script: echo job\n  variables:\n    ALPHA: \"1\"\n    BETA: \"2\"\n    GAMMA: \"3\"\n",
			why: "{} is blank?, so merge_variables returns the globals whole. This is the mirror image of phase 6, " +
				"where \"cache: {}\" is a value that keeps the default out (ADR-0126)",
		},
		{
			name: "the job wrote the key with no value",
			src:  globalBlock + "job:\n  script: echo job\n  variables:\n",
			want: globalBlock + "job:\n  script: echo job\n  variables:\n    ALPHA: \"1\"\n    BETA: \"2\"\n    GAMMA: \"3\"\n",
			why:  "nil is blank? as well: an Unspecified entry holds no names, so there is nothing to shadow the globals with",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyGlobals(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nGitlab::Ci::Variables::Helpers.merge_variables, the new_vars.blank? branch", diff, tt.why)
			}
		})
	}
}

func TestGlobalsHandsOverANameWrittenWithNoValue(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA:\n" +
		"  BETA: \"2\"\n" +
		"job:\n" +
		"  script: echo job\n"

	body, diags := applyGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff([]string{"ALPHA", "BETA"}, keysOf(t, at(t, body, "job", "variables"))); diff != "" {
		t.Errorf("job.variables (-want +got):\n%s\n"+
			"A root name written with nothing after it is a variable all the same - ComposableHash#compose! gives it \"\" - "+
			"so it is offered and it arrives. Phase 6's predicate would have dropped it (ADR-0126).", diff)
	}
	if diff := cmp.Diff(documentValue(t, at(t, parseFor(t, src), "variables", "ALPHA")), documentValue(t, at(t, body, "job", "variables", "ALPHA"))); diff != "" {
		t.Errorf("job.variables.ALPHA (-as written at the root +as it arrived):\n%s\nThe phase carries the value; rendering it is phase 8's", diff)
	}
}

func TestGlobalsFollowsInheritVariables(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		job  string
		want string
		why  string
	}{
		{
			name: "no inherit key at all",
			job:  "job:\n  script: echo job\n",
			want: "job:\n  script: echo job\n" + allGlobals,
			why:  "the common case, and the default of the entry: everything is inherited",
		},
		{
			name: "an inherit that names only default",
			job:  "job:\n  inherit:\n    default: false\n  script: echo job\n",
			want: "job:\n  inherit:\n    default: false\n  script: echo job\n" + allGlobals,
			why:  "the sub-key is absent, so its own default: true stands; inherit: default: is a different entry and says nothing about variables",
		},
		{
			name: "inherit variables true",
			job:  "job:\n  inherit:\n    variables: true\n  script: echo job\n",
			want: "job:\n  inherit:\n    variables: true\n  script: echo job\n" + allGlobals,
			why:  "BooleanStrategy returns the flag: true is what an absent key already means, spelled out",
		},
		{
			name: "inherit variables false",
			job:  "job:\n  inherit:\n    variables: false\n  script: echo job\n",
			want: "job:\n  inherit:\n    variables: false\n  script: echo job\n",
			why:  "nothing is inherited, and no empty variables: mapping is invented in the job either",
		},
		{
			name: "inherit variables is an empty list",
			job:  "job:\n  inherit:\n    variables: []\n  script: echo job\n",
			want: "job:\n  inherit:\n    variables: []\n  script: echo job\n",
			why:  "ArrayStrategy with an empty list: [].include?(name) is false for every name, so the outcome of false by another class",
		},
		{
			name: "inherit variables names two of the three",
			job:  "job:\n  inherit:\n    variables:\n      - ALPHA\n      - GAMMA\n  script: echo job\n",
			want: "job:\n  inherit:\n    variables:\n      - ALPHA\n      - GAMMA\n  script: echo job\n" +
				"  variables:\n    ALPHA: \"1\"\n    GAMMA: \"3\"\n",
			why: "a list is a filter and not a hint: BETA is left behind",
		},
		{
			name: "inherit variables names something that does not exist",
			job:  "job:\n  inherit:\n    variables:\n      - ALPHA\n      - NOSUCH\n  script: echo job\n",
			want: "job:\n  inherit:\n    variables:\n      - ALPHA\n      - NOSUCH\n  script: echo job\n" +
				"  variables:\n    ALPHA: \"1\"\n",
			why: "the name matches nothing and is not reported; falling back to \"all\" would make a typo inherit BETA and GAMMA as well",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyGlobals(t, globalBlock+tt.job)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, globalBlock+tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\nlib/gitlab/ci/config/entry/inherit/variables.rb", diff, tt.why)
			}
		})
	}
}

func TestGlobalsMatchesTheNamesOfInheritVariablesCaseSensitively(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"upper\"\n" +
		"  alpha: \"lower\"\n" +
		"job:\n" +
		"  inherit:\n" +
		"    variables:\n" +
		"      - alpha\n" +
		"  script: echo job\n"

	const want = src + "  variables:\n    alpha: \"lower\"\n"

	body, diags := applyGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\n"+
			"apply_inheritance asks value.include?(name), which is Array#include? and therefore String#==: \"alpha\" does not name ALPHA.", diff)
	}
}

func TestGlobalsDeclinedDoesNotTouchTheJobsOwnVariables(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		why  string
	}{
		{
			name: "inherit variables false",
			src: globalBlock +
				"job:\n  inherit:\n    variables: false\n  script: echo job\n" +
				"  variables:\n    OWN: \"x\"\n    ALPHA: \"mine\"\n",
			why: "the flag governs current_vars; new_vars is the job's own list and is untouched by it",
		},
		{
			name: "a list that names what the job also wrote",
			src: globalBlock +
				"job:\n  inherit:\n    variables:\n      - ALPHA\n  script: echo job\n" +
				"  variables:\n    ALPHA: \"mine\"\n",
			why: "the filter decides what is offered; uniq then decides who wins, and the job is first in the concatenation",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyGlobals(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.src)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-before +after):\n%s\n%s\nlib/gitlab/ci/config/entry/inherit/variables.rb governs the globals alone", diff, tt.why)
			}
		})
	}
}

func TestInheritDefaultAndInheritVariablesAreIndependent(t *testing.T) {
	t.Parallel()

	const declared = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"variables:\n" +
		"  ALPHA: \"1\"\n"

	cases := []struct {
		name         string
		job          string
		wantImage    bool
		wantVariable bool
		why          string
	}{
		{
			name:         "default false",
			job:          "job:\n  inherit:\n    default: false\n  script: echo job\n",
			wantImage:    false,
			wantVariable: true,
			why:          "inherit: default: gates Processable#overwrite_entry; the variables are merged in the seed and never see that flag",
		},
		{
			name:         "variables false",
			job:          "job:\n  inherit:\n    variables: false\n  script: echo job\n",
			wantImage:    true,
			wantVariable: false,
			why:          "and the mirror: the variables flag says nothing about the twelve inheritable keys",
		},
		{
			name:         "both false",
			job:          "job:\n  inherit:\n    default: false\n    variables: false\n  script: echo job\n",
			wantImage:    false,
			wantVariable: false,
			why:          "two flags, two answers; the row exists so that \"neither arrives\" is not read off the two rows above",
		},
		{
			name:         "neither written",
			job:          "job:\n  script: echo job\n",
			wantImage:    true,
			wantVariable: true,
			why:          "both entries default to true, and this is what nearly every real pipeline looks like",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaultsThenGlobals(t, declared+tt.job)

			if !diags.IsEmpty() {
				t.Fatalf("phases 6 and 7 said %v, want nothing said", messages(diags))
			}

			job := at(t, body, "job")
			if got := has(t, job, "image"); got != tt.wantImage {
				t.Errorf("job holds image: = %t, want %t; its keys are %v\n%s", got, tt.wantImage, keysOf(t, job), tt.why)
			}
			gotVariable := has(t, job, "variables") && has(t, at(t, job, "variables"), "ALPHA")
			if gotVariable != tt.wantVariable {
				t.Errorf("job holds the global ALPHA = %t, want %t; its keys are %v\n%s", gotVariable, tt.wantVariable, keysOf(t, job), tt.why)
			}
		})
	}
}

func TestGlobalsCarriesOnlyTheDataKeysAJobMayHold(t *testing.T) {
	t.Parallel()

	const job = "job:\n  script: echo job\n"

	cases := []struct {
		name     string
		declared string
		arrived  string
		why      string
	}{
		{
			name:     "a scalar",
			declared: "  A: \"x\"\n",
			arrived:  "    A: \"x\"\n",
			why:      "the plain form is carried as it stands: there are no data keys to reduce",
		},
		{
			name:     "an object of value alone",
			declared: "  A:\n    value: \"x\"\n",
			arrived:  "    A:\n      value: \"x\"\n",
			why:      "value: is allowed on both sides, so the object arrives unchanged",
		},
		{
			name:     "an object of value and expand",
			declared: "  A:\n    value: \"x\"\n    expand: false\n",
			arrived:  "    A:\n      value: \"x\"\n      expand: false\n",
			why:      "the two keys a job may hold, both carried: expand: false is what keeps $-references in the value literal",
		},
		{
			name:     "an object carrying a description",
			declared: "  A:\n    value: \"x\"\n    description: \"what it does\"\n",
			arrived:  "    A:\n      value: \"x\"\n",
			why:      "description: is a root-only data key: carried into the job it would make Entry::Variable answer \"uses invalid data keys\"",
		},
		{
			name:     "an object carrying options",
			declared: "  A:\n    value: \"x\"\n    options:\n      - \"x\"\n      - \"y\"\n",
			arrived:  "    A:\n      value: \"x\"\n",
			why:      "options: is the other root-only key, and it is a sequence: a reduction written for scalars alone lets this one through",
		},
		{
			name:     "an object carrying all four",
			declared: "  A:\n    value: \"x\"\n    description: \"d\"\n    options:\n      - \"x\"\n    expand: false\n",
			arrived:  "    A:\n      value: \"x\"\n      expand: false\n",
			why:      "the full root form: two keys stay and two are dropped",
		},
		{
			name:     "an object whose data keys are all dropped",
			declared: "  A:\n    description: \"d\"\n",
			arrived:  "    A: {}\n",
			why:      "what is left is carried, and what is left is nothing: no value: is invented out of the description",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "variables:\n" + tt.declared + job
			want := src + "  variables:\n" + tt.arrived

			body, diags := applyGlobals(t, src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s\n"+
					"root.rb allows %%i[value description expand options] and processable.rb allows %%i[value expand]", diff, tt.why)
			}
		})
	}
}

func TestGlobalsPassesHiddenJobsBy(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		".template:\n" +
		"  script: echo template\n" +
		"job:\n" +
		"  script: echo job\n"

	const want = src + "  variables:\n    ALPHA: \"1\"\n"

	body, diags := applyGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\n"+
			"Entry::Hidden answers false to visible? and relevant?: the hidden job stays in the tree and stays as it was written.", diff)
	}
}

func TestGlobalsDoesNotTreatAReservedTopLevelKeyAsAJob(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"stages:\n" +
		"  - build\n" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"workflow:\n" +
		"  rules:\n" +
		"    - if: $CI_COMMIT_BRANCH\n" +
		"job:\n" +
		"  stage: build\n" +
		"  script: echo job\n"

	const want = src + "  variables:\n    ALPHA: \"1\"\n"

	body, diags := applyGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}
	if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
		t.Errorf("document (-want +got):\n%s\n"+
			"Only a key the dictionary does not know is a job; variables: itself, default: and workflow: are mappings and none of them is one.", diff)
	}
	for _, key := range []string{"variables", "default", "workflow"} {
		if has(t, at(t, body, key), "variables") && key != "variables" {
			t.Errorf("the top-level %s: was given a variables: of its own; its keys are %v", key, keysOf(t, at(t, body, key)))
		}
	}
}

func TestGlobalsLeavesTheRootVariablesWhereItStands(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"  BETA:\n" +
		"    value: \"2\"\n" +
		"    description: \"the second\"\n" +
		"stages:\n" +
		"  - build\n" +
		"first:\n" +
		"  stage: build\n" +
		"  script: echo first\n" +
		"second:\n" +
		"  stage: build\n" +
		"  script: echo second\n"

	body, diags := applyGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}

	before := parseFor(t, src)
	if diff := cmp.Diff(keysOf(t, before), keysOf(t, body)); diff != "" {
		t.Errorf("top-level keys (-as written +after phase 7):\n%s\n"+
			"The block is read, not spent: merged_yaml carries the root variables:, so the merged form has to carry it too (ADR-0016)", diff)
	}
	if diff := cmp.Diff(documentValue(t, at(t, before, "variables")), documentValue(t, at(t, body, "variables"))); diff != "" {
		t.Errorf("the root variables: (-as written +after phase 7):\n%s\n"+
			"The description: of BETA is dropped on the way into a job and never out of the block it was written in", diff)
	}
}

func TestGlobalsLeavesTheInheritKeyAlone(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"job:\n" +
		"  inherit:\n" +
		"    default: false\n" +
		"    variables:\n" +
		"      - ALPHA\n" +
		"  script: echo job\n"

	body, diags := applyGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}
	if !has(t, at(t, body, "job"), "inherit") {
		t.Fatalf("job no longer holds inherit:; its keys are %v", keysOf(t, at(t, body, "job")))
	}
	want := documentValue(t, at(t, parseFor(t, src), "job", "inherit"))
	if diff := cmp.Diff(want, documentValue(t, at(t, body, "job", "inherit"))); diff != "" {
		t.Errorf("job.inherit (-as written +after phase 7):\n%s\nThe gate is read and not consumed", diff)
	}
}

func TestGlobalsChangesNothingWhenThereIsNothingToHandOut(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		why  string
	}{
		{
			name: "no variables key at all",
			src:  "job:\n  script: echo job\n",
			why:  "the majority of real pipelines: nothing to hand out and nothing to record",
		},
		{
			name: "the root variables is a scalar",
			src:  "variables: nope\njob:\n  script: echo job\n",
			why:  "a variables: that is not a mapping holds no names; complaining about it is phase 8's (SPEC §9.8)",
		},
		{
			name: "the root variables is a sequence",
			src:  "variables:\n  - ALPHA\njob:\n  script: echo job\n",
			why:  "the same, in the shape a generator leaves when a list was interpolated where a mapping was meant",
		},
		{
			name: "the root variables has no value",
			src:  "variables:\njob:\n  script: echo job\n",
			why:  "an empty variables: is nil, not a mapping of names",
		},
		{
			name: "the root variables is an empty mapping",
			src:  "variables: {}\njob:\n  script: echo job\n",
			why:  "a mapping with nothing in it hands out nothing, and the job does not gain an empty variables: of its own",
		},
		{
			name: "the job already wrote every name on offer",
			src:  globalBlock + "job:\n  script: echo job\n  variables:\n    ALPHA: \"a\"\n    BETA: \"b\"\n    GAMMA: \"c\"\n",
			why:  "nothing is handed over, so nothing is recorded and the job's own values keep their own origin",
		},
		{
			name: "every job declines",
			src:  globalBlock + "job:\n  inherit:\n    variables: false\n  script: echo job\n",
			why:  "the gate is shut: the offer exists and reaches nobody",
		},
		{
			name: "there are no jobs to hand anything to",
			src:  globalBlock + "stages:\n  - build\n",
			why:  "a document of nothing but configuration: the reserved keys are not jobs",
		},
		{
			name: "there is nothing but a hidden job",
			src:  globalBlock + ".template:\n  script: echo template\n",
			why:  "Entry::Hidden is not seeded, so a document of templates alone is a document nothing is handed to",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			origins := provenance.NewBuilder()

			body, diags := applyGlobalsWith(t, tt.src, origins)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: %s", messages(diags), tt.why)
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

func TestGlobalsPassesOverWhatCannotHoldAVariableAndSaysNothing(t *testing.T) {
	t.Parallel()

	const healthy = "job:\n  script: echo job\n"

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
			why:    "nil is not a mapping either: writing variables: into it would build a job out of an empty line",
		},
		{
			name:   "a job whose variables is a scalar",
			broken: "odd:\n  script: echo odd\n  variables: nope\n",
			why:    "the block cannot hold names; replacing it with a mapping would erase the text \"variables config should be a hash\" points at",
		},
		{
			name:   "a job whose variables is a sequence",
			broken: "odd:\n  script: echo odd\n  variables:\n    - ALPHA\n",
			why:    "the shape somebody writes who is thinking of docker-compose; it is refused by phase 8 and not repaired here",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := globalBlock + tt.broken + healthy
			want := src + allGlobals

			body, diags := applyGlobals(t, src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: %s", messages(diags), tt.why)
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s\n%s", diff, tt.why)
			}
		})
	}
}

// Deliberately partial: whether the globals reach such a job is not measured, so it is not asserted
func TestGlobalsSaysNothingAboutAGateItCannotRead(t *testing.T) {
	t.Parallel()

	const own = "  script: echo job\n  variables:\n    OWN: \"x\"\n"

	cases := []struct {
		name string
		job  string
		why  string
	}{
		{
			name: "inherit is a scalar",
			job:  "job:\n  inherit: everything\n" + own,
			why:  "Entry::Inherit validates that the config is a hash",
		},
		{
			name: "inherit is a sequence",
			job:  "job:\n  inherit:\n    - default\n    - variables\n" + own,
			why:  "the shape somebody writes who is thinking of inherit: as a list of things to inherit",
		},
		{
			name: "inherit variables is a mapping",
			job:  "job:\n  inherit:\n    variables:\n      ALPHA: true\n" + own,
			why:  "neither BooleanStrategy nor ArrayStrategy applies to a hash",
		},
		{
			name: "inherit variables is a scalar that is not a boolean",
			job:  "job:\n  inherit:\n    variables: sometimes\n" + own,
			why:  "a string is not a boolean, and the entry validates boolean-or-array",
		},
		{
			name: "inherit variables has no value",
			job:  "job:\n  inherit:\n    variables:\n" + own,
			why:  "nil is the shape a half-written gate leaves; whether the entry's default: true then stands is exactly what has not been measured",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := globalBlock + tt.job
			before := parseFor(t, src)

			body, diags := applyGlobals(t, src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: %s, and what is wrong with the configuration is phase 8's to say", messages(diags), tt.why)
			}
			if got := text(t, body, "job", "variables", "OWN"); got != "x" {
				t.Errorf("job.variables.OWN = %q, want \"x\": an unreadable gate is not a licence to rewrite what the job declared itself", got)
			}
			if diff := cmp.Diff(documentValue(t, at(t, before, "job", "inherit")), documentValue(t, at(t, body, "job", "inherit"))); diff != "" {
				t.Errorf("job.inherit (-as written +after phase 7):\n%s\nThe gate is read and not repaired: phase 8 reports it against the text the author wrote", diff)
			}
			if diff := cmp.Diff(documentValue(t, at(t, before, "variables")), documentValue(t, at(t, body, "variables"))); diff != "" {
				t.Errorf("the root variables: (-as written +after phase 7):\n%s", diff)
			}
		})
	}
}

func TestTheTwoGatesReadAnUnreadableInheritTheSameWay(t *testing.T) {
	t.Parallel()

	const declared = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"variables:\n" +
		"  ALPHA: \"1\"\n"

	cases := []struct {
		name string
		job  string
	}{
		{name: "inherit is a scalar", job: "job:\n  inherit: everything\n  script: echo job\n"},
		{name: "inherit is a sequence", job: "job:\n  inherit:\n    - default\n    - variables\n  script: echo job\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := applyDefaultsThenGlobals(t, declared+tt.job)

			if !diags.IsEmpty() {
				t.Fatalf("phases 6 and 7 said %v, want nothing said: an inherit: of the wrong shape is phase 8's to refuse", messages(diags))
			}

			job := at(t, body, "job")
			gotDefault := has(t, job, "image")
			gotGlobal := has(t, job, "variables") && has(t, at(t, job, "variables"), "ALPHA")
			if gotDefault != gotGlobal {
				t.Errorf("the job inherited the default image: = %t and the global ALPHA = %t; its keys are %v\n"+
					"inherit: is one Entry::Inherit with two sub-entries: a mapping neither phase can read is unreadable for both, "+
					"so a job is inherited into whole or not at all. Which of the two readings is right has not been measured; that the two phases share it is what this asserts.",
					gotDefault, gotGlobal, keysOf(t, job))
			}
		})
	}
}

func TestGlobalsOnADocumentThatIsNotAPipeline(t *testing.T) {
	t.Parallel()

	t.Run("an empty document", func(t *testing.T) {
		t.Parallel()

		body, diags := applyPhase(t, resolve.NewGlobalsPhase(), rootFile, nil, nil)

		if !diags.IsEmpty() {
			t.Fatalf("phase 7 = %v, want nothing said about a file that says nothing", messages(diags))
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

			body, diags := applyGlobals(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 7 = %v, want nothing said: a root that is not a mapping is phase 8's to refuse", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.src)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGlobalsRecordsWhereTheInheritedVariableCameFrom(t *testing.T) {
	t.Parallel()

	origins := provenance.NewBuilder()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"  BETA:\n" +
		"    value: \"2\"\n" +
		"    description: \"the second\"\n" +
		"job:\n" +
		"  script: echo job\n" +
		"  variables:\n" +
		"    OWN: \"x\"\n"

	_, diags := applyGlobalsWith(t, src, origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}

	for _, path := range []string{"job.variables.ALPHA", "job.variables.BETA"} {
		recorded := originsUnder(origins, path)
		if len(recorded) == 0 {
			t.Errorf("nothing recorded for %s; the table holds %+v", path, origins.Entries())

			continue
		}
		for _, e := range recorded {
			if e.Origin.Kind != model.OriginGlobal {
				t.Errorf("%s is attributed to %v, want %v: the job did not write this variable, the root block did (SPEC §10.4, ADR-0128)",
					e.Key, e.Origin.Kind, model.OriginGlobal)
			}
			if e.Origin.Position.File != rootFile {
				t.Errorf("%s is attributed to file %q, want %s - the file the variable was written in", e.Key, e.Origin.Position.File, rootFile)
			}
		}
	}

	if recorded := originsUnder(origins, "job.variables.OWN"); len(recorded) != 0 {
		t.Errorf("the phase recorded %+v for the variable the job wrote itself, want nothing: it was not handed over, and attributing it to the root sends --explain to the wrong line", recorded)
	}
}

func TestGlobalsGivesEachJobItsOwnNodes(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"  BETA:\n" +
		"    value: \"2\"\n" +
		"    expand: false\n" +
		"first:\n" +
		"  script: echo first\n" +
		"second:\n" +
		"  script: echo second\n"

	body, diags := applyGlobals(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}

	first := containersUnder(at(t, body, "first", "variables"))
	second := containersUnder(at(t, body, "second", "variables"))
	root := containersUnder(at(t, body, "variables"))

	if shared := sharedNodes(first, second); len(shared) != 0 {
		t.Errorf("first and second share %d containers of variables: %v\n"+
			"A global handed to two jobs has to be two copies: the tree is edited in place up to phase 8, and an edit under one job's name would show in the other.",
			len(shared), shared)
	}
	if shared := sharedNodes(first, root); len(shared) != 0 {
		t.Errorf("first shares %d containers with the root variables:: %v\n"+
			"The root block stays in the tree and is part of the merged form (ADR-0016); a job holding its mappings rewrites it.",
			len(shared), shared)
	}
	if shared := sharedNodes(second, root); len(shared) != 0 {
		t.Errorf("second shares %d containers with the root variables:: %v", len(shared), shared)
	}
}

func applyGlobals(t *testing.T, src string) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyGlobalsWith(t, src, nil)
}

func applyGlobalsWith(t *testing.T, src string, origins *provenance.Builder) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyPhase(t, resolve.NewGlobalsPhase(), rootFile, parseFor(t, src), origins)
}

func applyDefaultsThenGlobals(t *testing.T, src string) (yamlutil.Node, errs.List) {
	t.Helper()

	st := stateOver(rootFile, parseFor(t, src), nil)
	diags := runPhase(t, resolve.NewDefaultsPhase(), st)
	more := runPhase(t, resolve.NewGlobalsPhase(), st)
	diags.Append(more)

	return st.Body(), diags
}
