package resolve_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
)

const body = "---\nscan:\n  script: [scan]\n"

func specOf(t *testing.T, src, version string) (*model.Spec, errs.List) {
	t.Helper()

	read, diags := readSpec(t, src, version)

	return read.Spec, diags
}

func readSpec(t *testing.T, src, version string) (resolve.SpecResult, errs.List) {
	t.Helper()

	parsed, diags := resolve.Parse("ci.yml", []byte(src+body))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want a file that parses", src, diags)
	}

	return resolve.Spec(parsed.Specs, resolve.SpecOptions{Target: target(t, version)})
}

func target(t *testing.T, version string) gitlabver.Target {
	t.Helper()

	if version == "" {
		return gitlabver.Target{Version: gitlabver.LatestKnown(), Limits: gitlabver.DefaultLimits()}
	}
	parsed, err := gitlabver.Parse(version)
	if err != nil {
		t.Fatalf("Parse(%q): %v", version, err)
	}

	return gitlabver.Target{Version: parsed, Limits: gitlabver.DefaultLimits()}
}

func TestSpecReportsEveryDeclarationGitLabRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		src     string
		version string
		want    []string
	}{
		{
			name: "the minimal declaration is a required string input",
			src:  "spec:\n  inputs:\n    website:\n",
		},
		{
			name: "a header that declares nothing",
			src:  "spec:\n",
		},
		{
			name: "every key of a declaration, spelled correctly",
			src: "spec:\n  inputs:\n    level:\n      type: string\n" +
				"      default: low\n      options: [low, high]\n" +
				"      regex: ^(low|high)$\n      description: how loud\n",
		},
		{
			name: "spec: that is not a mapping",
			src:  "spec: 5\n",
			want: []string{"header:spec config should be a hash"},
		},
		{
			name: "spec: that is a sequence",
			src:  "spec: [a]\n",
			want: []string{"header:spec config should be a hash"},
		},
		{
			name: "inputs: that is not a mapping",
			src:  "spec:\n  inputs: [stage]\n",
			want: []string{"header:spec:inputs config should be a hash"},
		},
		{
			name: "a declaration that is not a mapping",
			src:  "spec:\n  inputs:\n    stage: test\n",
			want: []string{"header:spec:inputs:stage config should be a hash"},
		},
		{
			name: "a key that is not one of the six",
			src:  "spec:\n  inputs:\n    stage:\n      required: true\n",
			want: []string{"header:spec:inputs:stage config contains unknown keys: required"},
		},
		{
			name: "two keys that are not one of the six",
			src:  "spec:\n  inputs:\n    stage:\n      foo: 1\n      bar: 2\n",
			want: []string{"header:spec:inputs:stage config contains unknown keys: foo, bar"},
		},
		{
			name: "a root key of the header that is not spec",
			src:  "foo: 1\nspec:\n  inputs:\n    stage:\n",
			want: []string{"header config contains unknown keys: foo"},
		},
		{
			name: "a key of spec that is none of the four",
			src:  "spec:\n  foo: 1\n  inputs:\n    stage:\n",
			want: []string{"header:spec config contains unknown keys: foo"},
		},
		{
			name: "the four keys of spec",
			src:  "spec:\n  description: text\n  inputs:\n    stage:\n  include: [a.yml]\n  component: [x]\n",
		},
		{
			name: "a description of 257 characters",
			src:  "spec:\n  description: " + strings.Repeat("a", 257) + "\n  inputs:\n    stage:\n",
			want: []string{"header:spec config description is too long (maximum is 256 characters)"},
		},
		{
			name: "a description of 256 characters",
			src:  "spec:\n  description: " + strings.Repeat("a", 256) + "\n  inputs:\n    stage:\n",
		},
		{
			name: "a description that is a sequence",
			src:  "spec:\n  description: [a]\n  inputs:\n    stage:\n",
			want: []string{"header:spec config description should be a string"},
		},
		{
			name: "rules: is a key of a declaration",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        - if: $CI\n          default: test\n",
		},
		{
			name: "a type GitLab has no class for",
			src:  "spec:\n  inputs:\n    stage:\n      type: strng\n",
			want: []string{"header:spec:inputs:stage input type unknown value: strng"},
		},
		{
			name: "a type that is not even a scalar",
			src:  "spec:\n  inputs:\n    stage:\n      type: [string]\n",
			want: []string{"header:spec:inputs:stage input type unknown value"},
		},
		{
			name:    "type: array below the release that has it",
			src:     "spec:\n  inputs:\n    steps:\n      type: array\n",
			version: "16.10",
			want:    []string{"spec:inputs type: array is available since GitLab 16.11, target version is 16.10"},
		},
		{
			name:    "type: array from the release that has it",
			src:     "spec:\n  inputs:\n    steps:\n      type: array\n",
			version: "16.11",
		},
		{
			name: "options on a boolean input",
			src:  "spec:\n  inputs:\n    verbose:\n      type: boolean\n      options: [true, false]\n",
			want: []string{"`verbose` input: Options can only be used with"},
		},
		{
			name:    "options on a boolean input from 19.0",
			src:     "spec:\n  inputs:\n    verbose:\n      type: boolean\n      options: [true, false]\n",
			version: "19.0",
			want:    []string{"`verbose` input: Options can only be used with string, number, and array inputs"},
		},
		{
			name: "51 options",
			src:  "spec:\n  inputs:\n    a:\n      options: [" + strings.TrimSuffix(strings.Repeat("o, ", 51), ", ") + "]\n",
			want: []string{"header:spec:inputs:a config cannot define more than 50 options"},
		},
		{
			name: "50 options",
			src:  "spec:\n  inputs:\n    a:\n      options: [" + strings.TrimSuffix(strings.Repeat("o, ", 50), ", ") + "]\n",
		},
		{
			name:    "options on an array input below 19.0",
			src:     "spec:\n  inputs:\n    tags:\n      type: array\n      options: [docker, shell]\n",
			version: "18.11.9",
			want:    []string{"`tags` input: Options can only be used with string and number inputs"},
		},
		{
			name:    "options on an array input from 19.0",
			src:     "spec:\n  inputs:\n    tags:\n      type: array\n      options: [docker, shell]\n",
			version: "19.0",
		},
		{
			name: "options that are not a sequence",
			src:  "spec:\n  inputs:\n    level:\n      options: low\n",
			want: []string{"header:spec:inputs:level input options should be an array"},
		},
		{
			name: "options that hold a null",
			src:  "spec:\n  inputs:\n    level:\n      options: [low, ~, high]\n",
			want: []string{"header:spec:inputs:level config options array cannot contain null values"},
		},
		{
			name: "options null next to a default",
			src:  "spec:\n  inputs:\n    a:\n      options: null\n      default: x\n",
		},
		{
			name: "options null on a boolean input",
			src:  "spec:\n  inputs:\n    flag:\n      type: boolean\n      options: null\n      default: true\n",
		},
		{
			name: "a default that is not a number",
			src:  "spec:\n  inputs:\n    count:\n      type: number\n      default: five\n",
			want: []string{"`count` input: default value is not a number"},
		},
		{
			name: "a number written as a string",
			src:  "spec:\n  inputs:\n    count:\n      type: number\n      default: \"5\"\n",
		},
		{
			name: "a default that is not a boolean",
			src:  "spec:\n  inputs:\n    verbose:\n      type: boolean\n      default: yes please\n",
			want: []string{"`verbose` input: default value is not a boolean"},
		},
		{
			name: "a default that is not an array",
			src:  "spec:\n  inputs:\n    steps:\n      type: array\n      default: one\n",
			want: []string{"`steps` input: default value is not an array"},
		},
		{
			name: "a default of the wrong type and outside the options",
			src:  "spec:\n  inputs:\n    count:\n      type: number\n      options: [1, 2]\n      default: five\n",
			want: []string{
				"`count` input: default value is not a number",
				"`count` input: `five` cannot be used because it is not in the list of the allowed options",
			},
		},
		{
			name: "a sequence as the default of a string input",
			src:  "spec:\n  inputs:\n    stage:\n      default: [a, b]\n",
		},
		{
			name: "a null default on a number input",
			src:  "spec:\n  inputs:\n    count:\n      type: number\n      default:\n",
		},
		{
			name: "a default outside the options",
			src:  "spec:\n  inputs:\n    level:\n      options: [low, high]\n      default: medium\n",
			want: []string{"`level` input: `medium` cannot be used because it is not in the list of allowed options"},
		},
		{
			name: "a string default against numeric options",
			src:  "spec:\n  inputs:\n    level:\n      options: [1, 2]\n      default: \"1\"\n",
		},
		{
			name: "a number default outside numeric options",
			src:  "spec:\n  inputs:\n    count:\n      type: number\n      options: [1, 2]\n      default: 3\n",
			want: []string{"`count` input: `3` cannot be used because it is not in the list of the allowed options"},
		},
		{
			name: "a float default outside numeric options",
			src:  "spec:\n  inputs:\n    count:\n      type: number\n      options: [1, 2]\n      default: 5.0\n",
			want: []string{"`count` input: `5.0` cannot be used because it is not in the list of the allowed options"},
		},
		{
			name:    "an array default with an element outside the options",
			src:     "spec:\n  inputs:\n    tags:\n      type: array\n      options: [docker, shell]\n      default: [docker, podman]\n",
			version: "19.0",
			want:    []string{`the default of input "tags" is not among its options: podman`},
		},
		{
			name: "a description that is not a scalar",
			src:  "spec:\n  inputs:\n    stage:\n      description: [where, it, runs]\n",
			want: []string{`the description of input "stage" is not a scalar`},
		},
		{
			name: "a regex that is not a string",
			src:  "spec:\n  inputs:\n    level:\n      regex: 5\n",
			want: []string{`the regex of input "level" is not a string`},
		},
		{
			name: "a regex that does not parse at all",
			src:  "spec:\n  inputs:\n    level:\n      regex: '[unclosed'\n",
			want: []string{"`level` input: invalid regular expression"},
		},
		{
			name: "a lookbehind, which RE2 does not have",
			src:  "spec:\n  inputs:\n    level:\n      regex: '(?<=v)\\d+'\n",
			want: []string{"`level` input: invalid regular expression"},
		},
		{
			name: "a backreference, which RE2 does not have",
			src:  "spec:\n  inputs:\n    level:\n      regex: '(a)\\1'\n",
			want: []string{"`level` input: invalid regular expression"},
		},
		{
			name: `a \Z, which RE2 does not have`,
			src:  "spec:\n  inputs:\n    level:\n      regex: '\\A(low|high)\\Z'\n",
			want: []string{"`level` input: invalid regular expression"},
		},
		{
			name: "a regex on a number input",
			src:  "spec:\n  inputs:\n    count:\n      type: number\n      regex: '^\\d+$'\n",
			want: []string{"`count` input: RegEx validation can only be used with string inputs"},
		},
		{
			name:    "a regex on an array input",
			src:     "spec:\n  inputs:\n    tags:\n      type: array\n      regex: '^a$'\n",
			version: "19.0",
			want:    []string{"`tags` input: RegEx validation can only be used with string inputs"},
		},
		{
			name: "an unanchored regex is not an error",
			src:  "spec:\n  inputs:\n    level:\n      default: verylowest\n      regex: (low|high)\n",
		},
		{
			name: "a null input name",
			src:  "spec:\n  inputs:\n    ~:\n      default: x\n",
			want: []string{"header:spec:inputs:input key must be an alphanumeric string"},
		},
		{
			name:    "options on an array input at 19.0 with the default among them",
			src:     "spec:\n  inputs:\n    tags:\n      type: array\n      options: [docker, shell]\n      default: [docker]\n",
			version: "19.0",
		},
		{
			name: "three inputs, three mistakes, one report",
			src: "spec:\n  inputs:\n    stage:\n      type: strng\n" +
				"    count:\n      type: number\n      default: five\n" +
				"    verbose:\n      type: boolean\n      options: [true]\n",
			want: []string{
				"header:spec:inputs:stage input type unknown value: strng",
				"`count` input: default value is not a number",
				"`verbose` input: Options can only be used with",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := specOf(t, tt.src, tt.version)
			if len(diags.Errs) != len(tt.want) {
				t.Fatalf("phase 3b reported %v, want %d diagnostics: %v",
					messages(diags), len(tt.want), tt.want)
			}
			for i, want := range tt.want {
				if !strings.Contains(diags.Errs[i].Msg, want) {
					t.Errorf("diagnostic %d is %q, want it to hold %q", i, diags.Errs[i].Msg, want)
				}
				if code := diags.Errs[i].Code; code != "cfg.spec" {
					t.Errorf("diagnostic %d has code %q, want cfg.spec", i, code)
				}
			}
		})
	}
}

func TestSpecWarnsAboutAnUnanchoredRegex(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pattern string
		warned  bool
	}{
		{name: "nothing anchors it", pattern: "(low|high)", warned: true},
		{name: "^ and $", pattern: "^(low|high)$"},
		{name: `\A and \z`, pattern: `\A(low|high)\z`},
		{name: "the two spellings mixed", pattern: `^(low|high)\z`},
		{name: "only the start", pattern: "^(low|high)", warned: true},
		{name: "only the end", pattern: "(low|high)$", warned: true},
		{name: "an escaped dollar is a literal, not an anchor", pattern: `^cost\$`, warned: true},
		{name: "a literal backslash in front of a real anchor", pattern: `^path\\$`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "spec:\n  inputs:\n    level:\n      regex: '" + tt.pattern + "'\n"
			read, diags := readSpec(t, src, "")
			if !diags.IsEmpty() {
				t.Fatalf("phase 3b refused %q with %v, want an accepted pattern", tt.pattern, messages(diags))
			}
			if read.Spec.Inputs["level"].Pattern == nil {
				t.Errorf("the pattern %q was not compiled into the model", tt.pattern)
			}

			want := 0
			if tt.warned {
				want = 1
			}
			if got := read.Warnings.Len(); got != want {
				t.Fatalf("phase 3b warned %v about %q, want %d warnings",
					messages(read.Warnings), tt.pattern, want)
			}
			if !tt.warned {
				return
			}

			w := read.Warnings.Errs[0]
			if w.Code != "cfg.spec" {
				t.Errorf("the warning has code %q, want cfg.spec", w.Code)
			}
			if !strings.Contains(w.Msg, `input "level" is not anchored`) {
				t.Errorf("the warning is %q, want it to name the input and what is wrong with it", w.Msg)
			}
			if w.Pos.File != "ci.yml" || w.Pos.Line != 4 {
				t.Errorf("the warning is placed at %s, want ci.yml:4", w.Pos)
			}
		})
	}
}

func TestSpecKeepsAnUncompilablePatternOutOfTheModel(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    level:\n      regex: '[unclosed'\n"

	read, diags := readSpec(t, src, "")
	if diags.Len() != 1 {
		t.Fatalf("phase 3b reported %v, want one diagnostic", messages(diags))
	}
	if !read.Warnings.IsEmpty() {
		t.Errorf("phase 3b also warned %v; a pattern that does not compile "+
			"has no anchors to have an opinion about", messages(read.Warnings))
	}
	in := read.Spec.Inputs["level"]
	if in.Regex != "[unclosed" {
		t.Errorf("the model holds the regex %q, want the text as it was written", in.Regex)
	}
	if in.Pattern != nil {
		t.Errorf("the model holds a compiled pattern %v, want none", in.Pattern)
	}
}

func TestSpecPlacesEveryDiagnostic(t *testing.T) {
	t.Parallel()

	const src = "spec:\n" +
		"  inputs:\n" +
		"    stage:\n" +
		"      type: strng\n" +
		"      wrong: yes\n"

	_, diags := specOf(t, src, "")
	if len(diags.Errs) != 2 {
		t.Fatalf("phase 3b reported %v, want two diagnostics", messages(diags))
	}
	for _, want := range []struct {
		line int
		col  int
	}{{4, 7}, {5, 7}} {
		found := false
		for _, e := range diags.Errs {
			if e.Pos.Line == want.line && e.Pos.Col == want.col {
				found = true
			}
		}
		if !found {
			t.Errorf("no diagnostic at ci.yml:%d:%d, got %v", want.line, want.col, positions(diags))
		}
	}
	for _, e := range diags.Errs {
		if e.Pos.File != "ci.yml" {
			t.Errorf("diagnostic %q is placed in %q, want the file it was read from", e.Msg, e.Pos.File)
		}
	}
}

func TestSpecBuildsTheDeclaredModel(t *testing.T) {
	t.Parallel()

	const src = "spec:\n" +
		"  inputs:\n" +
		"    stage:\n" +
		"      default: test\n" +
		"      description: where the job runs\n" +
		"    count:\n" +
		"      type: number\n" +
		"      options: [1, 2]\n" +
		"      default: 1\n" +
		"    token:\n"

	spec, diags := specOf(t, src, "")
	if !diags.IsEmpty() {
		t.Fatalf("phase 3b reported %v, want a header it accepts", messages(diags))
	}
	if got, want := spec.Order, []string{"stage", "count", "token"}; !equal(got, want) {
		t.Errorf("Order = %v, want %v - the order they were declared in", got, want)
	}

	stage := spec.Inputs["stage"]
	if stage.Type != model.InputTypeString {
		t.Errorf("stage is a %s, want a string: an absent type: is a string input", stage.Type)
	}
	if !stage.HasDefault || stage.Default != "test" {
		t.Errorf("stage default = %v (present=%v), want test", stage.Default, stage.HasDefault)
	}
	if stage.Description != "where the job runs" {
		t.Errorf("stage description = %q, want the text of the declaration", stage.Description)
	}
	if stage.Pos.Line != 3 {
		t.Errorf("stage is placed at line %d, want 3", stage.Pos.Line)
	}

	count := spec.Inputs["count"]
	if count.Type != model.InputTypeNumber || len(count.Options) != 2 {
		t.Errorf("count is %+v, want a number input with two options", count)
	}

	if token := spec.Inputs["token"]; token.HasDefault {
		t.Errorf("token is %+v, want an input with no default", token)
	}
}

func TestSpecSaysNothingAboutAFileWithoutAHeader(t *testing.T) {
	t.Parallel()

	read, diags := resolve.Spec(nil, resolve.SpecOptions{})
	if read.Spec != nil {
		t.Errorf("Spec(nil) = %v, want no model", read.Spec)
	}
	if !diags.IsEmpty() {
		t.Errorf("Spec(nil) = %v, want no diagnostics", messages(diags))
	}
	if !read.Warnings.IsEmpty() {
		t.Errorf("Spec(nil) warned %v, want no warnings", messages(read.Warnings))
	}
}

func TestSpecReadsTheRulesOfAnInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		src     string
		version string
		want    []string
	}{
		{
			name: "a rule that only sets a default",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        - default: test\n",
		},
		{
			name: "a default that stands among the options of its rule",
			src: "spec:\n  inputs:\n    level:\n      rules:\n" +
				"        - if: '$CI_COMMIT_BRANCH == \"main\"'\n" +
				"          options: [low, high]\n          default: high\n",
		},
		{
			name: "an empty options list next to a default",
			src:  "spec:\n  inputs:\n    level:\n      rules:\n        - options: []\n          default: whatever\n",
		},
		{
			name: "several rules, the last of them unconditional",
			src: "spec:\n  inputs:\n    tier:\n      rules:\n" +
				"        - if: '$CI_COMMIT_REF_PROTECTED == \"true\"'\n          default: prod\n" +
				"        - if: $CI_MERGE_REQUEST_IID\n          default: review\n" +
				"        - default: dev\n",
		},
		{
			name: "a rule that reads another declared input",
			src: "spec:\n  inputs:\n    other:\n      default: y\n" +
				"    stage:\n      rules:\n        - if: '$[[ inputs.other ]] == \"y\"'\n          default: test\n",
		},
		{
			name: "an input whose name holds a dash, referenced by a rule",
			src: "spec:\n  inputs:\n    my-input:\n      default: y\n" +
				"    stage:\n      rules:\n        - if: '$[[ inputs.my-input ]] == \"y\"'\n          default: test\n",
		},
		{
			name: "an if that reads a CI variable and no input",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        - if: $CI_COMMIT_TAG\n          default: release\n",
		},
		{
			name: "a rule with the largest options list GitLab takes",
			src:  rulesWithOptions(50),
		},
		{
			name:    "rules on the release before the one that has them",
			src:     "spec:\n  inputs:\n    stage:\n      rules:\n        - default: test\n",
			version: "18.6",
			want:    []string{"is available since GitLab 18.7, target version is 18.6"},
		},
		{
			name:    "rules on the release that has them",
			src:     "spec:\n  inputs:\n    stage:\n      rules:\n        - default: test\n",
			version: "18.7",
		},
		{
			name: "rules that are not a sequence",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        if: $CI\n",
			want: []string{"header:spec:inputs:stage:rules config should be an array"},
		},
		{
			name: "a rule that is not a mapping",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        - test\n",
			want: []string{"`stage` input: should be a hash"},
		},
		{
			name: "a key a rule does not take",
			src: "spec:\n  inputs:\n    stage:\n      rules:\n        - if: $CI\n          default: test\n" +
				"        - default: prod\n          when: always\n",
			want: []string{"`stage` input: contains unknown keys: when"},
		},
		{
			name: "the options of a rule that are not a sequence",
			src:  "spec:\n  inputs:\n    level:\n      rules:\n        - options: low\n          default: low\n",
			want: []string{"`level` input: options should be an array"},
		},
		{
			name: "one option more than GitLab takes",
			src:  rulesWithOptions(51),
			want: []string{"`level` input: cannot define more than 50 options"},
		},
		{
			name: "a rule that declares no default",
			src: "spec:\n  inputs:\n    stage:\n      rules:\n        - if: $CI\n          default: test\n" +
				"        - if: $CI_MERGE_REQUEST_IID\n",
			want: []string{"`stage` input: rule must define 'options' with at least one value and a 'default'"},
		},
		{
			name: "a default outside the options of its rule",
			src:  "spec:\n  inputs:\n    level:\n      rules:\n        - options: [low, high]\n          default: medium\n",
			want: []string{"`level` input: default 'medium' must be one of the options"},
		},
		{
			name: "rules next to the options of the input",
			src:  "spec:\n  inputs:\n    level:\n      options: [low, high]\n      rules:\n        - default: low\n",
			want: []string{"header:spec:inputs:level config these keys cannot be used together: options, rules"},
		},
		{
			name: "rules next to the default of the input",
			src:  "spec:\n  inputs:\n    stage:\n      default: test\n      rules:\n        - default: prod\n",
			want: []string{"header:spec:inputs:stage config these keys cannot be used together: default, rules"},
		},
		{
			name: "an input named only inside a string literal is no reference",
			src: "spec:\n  inputs:\n    a:\n      default: x\n    b:\n      rules:\n" +
				"        - if: '$[[ inputs.a ]] == \"$[[ inputs.typo ]]\"'\n          default: y\n",
		},
		{
			name: "a cycle that closes only through a string literal is no cycle",
			src: "spec:\n  inputs:\n    a:\n      rules:\n        - if: '\"$[[ inputs.b ]]\" == \"x\"'\n          default: x\n" +
				"    b:\n      rules:\n        - if: '$[[ inputs.a ]] == \"y\"'\n          default: y\n",
		},
		{
			name: "an undeclared input outside any literal is still reported",
			src: "spec:\n  inputs:\n    b:\n      rules:\n" +
				"        - if: '$[[ inputs.typo ]] == \"x\"'\n          default: y\n",
			want: nil,
		},
		{
			name: "rules with a default and no options",
			src: "spec:\n  inputs:\n    level:\n      rules:\n" +
				"        - if: $CI\n          default: anything\n" +
				"        - default: fallback\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := specOf(t, tt.src, tt.version)
			wantDiagnostics(t, diags, tt.want)
		})
	}
}

func TestSpecNamesTheInputWhenRulesAreTooNewForTheTarget(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    stage:\n      rules:\n        - default: test\n"

	_, diags := specOf(t, src, "18.6")
	if len(diags.Errs) != 1 {
		t.Fatalf("phase 3b reported %v, want one diagnostic about the target version", messages(diags))
	}
	got := diags.Errs[0].Msg
	if !strings.HasPrefix(got, `input "stage": `) {
		t.Errorf(`the gate diagnostic is %q, want it to start with 'input "stage": '; the report names the declaration the boundary was crossed in`, got)
	}
	if !strings.HasSuffix(got, "is available since GitLab 18.7, target version is 18.6") {
		t.Errorf("the gate diagnostic is %q, want it to end with the sentence of SPEC §9.9", got)
	}
}

func TestSpecPlacesARuleDiagnosticAtTheRule(t *testing.T) {
	t.Parallel()

	const head = "spec:\n" +
		"  inputs:\n" +
		"    stage:\n" +
		"      rules:\n" +
		"        - if: $CI\n" +
		"          default: test\n"

	t.Run("a key the rule does not take", func(t *testing.T) {
		t.Parallel()

		_, diags := specOf(t, head+"        - when: always\n", "")
		if len(diags.Errs) != 1 {
			t.Fatalf("phase 3b reported %v, want one diagnostic about the second rule: its unknown key, and not its missing default", messages(diags))
		}
		e := diags.Errs[0]
		if !strings.Contains(e.Msg, "contains unknown keys: when") || e.Pos != errs.At("ci.yml", 7, 11) {
			t.Errorf("phase 3b reported %q at %s, want the key when: at ci.yml:7:11", e.Msg, e.Pos)
		}
	})

	t.Run("a rule as a whole", func(t *testing.T) {
		t.Parallel()

		_, diags := specOf(t, head+"        - if: $CI_MERGE_REQUEST_IID\n", "")
		if len(diags.Errs) != 1 {
			t.Fatalf("phase 3b reported %v, want one diagnostic about the second rule", messages(diags))
		}
		e := diags.Errs[0]
		if !strings.Contains(e.Msg, "default") {
			t.Errorf("phase 3b reported %q, want the missing default of the second rule", e.Msg)
		}
		if e.Pos.File != "ci.yml" || e.Pos.Line != 7 {
			t.Errorf("diagnostic %q sits at %s, want line 7 of ci.yml - the rule it is about, not the input at line 3 or the rules: key at line 4",
				e.Msg, e.Pos)
		}
	})
}

func TestSpecSkipsTheCustomChecksOfARuleWithAnErrorOfItsOwn(t *testing.T) {
	t.Parallel()

	type finding struct {
		code  string
		frags []string
	}
	unknownWhen := finding{"cfg.spec", []string{"`stage` input: contains unknown keys: when"}}

	const head = "spec:\n  inputs:\n    m:\n      default: v\n    a:\n"

	tests := []struct {
		name string
		src  string
		want []finding
	}{
		{
			name: "an unknown key keeps a missing default unsaid",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        - if: $CI\n          when: always\n",
			want: []finding{unknownWhen},
		},
		{
			name: "an unknown key keeps a default outside the options unsaid",
			src: "spec:\n  inputs:\n    stage:\n      rules:\n" +
				"        - options: [a, b]\n          default: zeta\n          when: always\n",
			want: []finding{unknownWhen},
		},
		{
			name: "an unknown key keeps an options list over the limit unsaid",
			src:  strings.Replace(rulesWithOptions(51), "level", "stage", 1) + "          when: always\n",
			want: []finding{unknownWhen},
		},
		{
			name: "an if that is not an expression keeps a missing default unsaid",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        - if: '$CI = \"a\"'\n",
			want: []finding{{"cfg.rules", []string{"if"}}},
		},
		{
			name: "an empty rule says it is blank and nothing else",
			src:  head + "      rules:\n        - {}\n",
			want: []finding{{"cfg.spec", []string{"`a` input: can't be blank"}}},
		},
		{
			name: "an empty rule next to a sound one",
			src:  head + "      rules:\n        - {}\n        - if: '$[[ inputs.m ]] == \"v\"'\n          default: p\n",
			want: []finding{{"cfg.spec", []string{"`a` input: can't be blank"}}},
		},
		{
			name: "options that are not a list say so and nothing else",
			src:  head + "      rules:\n        - if: '$[[ inputs.m ]] == \"v\"'\n          options: foo\n          default: foo\n",
			want: []finding{{"cfg.spec", []string{"`a` input: options should be an array"}}},
		},
		{
			name: "options and no default",
			src:  head + "      rules:\n        - if: '$[[ inputs.m ]] == \"v\"'\n          options: [x, y]\n",
			want: []finding{{"cfg.spec", []string{"`a` input: rule must define 'options' with at least one value and a 'default'"}}},
		},
		{
			name: "a default outside the options of its rule",
			src:  head + "      rules:\n        - if: '$[[ inputs.m ]] == \"v\"'\n          default: z\n          options: [x, y]\n",
			want: []finding{{"cfg.spec", []string{"`a` input: default 'z' must be one of the options"}}},
		},
		{
			name: "a rule default is compared to its options raw, not as text",
			src: head + "      type: string\n      rules:\n" +
				"        - if: '$[[ inputs.m ]] == \"v\"'\n          default: 1\n          options: [\"1\"]\n",
			want: []finding{{"cfg.spec", []string{"`a` input: default '1' must be one of the options"}}},
		},
		{
			name: "a rule with options null and a default",
			src:  head + "      rules:\n        - if: '$[[ inputs.m ]] == \"v\"'\n          options: null\n          default: p\n",
		},
		{
			name: "a rule with options null and no default",
			src:  head + "      rules:\n        - if: '$[[ inputs.m ]] == \"v\"'\n          options: null\n",
			want: []finding{{"cfg.spec", []string{"`a` input: rule must define 'options' with at least one value and a 'default'"}}},
		},
		{
			name: "a float default among float options",
			src: head + "      type: number\n      rules:\n" +
				"        - if: '$[[ inputs.m ]] == \"v\"'\n          default: 5.0\n          options: [5.0]\n",
		},
		{
			name: "the guard is per rule: the next rule is still judged",
			src: "spec:\n  inputs:\n    stage:\n      rules:\n" +
				"        - if: $CI\n          when: always\n" +
				"        - options: [a, b]\n          default: zeta\n",
			want: []finding{unknownWhen, {"cfg.spec", []string{"`stage` input: default 'zeta' must be one of the options"}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := specOf(t, tt.src, "")
			if len(diags.Errs) != len(tt.want) {
				t.Fatalf("phase 3b reported %v, want %d diagnostics", messages(diags), len(tt.want))
			}
			for i, w := range tt.want {
				e := diags.Errs[i]
				if e.Code != w.code {
					t.Errorf("diagnostic %d (%q) has code %q, want %s", i, e.Msg, e.Code, w.code)
				}
				for _, frag := range w.frags {
					if !strings.Contains(e.Msg, frag) {
						t.Errorf("diagnostic %d is %q, want it to hold %q", i, e.Msg, frag)
					}
				}
			}
		})
	}
}

func TestSpecBuildsTheRulesOfAnInput(t *testing.T) {
	t.Parallel()

	const src = "spec:\n" +
		"  inputs:\n" +
		"    tier:\n" +
		"      rules:\n" +
		"        - if: '$CI_COMMIT_BRANCH == \"main\"'\n" +
		"          options: [prod, staging]\n" +
		"          default: prod\n" +
		"        - options: []\n" +
		"          default: dev\n" +
		"        - default: fallback\n"

	spec, diags := specOf(t, src, "")
	if !diags.IsEmpty() {
		t.Fatalf("phase 3b reported %v, want a declaration it accepts", messages(diags))
	}

	tier := spec.Inputs["tier"]
	if tier == nil {
		t.Fatal("the model holds no input named tier")
	}
	if len(tier.Rules) != 3 {
		t.Fatalf("tier carries %d rules, want the three it declares: %+v", len(tier.Rules), tier.Rules)
	}

	got := []string{
		asString(tier.Rules[0].Default), asString(tier.Rules[1].Default), asString(tier.Rules[2].Default),
	}
	if want := []string{"prod", "dev", "fallback"}; !equal(got, want) {
		t.Errorf("the defaults of the rules are %v, want %v - the order they were declared in", got, want)
	}

	first := tier.Rules[0]
	if first.If != `$CI_COMMIT_BRANCH == "main"` {
		t.Errorf("rule 1 carries the condition %q, want the text of the declaration", first.If)
	}
	if len(first.Options) != 2 {
		t.Errorf("rule 1 carries %d options, want the two it declares: %v", len(first.Options), first.Options)
	}
	if !first.HasDefault {
		t.Error("rule 1 carries no default, and it declares one; HasDefault is what tells an explicit null from an absent key")
	}
	if first.Pos.Line != 5 {
		t.Errorf("rule 1 is placed at line %d, want 5 - a diagnostic about a rule is placed from here", first.Pos.Line)
	}

	if second := tier.Rules[1]; second.If != "" || len(second.Options) != 0 || !second.HasDefault {
		t.Errorf("rule 2 is %+v, want a rule with no condition, no options and a default", second)
	}
	if third := tier.Rules[2]; third.If != "" || len(third.Options) != 0 || third.Pos.Line != 10 {
		t.Errorf("rule 3 is %+v, want an unconditional rule with a default, placed at line 10", third)
	}

	if tier.HasDefault || tier.Options != nil {
		t.Errorf("tier carries a static default (%v, present=%v) or static options (%v); the input declares rules and neither of those",
			tier.Default, tier.HasDefault, tier.Options)
	}
}

func TestSpecKeepsTheRulesOfEveryInputApart(t *testing.T) {
	t.Parallel()

	const src = "spec:\n" +
		"  inputs:\n" +
		"    a:\n      rules:\n        - default: one\n" +
		"    b:\n      rules:\n        - if: $CI\n          default: two\n        - default: three\n" +
		"    c:\n      default: plain\n"

	spec, diags := specOf(t, src, "")
	if !diags.IsEmpty() {
		t.Fatalf("phase 3b reported %v, want a header it accepts", messages(diags))
	}
	if got, want := len(spec.Inputs["a"].Rules), 1; got != want {
		t.Errorf("input a carries %d rules, want %d", got, want)
	}
	if got, want := len(spec.Inputs["b"].Rules), 2; got != want {
		t.Errorf("input b carries %d rules, want %d", got, want)
	}
	if got := spec.Inputs["c"].Rules; got != nil {
		t.Errorf("input c carries %v, want no rules at all: it declares none", got)
	}
}

func rulesWithOptions(n int) string {
	options := make([]string, 0, n)
	for i := range n {
		options = append(options, fmt.Sprintf("o%d", i+1))
	}

	return "spec:\n  inputs:\n    level:\n      rules:\n" +
		"        - options: [" + strings.Join(options, ", ") + "]\n" +
		"          default: o1\n"
}

func wantDiagnostics(t *testing.T, diags errs.List, want []string) {
	t.Helper()

	if len(diags.Errs) != len(want) {
		t.Fatalf("phase 3b reported %v, want %d diagnostics: %v", messages(diags), len(want), want)
	}
	for i, w := range want {
		if !strings.Contains(diags.Errs[i].Msg, w) {
			t.Errorf("diagnostic %d is %q, want it to hold %q", i, diags.Errs[i].Msg, w)
		}
		if code := diags.Errs[i].Code; code != "cfg.spec" {
			t.Errorf("diagnostic %d has code %q, want cfg.spec", i, code)
		}
	}
}

func asString(v any) string {
	s, isString := v.(string)
	if !isString {
		return fmt.Sprintf("%v(%T)", v, v)
	}

	return s
}

func messages(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, e.Msg)
	}

	return out
}

func positions(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, e.Pos.String())
	}

	return out
}

func TestSpecWarnsWithCfgInputrefsAboutWhatTheServerAccepts(t *testing.T) {
	t.Parallel()

	const below = "which is declared below it: GitLab evaluates the inputs in declaration order, so the rule sees %s only when a value is passed for it"
	tests := []struct {
		name string
		src  string
		want []string
		why  string
	}{
		{
			name: "a rule that reads an input nobody declared",
			src:  "spec:\n  inputs:\n    stage:\n      rules:\n        - if: '$[[ inputs.missing ]] == \"y\"'\n          default: test\n",
			want: []string{`rule 1 of input stage references an undefined input missing`},
			why:  "ADR-0112 text, now a Warn: the server reads the missing input as nil",
		},
		{
			name: "an undeclared input in the second rule",
			src: "spec:\n  inputs:\n    stage:\n      rules:\n        - if: $CI\n          default: test\n" +
				"        - if: '$[[ inputs.typo ]] == \"x\"'\n          default: prod\n",
			want: []string{`rule 2 of input stage references an undefined input typo`},
			why:  "the number is the rule's own",
		},
		{
			name: "a rule that reads an input declared below it",
			src: "spec:\n  inputs:\n    a:\n      rules:\n        - if: '$[[ inputs.b ]] == \"y\"'\n          default: x\n" +
				"    b:\n      default: y\n",
			want: []string{"rule 1 of input a reads input b, " + fmt.Sprintf(below, "b")},
			why:  "ADR-0443: a forward reference that is no cycle",
		},
		{
			name: "a rule that reads an input declared above it",
			src: "spec:\n  inputs:\n    b:\n      default: y\n" +
				"    a:\n      rules:\n        - if: '$[[ inputs.b ]] == \"y\"'\n          default: x\n",
			why: "control: the declaration order the server evaluates in",
		},
		{
			name: "two inputs whose rules read each other",
			src: "spec:\n  inputs:\n    a:\n      rules:\n        - if: '$[[ inputs.b ]] == \"y\"'\n          default: x\n" +
				"    b:\n      rules:\n        - if: '$[[ inputs.a ]] == \"y\"'\n          default: y\n",
			want: []string{`the rules of input a form a cycle: a -> b -> a`},
			why:  "the forward reference lies on the cycle and is not printed apart",
		},
		{
			name: "an input whose rule reads itself",
			src:  "spec:\n  inputs:\n    a:\n      rules:\n        - if: '$[[ inputs.a ]] == \"y\"'\n          default: x\n",
			want: []string{`the rules of input a form a cycle: a -> a`},
			why:  "a self-reference is a cycle, not a forward reference",
		},
		{
			name: "a forward reference next to a cycle elsewhere",
			src: "spec:\n  inputs:\n    c:\n      rules:\n        - if: '$[[ inputs.d ]] == \"y\"'\n          default: x\n" +
				"    d:\n      default: y\n" +
				"    a:\n      rules:\n        - if: '$[[ inputs.a ]] == \"y\"'\n          default: x\n",
			want: []string{
				"rule 1 of input c reads input d, " + fmt.Sprintf(below, "d"),
				`the rules of input a form a cycle: a -> a`,
			},
			why: "the suppression is per cycle, not per file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			read, diags := readSpec(t, tt.src, "")
			if !diags.IsEmpty() {
				t.Fatalf("phase 3b blocked with %v, want only warnings: %s", messages(diags), tt.why)
			}
			var got []string
			for _, w := range read.Warnings.Errs {
				if w.Code != "cfg.inputrefs" {
					continue
				}
				got = append(got, strings.ReplaceAll(w.Msg, `"`, ""))
				if w.Pos.File != "ci.yml" || w.Pos.Line == 0 {
					t.Errorf("warning %q is placed at %s, want a line of ci.yml", w.Msg, w.Pos)
				}
			}
			if len(got) != len(tt.want) {
				t.Fatalf("cfg.inputrefs warnings = %q, want %q (%s)", got, tt.want, tt.why)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("warning %d = %q\nwant %q (%s)", i, got[i], tt.want[i], tt.why)
				}
			}
			if again, _ := readSpec(t, tt.src, ""); strings.Join(messages(again.Warnings), "\n") != strings.Join(messages(read.Warnings), "\n") {
				t.Errorf("a second read gives %q, want the same warnings in the same order", messages(again.Warnings))
			}
		})
	}
}

func TestSpecKeepsTheCompileDetailOfARegexInTheHint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pattern string
		detail  string
	}{
		{"an unclosed bracket", `[unclosed`, `missing closing ]: "[unclosed"`},
		{"a lookbehind", `(?<=v)\d+`, "invalid named capture"},
		{"a backreference", `(a)\1`, "invalid escape sequence"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := specOf(t, "spec:\n  inputs:\n    level:\n      regex: '"+tt.pattern+"'\n", "")
			if diags.Len() != 1 {
				t.Fatalf("phase 3b reported %v, want one diagnostic", messages(diags))
			}
			got := diags.Errs[0]
			if got.Msg != "`level` input: invalid regular expression" {
				t.Errorf("message = %q, want the server's text", got.Msg)
			}
			if !strings.Contains(got.Hint, tt.detail) {
				t.Errorf("hint = %q, want the compile detail %q", got.Hint, tt.detail)
			}
		})
	}
}

func TestSpecRefusesARuleIfAsTheServerDoes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  string
		cond   string
		want   string
		hasHnt string
	}{
		{name: "a broken expression", input: "a", cond: "$A ==", want: "`a` input: if invalid expression syntax"},
		{name: "an input name with a dash", input: "my-input", cond: "$A ==", want: "header:spec:inputs:my-`input` input: if invalid expression syntax"},
		{name: "100 tokens", input: "a", cond: tokenExpr(t, 100), want: "`a` input: if invalid expression syntax", hasHnt: tooManyTokens},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "spec:\n  inputs:\n    " + tt.input + ":\n      rules:\n        - if: '" + tt.cond + "'\n          default: x\n"
			read, diags := readSpec(t, src, "")

			if diags.Len() != 1 {
				t.Fatalf("phase 3b reported %v, want one diagnostic", messages(diags))
			}
			got := diags.Errs[0]
			if got.Msg != tt.want {
				t.Errorf("message = %q\nwant %q", got.Msg, tt.want)
			}
			if got.Code != "cfg.rules" {
				t.Errorf("code = %q, want cfg.rules: an if of a rule is read under cfg.rules", got.Code)
			}
			if !strings.Contains(got.Hint, tt.hasHnt) {
				t.Errorf("hint = %q, want it to hold %q", got.Hint, tt.hasHnt)
			}
			if line := strings.Count(strings.SplitN(src, "- if:", 2)[0], "\n") + 1; got.Pos.Line != line {
				t.Errorf("positioned at %s, want line %d, the rule", got.Pos, line)
			}
			if limits := codeOnly(read.Warnings, limitsCode); len(limits) != 0 {
				t.Errorf("warnings = %v, want no cfg.limits", messages(read.Warnings))
			}
		})
	}
}

func TestValuesMatchAnUnanchoredRegexAnywhereInTheValue(t *testing.T) {
	t.Parallel()

	t.Log("expectation from GitLab 18.11 source, Ci::Inputs::Builder regex check: the pattern is matched, not anchored (tail 378)")

	tests := []struct {
		name    string
		pattern string
		match   bool
	}{
		{name: "an unanchored pattern finds a digit inside", pattern: "[0-9]", match: true},
		{name: "an anchored pattern refuses the same value", pattern: "^[0-9]$"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "spec:\n  inputs:\n    x:\n      regex: '" + tt.pattern + "'\n"
			_, diags := settle(t, src, carried(resolve.SourceInputFlag, map[string]any{"x": "x5y"}))
			if tt.match {
				wantValues(t, diags, nil)

				return
			}
			wantValues(t, diags, []string{`gives input "x" a value that does not match its regex "` + tt.pattern + `"`})
		})
	}
}
