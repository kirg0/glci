package resolve_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/resolve"
)

func TestValuesTakesTheFirstOfTheFiveSources(t *testing.T) {
	t.Parallel()

	const src = "spec:\n" +
		"  inputs:\n" +
		"    a:\n      default: from-default\n" +
		"    b:\n      default: from-default\n" +
		"    c:\n      default: from-default\n" +
		"    d:\n      default: from-default\n" +
		"    e:\n      default: from-default\n"

	res, diags := settle(t, src,
		carried(resolve.SourceIncludeInputs, map[string]any{
			"a": "from-include",
		}),
		carried(resolve.SourceInputFlag, map[string]any{
			"a": "from-flag", "b": "from-flag",
		}),
		carried(resolve.SourceInputFile, map[string]any{
			"a": "from-file", "b": "from-file", "c": "from-file",
		}),
		carried(resolve.SourceTemplateInputs, map[string]any{
			"a": "from-template", "b": "from-template", "c": "from-template", "d": "from-template",
		}),
	)

	if !diags.IsEmpty() {
		t.Fatalf("phase 3b reported %v, want values it accepts", messages(diags))
	}
	want := map[string]any{
		"a": "from-include",
		"b": "from-flag",
		"c": "from-file",
		"d": "from-template",
		"e": "from-default",
	}
	if diff := cmp.Diff(want, res.Values); diff != "" {
		t.Errorf("the settled values differ from the order of SPEC §9.3.6 (-want +got):\n%s", diff)
	}
}

func TestValuesStaysWithTheSourceThatCarriedTheName(t *testing.T) {
	t.Parallel()

	t.Run("a null falls through to the default and not to the next source", func(t *testing.T) {
		t.Parallel()

		res, diags := settle(t, "spec:\n  inputs:\n    x:\n      default: from-default\n",
			carried(resolve.SourceIncludeInputs, map[string]any{"x": nil}),
			carried(resolve.SourceInputFlag, map[string]any{"x": "from-flag"}))

		if !diags.IsEmpty() {
			t.Fatalf("phase 3b reported %v, want values it accepts", messages(diags))
		}
		if got := res.Values["x"]; got != "from-default" {
			t.Errorf("x settled as %v, want from-default: the include: entry spoke for x and said nothing", got)
		}
	})

	t.Run("a null on a required input is the input nobody passed", func(t *testing.T) {
		t.Parallel()

		_, diags := settleIncluded(t, "spec:\n  inputs:\n    x:\n",
			carried(resolve.SourceIncludeInputs, map[string]any{"x": nil}),
			carried(resolve.SourceInputFlag, map[string]any{"x": "from-flag"}))

		wantValues(t, diags, []string{
			`no value was provided for the required input "x"`,
			`input "x" is declared here and takes no default`,
		})
	})
}

func TestValuesReadsWhatCountsAsProvided(t *testing.T) {
	t.Parallel()

	const withRules = "spec:\n  inputs:\n    x:\n      rules:\n        - if: $CI\n          default: from-rule\n"
	const required = "spec:\n  inputs:\n    x:\n"
	const optional = "spec:\n  inputs:\n    x:\n      default: from-default\n"

	tests := []struct {
		name     string
		src      string
		values   map[string]any
		want     any
		settled  bool
		wantDiag []string
	}{
		{
			name:    "a name no source wrote takes the default",
			src:     optional,
			values:  map[string]any{"other": "1"},
			want:    "from-default",
			settled: true,
			wantDiag: []string{
				`--input passes "other", which the file does not declare`,
			},
		},
		{
			name:    "a name written with nothing after it takes the default",
			src:     optional,
			values:  map[string]any{"x": nil},
			want:    "from-default",
			settled: true,
		},
		{
			name:    "the empty string on an input with rules is not a value",
			src:     withRules,
			values:  map[string]any{"x": ""},
			want:    nil,
			settled: true,
		},
		{
			name:    "the empty string on an input without rules is a value",
			src:     optional,
			values:  map[string]any{"x": ""},
			want:    "",
			settled: true,
		},
		{
			name:    "the empty string satisfies a required input",
			src:     required,
			values:  map[string]any{"x": ""},
			want:    "",
			settled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := settle(t, tt.src, carried(resolve.SourceInputFlag, tt.values))

			wantValues(t, diags, tt.wantDiag)
			got, settled := res.Values["x"]
			if settled != tt.settled {
				t.Fatalf("x is settled=%v (as %v), want settled=%v", settled, got, tt.settled)
			}
			if settled && got != tt.want {
				t.Errorf("x settled as %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestValuesReadsRequirednessStructurally(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		src      string
		required bool
	}{
		{
			name:     "no default and no rules",
			src:      "spec:\n  inputs:\n    x:\n",
			required: true,
		},
		{
			name: "a default of its own",
			src:  "spec:\n  inputs:\n    x:\n      default: d\n",
		},
		{
			name: "a default written as null",
			src:  "spec:\n  inputs:\n    x:\n      default:\n",
		},
		{
			name: "a rule with an unreachable condition and a default",
			src: "spec:\n  inputs:\n    x:\n      rules:\n" +
				"        - if: '\"a\" == \"b\"'\n          default: from-rule\n",
		},
		{
			name: "a rule whose default is written as null",
			src:  "spec:\n  inputs:\n    x:\n      rules:\n        - if: $CI\n          default:\n",
		},
		{
			name: "one rule of three carries a default",
			src: "spec:\n  inputs:\n    x:\n      rules:\n" +
				"        - if: $CI_COMMIT_TAG\n          default: tagged\n" +
				"        - if: $CI_MERGE_REQUEST_IID\n          default: review\n" +
				"        - default: dev\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var want []string
			if tt.required {
				want = []string{
					`no value was provided for the required input "x"`,
					`input "x" is declared here and takes no default`,
				}
			}

			_, diags := settleIncluded(t, tt.src)
			wantValues(t, diags, want)
		})
	}
}

func TestValuesTreatsAnInputWhoseRulesCarryNoDefaultAsRequired(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      rules:\n        - if: $CI\n          options: [a, b]\n"

	spec, diags := specOf(t, src, "")
	if len(diags.Errs) != 1 || !strings.Contains(diags.Errs[0].Msg, "rule must define") {
		t.Fatalf("reading the header reported %v, want the one diagnostic about a rule with no default", messages(diags))
	}

	_, diags = resolve.Values(spec, resolve.ValuesOptions{Target: target(t, ""), At: includedAt()})
	wantValues(t, diags, []string{
		`no value was provided for the required input "x"`,
		`input "x" is declared here and takes no default`,
	})
}

func TestValuesSettlesAnInputFromItsFirstMatchingRule(t *testing.T) {
	t.Parallel()

	const bySize = "spec:\n  inputs:\n    mode:\n      type: string\n" +
		"    size:\n      rules:\n" +
		"        - if: '$[[ inputs.mode ]] == \"prod\"'\n          default: big\n" +
		"        - if: '$[[ inputs.mode ]] == \"dev\"'\n          default: small\n"

	const firstWins = "spec:\n  inputs:\n    mode:\n      default: a\n" +
		"    x:\n      rules:\n" +
		"        - if: '$[[ inputs.mode ]] == \"a\"'\n          default: first\n" +
		"        - if: '$[[ inputs.mode ]] == \"a\"'\n          default: second\n" +
		"        - default: fallback\n"

	const readsBelow = "spec:\n  inputs:\n    x:\n      rules:\n" +
		"        - if: '$[[ inputs.mode ]] == \"prod\"'\n          default: from-rule\n" +
		"    mode:\n      default: prod\n"

	const readsAbove = "spec:\n  inputs:\n    mode:\n      default: prod\n" +
		"    x:\n      rules:\n" +
		"        - if: '$[[ inputs.mode ]] == \"prod\"'\n          default: from-rule\n"

	const readsARuleAbove = "spec:\n  inputs:\n    a:\n      rules:\n        - default: p\n" +
		"    b:\n      rules:\n" +
		"        - if: '$[[ inputs.a ]] == \"p\"'\n          default: saw-p\n" +
		"        - default: missed\n"

	const ruleOptions = "spec:\n  inputs:\n    mode:\n      default: a\n" +
		"    x:\n      rules:\n" +
		"        - if: '$[[ inputs.mode ]] == \"a\"'\n          options: [p, q]\n          default: p\n"

	tests := []struct {
		name     string
		src      string
		values   map[string]any
		want     map[string]any
		wantDiag []string
	}{
		{
			name:   "the rule whose condition holds gives its default",
			src:    bySize,
			values: map[string]any{"mode": "prod"},
			want:   map[string]any{"mode": "prod", "size": "big"},
		},
		{
			name:   "the second rule holds when the first does not",
			src:    bySize,
			values: map[string]any{"mode": "dev"},
			want:   map[string]any{"mode": "dev", "size": "small"},
		},
		{
			name:   "no rule holds and the input settles as nil",
			src:    bySize,
			values: map[string]any{"mode": "test"},
			want:   map[string]any{"mode": "test", "size": nil},
		},
		{
			name: "the first rule that holds wins over a later one that holds too",
			src:  firstWins,
			want: map[string]any{"mode": "a", "x": "first"},
		},
		{
			name:   "a rule with no if matches whatever came before it",
			src:    firstWins,
			values: map[string]any{"mode": "b"},
			want:   map[string]any{"mode": "b", "x": "fallback"},
		},
		{
			name: "an input declared below and not passed is nil to the rule",
			src:  readsBelow,
			want: map[string]any{"mode": "prod", "x": nil},
		},
		{
			name:   "an input declared below is seen when it was passed",
			src:    readsBelow,
			values: map[string]any{"mode": "prod"},
			want:   map[string]any{"mode": "prod", "x": "from-rule"},
		},
		{
			name: "an input declared above is seen with its settled default",
			src:  readsAbove,
			want: map[string]any{"mode": "prod", "x": "from-rule"},
		},
		{
			name: "an input declared above is seen with the value its own rule gave",
			src:  readsARuleAbove,
			want: map[string]any{"a": "p", "b": "saw-p"},
		},
		{
			name: "a CI variable in the if is nil",
			src: "spec:\n  inputs:\n    x:\n      rules:\n" +
				"        - if: '$CI == null'\n          default: no-ci\n" +
				"        - default: ci\n",
			want: map[string]any{"x": "no-ci"},
		},
		{
			name:   "the empty string on an input with rules falls to its rules",
			src:    "spec:\n  inputs:\n    x:\n      rules:\n        - default: from-rule\n",
			values: map[string]any{"x": ""},
			want:   map[string]any{"x": "from-rule"},
		},
		{
			name:   "a passed value outranks the default of the matched rule",
			src:    ruleOptions,
			values: map[string]any{"x": "q"},
			want:   map[string]any{"mode": "a", "x": "q"},
		},
		{
			name:   "a passed value is held to the options of the matched rule",
			src:    ruleOptions,
			values: map[string]any{"x": "z"},
			want:   map[string]any{"mode": "a", "x": "z"},
			wantDiag: []string{
				"`x` input: `z` cannot be used because it is not in the list of allowed options",
				`rule 1 of input "x" matched, and the value provided for it is not among its options: z`,
			},
		},
		{
			name:   "the options of a rule that did not hold bind nothing",
			src:    ruleOptions,
			values: map[string]any{"mode": "b", "x": "z"},
			want:   map[string]any{"mode": "b", "x": "z"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := settle(t, tt.src, carried(resolve.SourceIncludeInputs, tt.values))

			wantValues(t, diags, tt.wantDiag)
			if !res.Warnings.IsEmpty() {
				t.Errorf("phase 3b warned %v, want nothing", messages(res.Warnings))
			}
			if diff := cmp.Diff(tt.want, res.Values); diff != "" {
				t.Errorf("settled values (-want +got):\n%s", diff)
			}
		})
	}
}

func TestValuesJudgesTheDefaultOfTheMatchedRule(t *testing.T) {
	t.Parallel()

	const regexHeader = "spec:\n  inputs:\n    x:\n      regex: ^a\n      rules:\n        - default: bcd\n"

	tests := []struct {
		name     string
		src      string
		values   map[string]any
		wantDiag []string
	}{
		{
			name:     "a default of the wrong type",
			src:      "spec:\n  inputs:\n    x:\n      type: number\n      rules:\n        - default: abc\n",
			wantDiag: []string{`the default of rule 1 of input "x" is not a number`},
		},
		{
			name:     "a default the regex refuses, nothing passed",
			src:      regexHeader,
			wantDiag: []string{`the default of rule 1 of input "x" does not match its regex "^a"`},
		},
		{
			name:     "a default the regex refuses, a good value passed",
			src:      regexHeader,
			values:   map[string]any{"x": "abc"},
			wantDiag: []string{`the default of rule 1 of input "x" does not match its regex "^a"`},
		},
		{
			name: "a bad default on a rule that did not match",
			src: "spec:\n  inputs:\n    mode:\n      default: a\n" +
				"    x:\n      regex: ^a\n      rules:\n" +
				"        - if: '$[[ inputs.mode ]] == \"z\"'\n          default: bcd\n" +
				"        - default: abc\n",
		},
		{
			name: "a null default is not judged",
			src:  "spec:\n  inputs:\n    x:\n      type: number\n      rules:\n        - default:\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := settle(t, tt.src, carried(resolve.SourceIncludeInputs, tt.values))
			wantValues(t, diags, tt.wantDiag)
		})
	}
}

func TestValuesRefusesTheOptionsOfARuleOnATypeThatTakesNone(t *testing.T) {
	t.Parallel()

	const refusal = "`flag` input: Options can only be used with"

	const header = "spec:\n  inputs:\n    mode:\n      default: a\n" +
		"    flag:\n      type: boolean\n      rules:\n" +
		"        - if: '$[[ inputs.mode ]] == \"a\"'\n          options: [true, false]\n          default: true\n"

	tests := []struct {
		name     string
		values   map[string]any
		wantDiag []string
	}{
		{
			name:     "nothing passed: the default of the matched rule is refused",
			wantDiag: []string{refusal},
		},
		{
			name:     "a value passed: the value and the default are refused apart",
			values:   map[string]any{"flag": false},
			wantDiag: []string{refusal, refusal},
		},
		{
			name:   "the rule did not match",
			values: map[string]any{"mode": "b", "flag": false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := settle(t, header, carried(resolve.SourceIncludeInputs, tt.values))
			wantValues(t, diags, tt.wantDiag)
		})
	}
}

func TestValuesPlacesARuleDefaultFindingAtItsDefaultKey(t *testing.T) {
	t.Parallel()

	const head = "spec:\n  inputs:\n    mode:\n      default: a\n    x:\n"
	const rule = "      rules:\n        - if: '$[[ inputs.mode ]] == \"a\"'\n"

	tests := []struct {
		name string
		src  string
		want string
		line int
	}{
		{
			name: "the type",
			src:  head + "      type: number\n" + rule + "          default: abc\n",
			want: "is not a number",
			line: 9,
		},
		{
			name: "the regex of the declaration",
			src:  head + "      regex: ^a\n" + rule + "          default: bcd\n",
			want: "does not match its regex",
			line: 9,
		},
		{
			name: "options on a type that takes none",
			src:  head + "      type: boolean\n" + rule + "          options: [true]\n          default: true\n",
			want: "Options can only be used with",
			line: 10,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := settle(t, tt.src)
			wantValues(t, diags, []string{tt.want})
			if got, want := diags.Errs[0].Pos, errs.At("ci.yml", tt.line, 11); got != want {
				t.Errorf("the finding sits at %s, want %s - the default: key, not the rule at line 8", got, want)
			}
		})
	}
}

func TestValuesTakesAnIfThatDoesNotEvaluateAsAMiss(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		cond string
	}{
		{name: "an unknown lexeme", cond: `$[[ inputs.mode ]] = "a"`},
		{name: "an unmatched parenthesis", cond: `($[[ inputs.mode ]] == "a"`},
		{name: "a literal RE2 does not compile", cond: `$[[ inputs.mode ]] =~ /[a/`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "spec:\n  inputs:\n    mode:\n      default: a\n" +
				"    x:\n      rules:\n" +
				"        - if: '" + tt.cond + "'\n          default: from-bad-rule\n" +
				"        - default: from-next-rule\n"
			spec, _ := specOf(t, src, "")
			if spec == nil {
				t.Fatalf("the header %q read to no spec at all", src)
			}

			res, diags := resolve.Values(spec, resolve.ValuesOptions{Target: target(t, "")})
			wantValues(t, diags, nil)
			if got := res.Values["x"]; got != "from-next-rule" {
				t.Errorf("x settled as %#v, want from-next-rule: a rule whose if does not evaluate did not match", got)
			}
		})
	}
}

func TestValuesReportsAnIfGitLabDoesNotSurvive(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    flag:\n      type: boolean\n      default: true\n" +
		"    x:\n      rules:\n" +
		"        - if: '\"x\" =~ $[[ inputs.flag ]]'\n          default: from-rule\n" +
		"        - default: fallback\n"

	_, diags := settle(t, src)
	wantValues(t, diags, []string{`rule 1 of input "x" cannot be evaluated`})
}

func TestValuesReadsDollarInputsAsTheWholeContext(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      rules:\n" +
		"        - if: $inputs\n          default: seen\n" +
		"        - default: empty\n" +
		"    mode:\n      default: a\n"

	t.Run("nothing passed and nothing settled above", func(t *testing.T) {
		t.Parallel()

		res, diags := settle(t, src)
		wantValues(t, diags, nil)
		if got := res.Values["x"]; got != "empty" {
			t.Errorf("x settled as %#v, want empty: $inputs is {} and {} is not present?", got)
		}
	})

	t.Run("a value passed for an input below", func(t *testing.T) {
		t.Parallel()

		res, diags := settle(t, src, carried(resolve.SourceIncludeInputs, map[string]any{"mode": "b"}))
		wantValues(t, diags, nil)
		if got := res.Values["x"]; got != "seen" {
			t.Errorf("x settled as %#v, want seen: $inputs holds the passed mode", got)
		}
	})
}

func TestValuesRunsEveryCheckOnOneValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   string
		value any
		want  []string
	}{
		{
			name: "options and regex, in that order",
			src: "spec:\n  inputs:\n    x:\n      options: [low, high]\n" +
				"      regex: ^(low|high)$\n",
			value: "medium",
			want: []string{
				"`x` input: `medium` cannot be used because it is not in the list of allowed options",
				`gives input "x" a value that does not match its regex "^(low|high)$"`,
			},
		},
		{
			name:  "type and options, in that order",
			src:   "spec:\n  inputs:\n    x:\n      type: number\n      options: [1, 2]\n",
			value: "five",
			want: []string{
				`gives input "x" a value that is not a number`,
				"`x` input: `five` cannot be used because it is not in the list of the allowed options",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := settle(t, tt.src, carried(resolve.SourceInputFlag, map[string]any{"x": tt.value}))
			wantValues(t, diags, tt.want)
		})
	}
}

func TestValuesChecksTheTypeOfAValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		decl   string
		source string
		value  any
		want   []string
	}{
		{name: "a number on a string input", decl: "", value: int64(5)},
		{name: "a boolean on a string input", decl: "", value: true},
		{name: "a sequence on a string input", decl: "", value: []any{"a", "b"}},
		{name: "a string on a string input", decl: "", value: "text"},

		{name: "a number on a number input", decl: "      type: number\n", value: int64(5)},
		{name: "a float on a number input", decl: "      type: number\n", value: 1.5},
		{name: "a number written as a string", decl: "      type: number\n", value: "5"},
		{
			name: "a word on a number input", decl: "      type: number\n", value: "five",
			want: []string{`gives input "x" a value that is not a number`},
		},
		{
			name: "a boolean on a number input", decl: "      type: number\n", value: true,
			want: []string{`gives input "x" a value that is not a number`},
		},

		{name: "a boolean on a boolean input", decl: "      type: boolean\n", value: false},
		{name: "a boolean written as a string", decl: "      type: boolean\n", value: "true"},
		{
			name: "the other spelling of yes", decl: "      type: boolean\n", value: "yes",
			want: []string{`gives input "x" a value that is not a boolean`},
		},

		{name: "a sequence on an array input", decl: "      type: array\n", value: []any{"a", "b"}},
		{
			name: "a number on an array input, off the flag", decl: "      type: array\n",
			value: int64(5),
			want:  []string{`gives input "x" a value that is not an array`},
		},
		{
			name: "an array written as JSON", decl: "      type: array\n",
			source: resolve.SourceIncludeInputs, value: `["a","b"]`,
		},
		{
			name: "a scalar on an array input", decl: "      type: array\n",
			source: resolve.SourceIncludeInputs, value: "one",
			want: []string{`gives input "x" a value that is not an array`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			source := tt.source
			if source == "" {
				source = resolve.SourceInputFlag
			}
			src := "spec:\n  inputs:\n    x:\n" + tt.decl
			_, diags := settle(t, src, carried(source, map[string]any{"x": tt.value}))
			wantValues(t, diags, tt.want)
		})
	}
}

func TestValuesChecksTheOptionsOfAValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		decl    string
		version string
		value   any
		want    []string
	}{
		{name: "a string among its options", decl: "      options: [low, high]\n", value: "low"},
		{
			name: "a string outside its options", decl: "      options: [low, high]\n", value: "medium",
			want: []string{"`x` input: `medium` cannot be used because it is not in the list of allowed options"},
		},
		{
			name: "a string against numeric options", decl: "      options: [1, 2]\n", value: "1",
		},
		{name: "a number among its options", decl: "      type: number\n      options: [1, 2]\n", value: int64(2)},
		{
			name:  "a number outside its options",
			decl:  "      type: number\n      options: [1, 2]\n",
			value: int64(3),
			want:  []string{"`x` input: `3` cannot be used because it is not in the list of the allowed options"},
		},
		{
			name:  "a float outside numeric options is spelled as Ruby spells it",
			decl:  "      type: number\n      options: [1]\n",
			value: float64(5),
			want:  []string{"`x` input: `5.0` cannot be used because it is not in the list of the allowed options"},
		},
		{
			name:    "every element of an array is asked",
			decl:    "      type: array\n      options: [docker, shell]\n",
			version: "19.0",
			value:   []any{"docker", "shell"},
		},
		{
			name:    "the elements outside the options are named, all of them",
			decl:    "      type: array\n      options: [docker, shell]\n",
			version: "19.0",
			value:   []any{"docker", "podman", "cri-o"},
			want:    []string{`gives input "x" a value outside its options: podman, cri-o`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "spec:\n  inputs:\n    x:\n" + tt.decl
			_, diags := settleWith(t, src, tt.version, resolve.ValuesOptions{
				Sources: []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"x": tt.value})},
			})
			wantValues(t, diags, tt.want)
		})
	}
}

func TestValuesChecksTheRegexOfAValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pattern string
		value   any
		want    []string
	}{
		{name: "an anchored pattern that matches", pattern: "^(low|high)$", value: "low"},
		{
			name: "an anchored pattern that does not", pattern: "^(low|high)$", value: "medium",
			want: []string{`gives input "x" a value that does not match its regex "^(low|high)$"`},
		},
		{
			name: "an unanchored pattern matches a substring", pattern: "(low|high)", value: "verylowest",
		},
		{
			name: "a padded number is text and stays text", pattern: "^7$", value: "007",
			want: []string{`gives input "x" a value that does not match its regex "^7$"`},
		},
		{
			name: "a number rendered as text matches", pattern: "^7$", value: int64(7),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "spec:\n  inputs:\n    x:\n      regex: '" + tt.pattern + "'\n"
			_, diags := settle(t, src, carried(resolve.SourceInputFlag, map[string]any{"x": tt.value}))
			wantValues(t, diags, tt.want)
		})
	}
}

func TestValuesSaysNothingAboutAPatternThatDidNotCompile(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      regex: '[unclosed'\n"

	spec, diags := specOf(t, src, "")
	if len(diags.Errs) != 1 || !strings.Contains(diags.Errs[0].Msg, "does not compile") {
		t.Fatalf("reading the header reported %v, want the one diagnostic about a pattern that does not compile", messages(diags))
	}

	_, diags = resolve.Values(spec, resolve.ValuesOptions{
		Target:  target(t, ""),
		Sources: []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"x": "anything at all"})},
	})
	wantValues(t, diags, nil)
}

func TestValuesReportsADefaultThatDoesNotMatchItsRegex(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      default: medium\n      regex: ^(low|high)$\n"

	t.Run("with no value passed over it", func(t *testing.T) {
		t.Parallel()

		res, diags := settle(t, src)

		wantValues(t, diags, []string{`the default of input "x" does not match its regex "^(low|high)$"`})
		if got := res.Values["x"]; got != "medium" {
			t.Errorf("x settled as %v, want medium: a bad default is still the default", got)
		}
		if pos := diags.Errs[0].Pos; pos.File != "ci.yml" || pos.Line != 3 {
			t.Errorf("the diagnostic sits at %s, want ci.yml:3 - the declaration it is about", pos)
		}
	})

	t.Run("with a good value passed over it", func(t *testing.T) {
		t.Parallel()

		_, diags := settle(t, src, carried(resolve.SourceInputFlag, map[string]any{"x": "low"}))
		wantValues(t, diags, []string{`the default of input "x" does not match its regex "^(low|high)$"`})
	})
}

func TestValuesSaysWhereTheValueCameFromAndWhereItWasDeclared(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      options: [low, high]\n"

	const caller = "root.yml"
	entry := errs.At(caller, 2, 5)
	key := errs.At(caller, 4, 7)

	_, diags := settleWith(t, src, "", resolve.ValuesOptions{
		At: entry,
		Sources: []resolve.ValueSource{{
			Name:   resolve.SourceIncludeInputs,
			Values: map[string]any{"x": "medium"},
			Pos:    errs.At(caller, 3, 5),
			At:     map[string]errs.Position{"x": key},
		}},
	})

	wantValues(t, diags, []string{
		"`x` input: `medium` cannot be used because it is not in the list of allowed options",
		`input "x" is declared here with options the value provided for it is not in: medium`,
	})
	if got := diags.Errs[0].Pos; got != key {
		t.Errorf("the value is reported at %s, want %s - the key the consumer wrote", got, key)
	}
	if got := diags.Errs[1].Pos; got.File != "ci.yml" || got.Line != 3 {
		t.Errorf("the declaration is reported at %s, want ci.yml:3 - the input of the component", got)
	}
}

func TestValuesFallsBackToTheIncludeEntryForASourceWithNoPosition(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      type: number\n"

	entry := errs.At("root.yml", 2, 5)
	_, diags := settleWith(t, src, "", resolve.ValuesOptions{
		At:      entry,
		Sources: []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"x": "five"})},
	})

	wantValues(t, diags, []string{
		`--input gives input "x" a value that is not a number`,
		`input "x" is declared here as a number`,
	})
	if got := diags.Errs[0].Pos; got != entry {
		t.Errorf("the value is reported at %s, want %s - the include: entry that attached the file", got, entry)
	}
}

func TestValuesSaysItOnceWhenBothPlacesAreTheSame(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      type: number\n"

	_, diags := settle(t, src, carried(resolve.SourceInputFlag, map[string]any{"x": "five"}))

	wantValues(t, diags, []string{`--input gives input "x" a value that is not a number`})
	if got := diags.Errs[0].Pos; got.File != "ci.yml" || got.Line != 3 {
		t.Errorf("the diagnostic sits at %s, want ci.yml:3 - the declaration, which is all there is", got)
	}
}

func TestValuesPlacesWhatItCan(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      default: d\n"
	unknown := carried(resolve.SourceInputFlag, map[string]any{"typo": "1"})

	t.Run("a value off the command line about a name nobody declared", func(t *testing.T) {
		t.Parallel()

		_, diags := settle(t, src, unknown)

		wantValues(t, diags, []string{`--input passes "typo", which the file does not declare`})
		if got := diags.Errs[0].Pos; !got.IsZero() {
			t.Errorf("the diagnostic sits at %s, want no position: --input has no line in a file, and the name it passed has no declaration either", got)
		}
	})

	t.Run("the same name passed to a file that was attached", func(t *testing.T) {
		t.Parallel()

		_, diags := settleIncluded(t, src, unknown)

		wantValues(t, diags, []string{`--input passes "typo", which the file does not declare`})
		if got := diags.Errs[0].Pos; got != includedAt() {
			t.Errorf("the diagnostic sits at %s, want %s - the include: entry the file was attached by", got, includedAt())
		}
	})
}

func TestValuesReportsUnknownNamesOnce(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      default: d\n"

	t.Run("several names, one sentence, sorted", func(t *testing.T) {
		t.Parallel()

		res, diags := settle(t, src, carried(resolve.SourceInputFlag, map[string]any{
			"zeta": "1", "alpha": "2", "x": "ok",
		}))

		wantValues(t, diags, []string{`--input passes "alpha", "zeta", which the file does not declare`})
		if got := res.Values["x"]; got != "ok" {
			t.Errorf("x settled as %v, want ok", got)
		}
	})

	t.Run("each source speaks for itself", func(t *testing.T) {
		t.Parallel()

		_, diags := settle(t, src,
			carried(resolve.SourceIncludeInputs, map[string]any{"typo": "1"}),
			carried(resolve.SourceTemplateInputs, map[string]any{"other": "2"}))

		wantValues(t, diags, []string{
			`include:inputs passes "typo", which the file does not declare`,
			`template.inputs passes "other", which the file does not declare`,
		})
	})

	t.Run("a file that declares nothing declares no names", func(t *testing.T) {
		t.Parallel()

		res, diags := resolve.Values(nil, resolve.ValuesOptions{
			Target:  target(t, ""),
			Sources: []resolve.ValueSource{carried(resolve.SourceIncludeInputs, map[string]any{"stage": "test"})},
		})

		if len(diags.Errs) != 1 {
			t.Fatalf("phase 3b reported %v, want one diagnostic", messages(diags))
		}
		if !strings.Contains(diags.Errs[0].Msg, `include:inputs passes "stage"`) {
			t.Errorf("the diagnostic is %q, want it to name the source and the name it passed", diags.Errs[0].Msg)
		}
		if res.Values == nil {
			t.Error("Values returned no map at all; a file that declares nothing settles nothing, which is an empty map")
		}
	})
}

func TestValuesPlacesAnUnknownNameAtTheKeyItWasWritten(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      default: d\n"

	const caller = "root.yml"
	mapping := errs.At(caller, 3, 5)
	typo := errs.At(caller, 4, 7)
	other := errs.At(caller, 5, 7)

	source := func(values map[string]any, at map[string]errs.Position) resolve.ValueSource {
		return resolve.ValueSource{
			Name: resolve.SourceIncludeInputs, Values: values, Pos: mapping, At: at,
		}
	}

	t.Run("one name is placed at itself", func(t *testing.T) {
		t.Parallel()

		_, diags := settleWith(t, src, "", resolve.ValuesOptions{
			Sources: []resolve.ValueSource{source(
				map[string]any{"typo": "1"}, map[string]errs.Position{"typo": typo})},
		})

		wantValues(t, diags, []string{`include:inputs passes "typo"`})
		if got := diags.Errs[0].Pos; got != typo {
			t.Errorf("the diagnostic sits at %s, want %s - the key that was misspelled", got, typo)
		}
	})

	t.Run("two names are placed at the mapping that holds them", func(t *testing.T) {
		t.Parallel()

		_, diags := settleWith(t, src, "", resolve.ValuesOptions{
			Sources: []resolve.ValueSource{source(
				map[string]any{"typo": "1", "other": "2"},
				map[string]errs.Position{"typo": typo, "other": other})},
		})

		wantValues(t, diags, []string{`include:inputs passes "other", "typo"`})
		if got := diags.Errs[0].Pos; got != mapping {
			t.Errorf("the diagnostic sits at %s, want %s - the inputs: mapping the two names stand in", got, mapping)
		}
	})
}

func TestValuesReportsInDeclarationOrder(t *testing.T) {
	t.Parallel()

	const src = "spec:\n" +
		"  inputs:\n" +
		"    zulu:\n      type: number\n" +
		"    alpha:\n      type: number\n" +
		"    mike:\n      type: number\n"

	_, diags := settle(t, src, carried(resolve.SourceInputFlag, map[string]any{
		"zulu": "no", "alpha": "no", "mike": "no",
	}))

	wantValues(t, diags, []string{
		`gives input "zulu" a value that is not a number`,
		`gives input "alpha" a value that is not a number`,
		`gives input "mike" a value that is not a number`,
	})
}

func TestValuesKeepsTwoResolvesApart(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      default: d\n"

	spec, diags := specOf(t, src, "")
	if !diags.IsEmpty() {
		t.Fatalf("reading the header reported %v, want a header it accepts", messages(diags))
	}

	first, firstDiags := resolve.Values(spec, resolve.ValuesOptions{
		Target:  target(t, ""),
		Sources: []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"x": "one"})},
	})
	second, secondDiags := resolve.Values(spec, resolve.ValuesOptions{
		Target:  target(t, ""),
		Sources: []resolve.ValueSource{carried(resolve.SourceIncludeInputs, map[string]any{"x": "two"})},
	})

	if !firstDiags.IsEmpty() || !secondDiags.IsEmpty() {
		t.Fatalf("phase 3b reported %v and %v, want values it accepts", messages(firstDiags), messages(secondDiags))
	}
	if first.Values["x"] != "one" || second.Values["x"] != "two" {
		t.Errorf("two settlings of one model gave %v and %v, want one and two", first.Values["x"], second.Values["x"])
	}
	if in := spec.Inputs["x"]; in.Default != "d" {
		t.Errorf("the declaration now holds the default %v, want d: settling reads the model and does not write to it", in.Default)
	}
}

func TestIncludeInputsReadsWhatTheEntryPassed(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "spec:\n  inputs:\n    stage:\n---\na:\n  script: echo\n",
	})
	const src = "include:\n" +
		"  - local: /ci/a.yml\n" +
		"    inputs:\n" +
		"      stage: test\n" +
		"      count: 5\n" +
		"      verbose: true\n" +
		"      steps: [a, b]\n"

	res, diags := run(t, root, src)
	if got := messages(diags); len(got) != 1 ||
		got[0] != `include:inputs passes "count", "verbose", "steps", which the file does not declare` {
		t.Fatalf("phase 3 = %v, want the one diagnostic about the three undeclared names", got)
	}
	if len(res.Files) != 1 {
		t.Fatalf("fetched %v, want one file", names(res))
	}

	file := res.Files[0]
	if file.IncludedAt != errs.At(rootFile, 2, 5) {
		t.Errorf("the file was attached at %s, want %s:2:5 - the local: key of the entry", file.IncludedAt, rootFile)
	}
	if file.InputsPos != errs.At(rootFile, 3, 5) {
		t.Errorf("the inputs: key is at %s, want %s:3:5", file.InputsPos, rootFile)
	}

	passed := resolve.IncludeInputs(file)
	if passed.Name != resolve.SourceIncludeInputs {
		t.Errorf("the source is named %q, want %q", passed.Name, resolve.SourceIncludeInputs)
	}
	if passed.Pos != file.InputsPos {
		t.Errorf("the source is placed at %s, want the inputs: key at %s", passed.Pos, file.InputsPos)
	}
	want := map[string]any{
		"stage":   "test",
		"count":   uint64(5),
		"verbose": true,
		"steps":   []any{"a", "b"},
	}
	if diff := cmp.Diff(want, passed.Values); diff != "" {
		t.Errorf("the values passed differ (-want +got):\n%s\nthe type of a value is what phase 3b judges", diff)
	}
	for name, line := range map[string]int{"stage": 4, "count": 5, "verbose": 6, "steps": 7} {
		if got := passed.At[name]; got != errs.At(rootFile, line, 7) {
			t.Errorf("the key %s is placed at %s, want %s:%d:7", name, got, rootFile, line)
		}
	}
}

func TestIncludeInputsSettlesAComponentAcrossTwoFiles(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "spec:\n  inputs:\n    stage:\n      options: [test, build]\n" +
			"---\na:\n  stage: $[[ inputs.stage ]]\n",
	})
	const src = "include:\n  - local: /ci/a.yml\n    inputs:\n      stage: deploy\n"

	res, diags := run(t, root, src)
	if got := messages(diags); len(got) != 2 {
		t.Fatalf("phase 3 = %v, want the value and the declaration named once each", got)
	}
	if len(res.Files) != 1 {
		t.Fatalf("fetched %v, want one file", names(res))
	}
	file := res.Files[0]

	read, diags := resolve.Spec(file.Specs, resolve.SpecOptions{Target: target(t, "")})
	if !diags.IsEmpty() {
		t.Fatalf("reading the header of the component reported %v, want a header it accepts", messages(diags))
	}

	_, diags = resolve.Values(read.Spec, resolve.ValuesOptions{
		Target:  target(t, ""),
		Sources: []resolve.ValueSource{resolve.IncludeInputs(file)},
		At:      file.IncludedAt,
	})

	wantValues(t, diags, []string{
		"`stage` input: `deploy` cannot be used because it is not in the list of allowed options",
		`input "stage" is declared here with options the value provided for it is not in: deploy`,
	})
	if got, want := diags.Errs[0].Pos, errs.At(rootFile, 4, 7); got != want {
		t.Errorf("the value is reported at %s, want %s - the key of the consumer", got, want)
	}
	if got, want := diags.Errs[1].Pos, errs.At("ci/a.yml", 3, 5); got != want {
		t.Errorf("the declaration is reported at %s, want %s - the input of the component", got, want)
	}
}

func TestIncludeInputsRefusesAnInputsKeyThatIsNotAMapping(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo\n"})

	for _, src := range []string{
		"include:\n  - local: /ci/a.yml\n    inputs: [stage]\n",
		"include:\n  - local: /ci/a.yml\n    inputs: 5\n",
	} {
		t.Run(strings.TrimSuffix(strings.TrimPrefix(src, "include:\n  - local: /ci/a.yml\n    "), "\n"), func(t *testing.T) {
			t.Parallel()

			res, diags := run(t, root, src)

			if len(diags.Errs) != 1 {
				t.Fatalf("phase 3 = %v, want one diagnostic", messages(diags))
			}
			if code := diags.Errs[0].Code; code != "inc.inputs" {
				t.Errorf("the diagnostic has code %q, want inc.inputs", code)
			}
			if !strings.Contains(diags.Errs[0].Msg, "include: inputs is not a mapping of input names") {
				t.Errorf("the diagnostic is %q, want it to say what the key should have been", diags.Errs[0].Msg)
			}
			if got, want := diags.Errs[0].Pos, errs.At(rootFile, 3, 5); got != want {
				t.Errorf("the diagnostic sits at %s, want %s - the inputs: key", got, want)
			}

			if len(res.Files) != 1 {
				t.Fatalf("fetched %v, want the file to be attached anyway", names(res))
			}
			passed := resolve.IncludeInputs(res.Files[0])
			if passed.Values != nil {
				t.Errorf("the source carries %v, want nothing: the key was already refused", passed.Values)
			}
			if passed.Pos != errs.At(rootFile, 3, 5) {
				t.Errorf("the source is placed at %s, want the inputs: key that was refused", passed.Pos)
			}
		})
	}
}

func TestIncludeInputsOfAnEntryThatPassedNone(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo\n"})

	tests := []struct {
		name   string
		src    string
		wantAt errs.Position
	}{
		{
			name: "no inputs: key at all",
			src:  "include:\n  - local: /ci/a.yml\n",
		},
		{
			name:   "an inputs: key with nothing after it",
			src:    "include:\n  - local: /ci/a.yml\n    inputs:\n",
			wantAt: errs.At(rootFile, 3, 5),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := run(t, root, tt.src)
			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
			}
			if len(res.Files) != 1 {
				t.Fatalf("fetched %v, want one file", names(res))
			}

			file := res.Files[0]
			if file.Inputs != nil {
				t.Errorf("the file carries the inputs node %v, want none", file.Inputs)
			}
			if file.InputsPos != tt.wantAt {
				t.Errorf("the inputs: key is at %s, want %s", file.InputsPos, tt.wantAt)
			}
			passed := resolve.IncludeInputs(file)
			if passed.Name != resolve.SourceIncludeInputs || passed.Values != nil {
				t.Errorf("the source is %+v, want a source of include:inputs carrying nothing", passed)
			}
		})
	}
}

func TestIncludeInputsReachEveryFileOfAnExpansion(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "spec:\n  inputs:\n    stage:\n---\na:\n  script: echo a\n",
		"ci/b.yml": "spec:\n  inputs:\n    stage:\n---\nb:\n  script: echo b\n",
		"ci/c.yml": "spec:\n  inputs:\n    stage:\n---\nc:\n  script: echo c\n",
	})
	const src = "include:\n  - local: /ci/*.yml\n    inputs:\n      stage: test\n"

	res, diags := run(t, root, src)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	if got := names(res); !equal(got, []string{"ci/a.yml", "ci/b.yml", "ci/c.yml"}) {
		t.Fatalf("fetched %v, want the three files the pattern matched", got)
	}

	for _, file := range res.Files {
		passed := resolve.IncludeInputs(file)
		if got := passed.Values["stage"]; got != "test" {
			t.Errorf("%s was passed stage=%v, want test - one entry passes its values to every file it matched", file.Name, got)
		}
		if file.IncludedAt != errs.At(rootFile, 2, 5) {
			t.Errorf("%s was attached at %s, want %s:2:5 - the entry that wrote the pattern", file.Name, file.IncludedAt, rootFile)
		}
		if got, want := passed.At["stage"], errs.At(rootFile, 4, 7); got != want {
			t.Errorf("%s reports its value of stage at %s, want %s", file.Name, got, want)
		}
	}
}

func TestValuesRefusesAStringOnAnArrayInputFromTheFlag(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    steps:\n      type: array\n"

	advice := []string{
		`--input gives input "steps" a value that is not an array; pass an array as --input steps:json=VAL`,
		`input "steps" is declared here as an array, and the value provided for it is not one`,
	}
	plain := func(source string) []string {
		return []string{
			source + ` gives input "steps" a value that is not an array`,
			`input "steps" is declared here as an array, and the value provided for it is not one`,
		}
	}

	tests := []struct {
		name    string
		source  string
		text    bool
		value   any
		want    []string
		advises bool
	}{
		{
			name:   "a sequence off --input is the value the type wants",
			source: resolve.SourceInputFlag,
			value:  []any{"a", "b"},
		},
		{
			name:    "text off --input that does not read as JSON",
			source:  resolve.SourceInputFlag,
			text:    true,
			value:   "[a]",
			want:    advice,
			advises: true,
		},
		{
			name:    "text off --input that does read as JSON",
			source:  resolve.SourceInputFlag,
			text:    true,
			value:   `["a"]`,
			want:    advice,
			advises: true,
		},
		{
			name:   "a string off --input that arrived parsed carries no advice",
			source: resolve.SourceInputFlag,
			value:  "a",
			want:   plain("--input"),
		},
		{
			name:   "the same text through --input-file is coerced as usual",
			source: resolve.SourceInputFile,
			value:  `["a"]`,
		},
		{
			name:   "text through --input-file that does not read as JSON",
			source: resolve.SourceInputFile,
			value:  "[a]",
			want:   plain("--input-file"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			source := carried(tt.source, map[string]any{"steps": tt.value})
			if tt.text {
				source.Text = map[string]bool{"steps": true}
			}

			_, diags := settleIncluded(t, src, source)

			wantValues(t, diags, tt.want)

			var advised bool
			for _, e := range diags.Errs {
				advised = advised || strings.Contains(e.Msg, "steps:json=")
			}
			if advised != tt.advises {
				t.Errorf("the report %v names the :json= form = %v, want %v; the advice belongs to a value that arrived as text and to nothing else",
					messages(diags), advised, tt.advises)
			}
		})
	}
}

func settle(t *testing.T, src string, sources ...resolve.ValueSource) (resolve.ValuesResult, errs.List) {
	t.Helper()

	return settleWith(t, src, "", resolve.ValuesOptions{Sources: sources})
}

func settleIncluded(t *testing.T, src string, sources ...resolve.ValueSource) (resolve.ValuesResult, errs.List) {
	t.Helper()

	return settleWith(t, src, "", resolve.ValuesOptions{Sources: sources, At: includedAt()})
}

func includedAt() errs.Position {
	return errs.At("root.yml", 2, 5)
}

func settleWith(t *testing.T, src, version string, opts resolve.ValuesOptions) (resolve.ValuesResult, errs.List) {
	t.Helper()

	spec, diags := specOf(t, src, version)
	if !diags.IsEmpty() {
		t.Fatalf("reading the header %q reported %v; the values of a header that does not read cannot be settled",
			src, messages(diags))
	}
	opts.Target = target(t, version)

	return resolve.Values(spec, opts)
}

func carried(name string, values map[string]any) resolve.ValueSource {
	return resolve.ValueSource{Name: name, Values: values}
}

func wantValues(t *testing.T, diags errs.List, want []string) {
	t.Helper()

	if len(diags.Errs) != len(want) {
		t.Fatalf("phase 3b reported %v, want %d diagnostics: %v", messages(diags), len(want), want)
	}
	for i, w := range want {
		if !strings.Contains(diags.Errs[i].Msg, w) {
			t.Errorf("diagnostic %d is %q, want it to hold %q", i, diags.Errs[i].Msg, w)
		}
		if code := diags.Errs[i].Code; code != "inc.inputs" {
			t.Errorf("diagnostic %d has code %q, want inc.inputs", i, code)
		}
	}
}
