package resolve_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
)

var inputsTypedGroups = []string{"inputs", "limits"}

type inputsDivergence struct {
	glciSays  []string
	glciWarns []string
	tail      int
	why       string
}

var knownInputsTypedDivergences = map[string]inputsDivergence{
	"inputs/04_rule_unknown_key": {
		glciSays:  []string{"rule 1 of input \"a\" does not take a key \"when\"; a rule takes default, if and options"},
		glciWarns: nil,
		tail:      179,
		why:       "glci words an unknown rule key its own way, the server says \"contains unknown keys\"",
	},
	"inputs/05_rule_not_mapping": {
		glciSays:  []string{"rule 1 of input \"a\" is not a mapping of keys", "no value was provided for the required input \"a\""},
		glciWarns: nil,
		tail:      179,
		why:       "glci words a non-mapping rule its own way and adds the required-input diagnostic the server does not give",
	},
	"inputs/06_rules_not_sequence": {
		glciSays:  []string{"the rules of input \"a\" are not a sequence", "no value was provided for the required input \"a\""},
		glciWarns: nil,
		tail:      179,
		why:       "glci words rules that are not a sequence its own way and adds the required-input diagnostic the server does not give",
	},
	"inputs/08_rule_only_if": {
		glciSays:  []string{"`a` input: rule must define 'options' with at least one value and a 'default'", "no value was provided for the required input \"a\""},
		glciWarns: nil,
		tail:      179,
		why:       "glci adds the required-input diagnostic after the server text for a rule with only an if",
	},
	"inputs/10_rule_name_with_dash": {
		glciSays:  []string{"`my-input` input: if invalid expression syntax"},
		glciWarns: nil,
		tail:      179,
		why:       "glci prints the input name as written, the server cuts the address at the dash: header:spec:inputs:my-`input`",
	},
	"inputs/11_rule_if_101_tokens": {
		glciSays:  nil,
		glciWarns: []string{"`a` input: if has more than 99 tokens; GitLab refuses an expression of 100 tokens or more with invalid expression syntax"},
		tail:      189,
		why:       "glci warns with cfg.limits about 99 tokens, the server refuses with if invalid expression syntax",
	},
	"inputs/14_rule_default_regex_mismatch": {
		glciSays:  []string{"the default of rule 1 of input \"a\" does not match its regex \"^[0-9]+$\""},
		glciWarns: nil,
		tail:      630,
		why:       "glci words a rule default failing its regex its own way",
	},
	"inputs/15_rule_default_number_mismatch": {
		glciSays:  []string{"the default of rule 1 of input \"a\" is not a number"},
		glciWarns: nil,
		tail:      630,
		why:       "glci words a rule default that is not a number its own way",
	},
	"inputs/16_decl_default_not_number": {
		glciSays:  []string{"the default of input \"a\" is not a number"},
		glciWarns: nil,
		tail:      223,
		why:       "glci words a declaration default that is not a number its own way",
	},
	"inputs/17_decl_default_not_boolean": {
		glciSays:  []string{"the default of input \"a\" is not a boolean"},
		glciWarns: nil,
		tail:      223,
		why:       "glci words a declaration default that is not a boolean its own way",
	},
	"inputs/18_decl_options_51": {
		glciSays:  []string{"input \"a\" declares 51 options; GitLab takes at most 50"},
		glciWarns: nil,
		tail:      223,
		why:       "glci words the 51 options refusal its own way",
	},
	"inputs/19_decl_options_with_null": {
		glciSays:  []string{"the options of input \"a\" hold a null value"},
		glciWarns: nil,
		tail:      223,
		why:       "glci words the null in options refusal its own way",
	},
	"inputs/20_decl_unknown_key": {
		glciSays:  []string{"input \"a\" does not take a key \"foo\"; a declaration takes default, description, options, regex, rules and type"},
		glciWarns: nil,
		tail:      223,
		why:       "glci words an unknown declaration key its own way",
	},
	"inputs/21_decl_null_name": {
		glciSays:  nil,
		glciWarns: nil,
		tail:      223,
		why:       "glci accepts a null input name, the server refuses it",
	},
	"inputs/23_decl_regex_invalid": {
		glciSays:  []string{"the regex of input \"a\" does not compile: missing closing ): \"(\""},
		glciWarns: nil,
		tail:      223,
		why:       "glci words an invalid regular expression its own way",
	},
	"inputs/25_decl_not_mapping": {
		glciSays:  []string{"input \"a\" is not a mapping of keys", "no value was provided for the required input \"a\""},
		glciWarns: nil,
		tail:      223,
		why:       "glci words a declaration that is not a mapping its own way and adds the required-input diagnostic",
	},
	"inputs/29_header_spec_scalar": {
		glciSays:  []string{"spec: is not a mapping of keys"},
		glciWarns: nil,
		tail:      250,
		why:       "glci words spec: that is not a mapping its own way",
	},
	"inputs/30_header_spec_sequence": {
		glciSays:  []string{"spec: is not a mapping of keys"},
		glciWarns: nil,
		tail:      250,
		why:       "glci words spec: that is not a mapping its own way",
	},
	"inputs/31_header_unknown_key": {
		glciSays:  nil,
		glciWarns: nil,
		tail:      250,
		why:       "glci accepts an unknown header key, the server refuses it",
	},
	"inputs/32_header_spec_unknown_key": {
		glciSays:  nil,
		glciWarns: nil,
		tail:      250,
		why:       "glci accepts an unknown spec key, the server refuses it",
	},
	"inputs/33_header_description_257": {
		glciSays:  nil,
		glciWarns: nil,
		tail:      250,
		why:       "glci accepts a description over 256 characters, the server refuses it",
	},
	"inputs/34_header_description_not_string": {
		glciSays:  nil,
		glciWarns: nil,
		tail:      250,
		why:       "glci accepts a description that is not a string, the server refuses it",
	},
	"inputs/35_header_spec_inputs_not_mapping": {
		glciSays:  []string{"spec:inputs is not a mapping of input names"},
		glciWarns: nil,
		tail:      250,
		why:       "glci words spec:inputs that is not a mapping its own way",
	},
	"inputs/36_interp_one_part": {
		glciSays:  nil,
		glciWarns: nil,
		tail:      189,
		why:       "glci accepts an interpolation with one part, the server refuses it",
	},
	"inputs/38_interp_six_array_indices": {
		glciSays:  []string{"unknown interpolation provided: `a[0][0][0][0][0][0]` in `inputs.a[0][0][0][0][0][0]`"},
		glciWarns: nil,
		tail:      189,
		why:       "glci answers unknown interpolation where the server counts array indices",
	},
	"inputs/40_interp_10001_blocks": {
		glciSays:  nil,
		glciWarns: nil,
		tail:      189,
		why:       "glci accepts 10001 interpolation blocks, the server refuses them",
	},
	"limits/01_job_rules_exists_51": {
		glciSays:  nil,
		glciWarns: []string{"jobs:job:rules:rule:exists config has too many entries (maximum 50)"},
		tail:      189,
		why:       "glci warns with cfg.limits where the server refuses the 51st exists entry",
	},
	"limits/02_job_rules_changes_51": {
		glciSays:  nil,
		glciWarns: []string{"jobs:job:rules:rule:changes config has too many entries (maximum 50)"},
		tail:      189,
		why:       "glci warns with cfg.limits where the server refuses the 51st changes entry",
	},
	"limits/03_include_rules_exists_paths_51": {
		glciSays:  []string{"Local file `a.yml` does not exist!"},
		glciWarns: nil,
		tail:      189,
		why:       "glci reads the rules:exists paths of an include as a missing local file, the server accepts the 51 paths",
	},
	"limits/04_job_rules_if_101_tokens": {
		glciSays:  nil,
		glciWarns: []string{"jobs:job:rules:rule if has more than 99 tokens; GitLab refuses an expression of 100 tokens or more with invalid expression syntax"},
		tail:      189,
		why:       "glci warns with cfg.limits about 99 tokens, the server refuses with if invalid expression syntax",
	},
}

// Ratchet: changes with knownInputsTypedDivergences in one diff; growth moves the border
const inputsTypedDivergenceRatchet = 30

type inputsTypedCase struct {
	key    string
	input  []byte
	answer *includeAnswerFile
}

func loadInputsTypedCases(t *testing.T) []inputsTypedCase {
	t.Helper()

	var cases []inputsTypedCase
	for _, group := range inputsTypedGroups {
		root := filepath.Join("..", "..", "testdata", "typed", group)
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatalf("reading %s: %v", root, err)
		}
		for _, d := range entries {
			if !d.IsDir() {
				continue
			}
			dir := filepath.Join(root, d.Name())
			input, err := os.ReadFile(filepath.Join(dir, "input.yml"))
			if err != nil {
				t.Fatalf("%s/%s: %v", group, d.Name(), err)
			}
			cases = append(cases, inputsTypedCase{key: group + "/" + d.Name(), input: input, answer: readIncludeAnswer(t, dir)})
		}
	}
	if len(cases) == 0 {
		t.Fatal("testdata/typed/inputs and testdata/typed/limits hold no cases")
	}

	return cases
}

func resolveInputsCase(t *testing.T, tc inputsTypedCase) *resolve.State {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{Flag: gitlabver.OracleInstance().String()})
	if target.Version.String() != gitlabver.OracleInstance().String() {
		t.Fatalf("target = %s, want the oracle instance %s", target.Version, gitlabver.OracleInstance())
	}
	st := &resolve.State{
		File:   rootFile,
		Source: tc.input,
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	phases := realPhases()
	phases[2] = resolve.NewIncludePhase(resolve.NewLocalLoader(repo(t, nil)), nil, resolve.IncludeVariables{}, resolve.WithProject(includeProjectFake{}))
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	return st
}

func TestInputsAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadInputsTypedCases(t)
	if len(knownInputsTypedDivergences) != inputsTypedDivergenceRatchet {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(knownInputsTypedDivergences), inputsTypedDivergenceRatchet)
	}
	for key, div := range knownInputsTypedDivergences {
		if !slices.ContainsFunc(cases, func(tc inputsTypedCase) bool { return tc.key == key }) {
			t.Errorf("divergence listed for %q, which is not a case of testdata/typed/inputs or testdata/typed/limits", key)
		}
		if div.tail == 0 || div.why == "" {
			t.Errorf("divergence %q carries no tail or no reason", key)
		}
	}
	awaiting, applicable := 0, 0
	for _, tc := range cases {
		switch {
		case tc.answer == nil:
			awaiting++
		case includeInstanceSigned(t, tc.answer.Signature.Instance.Version):
			applicable++
		}
	}
	t.Logf("%d/%d inputs and limits cases applicable on oracle instance %s, %d awaiting the oracle, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), awaiting, len(knownInputsTypedDivergences))

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()

			if tc.answer == nil {
				t.Skip("TODO: oracle: testdata/typed/" + tc.key + " has no oracle.json yet")
			}
			if !includeInstanceSigned(t, tc.answer.Signature.Instance.Version) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
					tc.answer.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			st := resolveInputsCase(t, tc)
			if tc.answer.Status == 500 {
				if st.Diag.IsEmpty() {
					t.Errorf("the server answered 500 and glci says nothing: a 500 is a blocking diagnostic of glci (tail 600)")
				}

				return
			}
			if tc.answer.Status != 0 {
				t.Fatalf("answer status %d: only 500 is recorded", tc.answer.Status)
			}
			var verdict includeVerdict
			if err := json.Unmarshal(tc.answer.Response, &verdict); err != nil {
				t.Fatalf("response of %s: %v", tc.key, err)
			}

			got := serverTexts(st.Diag)
			want := distinctTexts(verdict.Errors)
			div, diverges := knownInputsTypedDivergences[tc.key]
			if diverges {
				if diff := cmp.Diff(div.glciSays, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci no longer says what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				gotWarns := oracleWarnings(st.Warnings)
				if diff := cmp.Diff(div.glciWarns, gotWarns, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci warnings no longer say what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				if slices.Equal(want, got) && slices.Equal(verdict.Warnings, gotWarns) {
					t.Errorf("glci says what the server says: drop the divergence of tail %d and close it (%s)", div.tail, div.why)
				}

				return
			}
			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			if empty := st.Diag.IsEmpty(); empty != verdict.Valid {
				t.Errorf("no errors = %v, oracle valid = %v", empty, verdict.Valid)
			}
			if diff := cmp.Diff(verdict.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
		})
	}
}
