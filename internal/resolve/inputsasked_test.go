package resolve_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const askedSource = "the Input form"

func TestValuesTakesTheAnswerOnlyForARequiredInputNobodyElseGave(t *testing.T) {
	t.Parallel()

	const required = "spec:\n  inputs:\n    x:\n"
	const defaulted = "spec:\n  inputs:\n    x:\n      default: from-default\n"
	const ruled = "spec:\n  inputs:\n    x:\n      rules:\n        - default: from-rule\n"

	tests := []struct {
		name    string
		src     string
		sources []resolve.ValueSource
		want    any
		settled bool
		why     string
	}{
		{
			name:    "a required input with no other source takes the answer",
			src:     required,
			sources: []resolve.ValueSource{carried(askedSource, map[string]any{"x": "answer"})},
			want:    "answer", settled: true,
			why: "ADR-0297 D1: the form fills the one gap",
		},
		{
			name:    "the default of the input stays",
			src:     defaulted,
			sources: []resolve.ValueSource{carried(askedSource, map[string]any{"x": "answer"})},
			want:    "from-default", settled: true,
			why: "ADR-0297 D1: an input with a default is never asked",
		},
		{
			name:    "the default of a rule stays",
			src:     ruled,
			sources: []resolve.ValueSource{carried(askedSource, map[string]any{"x": "answer"})},
			want:    "from-rule", settled: true,
			why: "ADR-0297 D1: no default on the input or on its rules means asked",
		},
		{
			name: "include inputs win",
			src:  required,
			sources: []resolve.ValueSource{
				carried(askedSource, map[string]any{"x": "answer"}),
				carried(resolve.SourceIncludeInputs, map[string]any{"x": "from-include"}),
			},
			want: "from-include", settled: true,
			why: "ADR-0297 D3: the answer sits below every other source",
		},
		{
			name: "the flag wins",
			src:  required,
			sources: []resolve.ValueSource{
				carried(askedSource, map[string]any{"x": "answer"}),
				carried(resolve.SourceInputFlag, map[string]any{"x": "from-flag"}),
			},
			want: "from-flag", settled: true,
			why: "ADR-0297 D3",
		},
		{
			name: "the input file wins",
			src:  required,
			sources: []resolve.ValueSource{
				carried(askedSource, map[string]any{"x": "answer"}),
				carried(resolve.SourceInputFile, map[string]any{"x": "from-file"}),
			},
			want: "from-file", settled: true,
			why: "ADR-0297 D3",
		},
		{
			name: "template inputs win",
			src:  required,
			sources: []resolve.ValueSource{
				carried(askedSource, map[string]any{"x": "answer"}),
				carried(resolve.SourceTemplateInputs, map[string]any{"x": "from-template"}),
			},
			want: "from-template", settled: true,
			why: "ADR-0297 D3",
		},
		{
			name: "the answer listed after the other sources still sits below them",
			src:  required,
			sources: []resolve.ValueSource{
				carried(resolve.SourceInputFlag, map[string]any{"x": "from-flag"}),
				carried(askedSource, map[string]any{"x": "answer"}),
			},
			want: "from-flag", settled: true,
			why: "the order of the sources slice does not decide: the asked source is split off",
		},
		{
			name:    "an empty answer map leaves the input missing",
			src:     required,
			sources: []resolve.ValueSource{carried(askedSource, map[string]any{})},
			settled: false,
			why:     "no answer, no value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := settleIncluded(t, tt.src, tt.sources...)

			got, settled := res.Values["x"]
			if settled != tt.settled || (settled && got != tt.want) {
				t.Errorf("x settled=%v as %#v, want settled=%v as %#v\nwhy: %s\ndiagnostics: %v",
					settled, got, tt.settled, tt.want, tt.why, messages(diags))
			}
			if tt.settled && !diags.IsEmpty() {
				t.Errorf("phase 3b reported %v, want nothing\nwhy: %s", messages(diags), tt.why)
			}
			if tt.settled && len(res.Missing.Names) != 0 {
				t.Errorf("Missing = %+v, want none for a settled input\nwhy: %s", res.Missing, tt.why)
			}
			if !tt.settled {
				wantMissing := resolve.MissingInputs{Names: []string{"x"}, Diags: diags.Len()}
				if diff := cmp.Diff(wantMissing, res.Missing); diff != "" {
					t.Errorf("Missing (-want +got):\n%s\nwhy: %s", diff, tt.why)
				}
			}
		})
	}
}

func TestValuesSaysNothingOfAnAnswerForAnUndeclaredName(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    x:\n      default: d\n"

	t.Log("control: the same name off --input is reported as undeclared")
	_, control := settleIncluded(t, src, carried(resolve.SourceInputFlag, map[string]any{"zzz": "1"}))
	wantValues(t, control, []string{`--input passes "zzz", which the file does not declare`})

	res, diags := settleIncluded(t, src, carried(askedSource, map[string]any{"zzz": "1"}))
	if !diags.IsEmpty() {
		t.Errorf("an answer for an undeclared name reported %v, want silence", messages(diags))
	}
	if len(res.Missing.Names) != 0 || res.Missing.Diags != 0 {
		t.Errorf("Missing = %+v, want none", res.Missing)
	}
}

func TestValuesKeepsARefusedAnswerMissing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		decl   string
		answer string
		want   string
		why    string
	}{
		{
			name: "a word on a number", decl: "      type: number\n", answer: "five",
			want: `the Input form gives input "x" a value that is not a number`,
			why:  "ADR-0297 D3: the answer runs the validation of a flag value",
		},
		{
			name: "a word on a boolean", decl: "      type: boolean\n", answer: "yes",
			want: `the Input form gives input "x" a value that is not a boolean`,
			why:  "SPEC §23 item 25: yes is not a boolean",
		},
		{
			name: "text on an array", decl: "      type: array\n", answer: "one",
			want: `the Input form gives input "x" a value that is not an array`,
			why:  "ADR-0297 D3",
		},
		{
			name: "outside the options", decl: "      options: [low, high]\n", answer: "medium",
			want: "`x` input: `medium` cannot be used because it is not in the list of allowed options",
			why:  "ADR-0297 D1: the refused answer stays missing",
		},
		{
			name: "against the regex", decl: "      regex: '^(low|high)$'\n", answer: "medium",
			want: `the Input form gives input "x" a value that does not match its regex "^(low|high)$"`,
			why:  "ADR-0297 D1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := settleIncluded(t, "spec:\n  inputs:\n    x:\n"+tt.decl, carried(askedSource, map[string]any{"x": tt.answer}))

			if diags.IsEmpty() {
				t.Fatalf("the answer %q was accepted, want a refusal\nwhy: %s", tt.answer, tt.why)
			}
			if got := diags.Errs[0].Msg; !strings.Contains(got, tt.want) {
				t.Errorf("first diagnostic is %q, want it to hold %q\nwhy: %s", got, tt.want, tt.why)
			}
			for _, e := range diags.Errs {
				if e.Code != "inc.inputs" {
					t.Errorf("diagnostic %q has code %q, want inc.inputs", e.Msg, e.Code)
				}
			}
			wantMissing := resolve.MissingInputs{Names: []string{"x"}, Diags: diags.Len()}
			if diff := cmp.Diff(wantMissing, res.Missing); diff != "" {
				t.Errorf("Missing (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}

func TestValuesAcceptsAnAnswerThatReadsAsItsType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		decl   string
		answer string
		want   any
	}{
		{name: "a string", decl: "", answer: "text", want: "text"},
		{name: "a number", decl: "      type: number\n", answer: "5", want: int64(5)},
		{name: "a boolean", decl: "      type: boolean\n", answer: "true", want: true},
		{name: "an array", decl: "      type: array\n", answer: `["a"]`, want: []any{"a"}},
		{name: "a number among its options", decl: "      type: number\n      options: [1, 2]\n", answer: "2", want: int64(2)},
		{name: "a string matching its regex", decl: "      regex: '^v[0-9]+$'\n", answer: "v12", want: "v12"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := settleIncluded(t, "spec:\n  inputs:\n    x:\n"+tt.decl, carried(askedSource, map[string]any{"x": tt.answer}))

			if !diags.IsEmpty() {
				t.Fatalf("the answer %q was refused: %v", tt.answer, messages(diags))
			}
			if diff := cmp.Diff(tt.want, res.Values["x"]); diff != "" {
				t.Errorf("x (-want +got):\n%s", diff)
			}
			if len(res.Missing.Names) != 0 {
				t.Errorf("Missing = %+v, want none", res.Missing)
			}
		})
	}
}

func TestValuesListsEveryMissedInputInDeclarationOrder(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    zeta:\n    alpha:\n      type: number\n    given:\n      default: d\n    mid:\n      options: [a, b]\n"

	res, diags := settleIncluded(t, src, carried(askedSource, map[string]any{"mid": "c", "alpha": "5"}))

	want := resolve.MissingInputs{Names: []string{"zeta", "mid"}, Diags: diags.Len()}
	if diff := cmp.Diff(want, res.Missing); diff != "" {
		t.Errorf("Missing (-want +got):\n%s\ndiagnostics: %v", diff, messages(diags))
	}
	if diags.Len() < 2 {
		t.Errorf("phase 3b reported %v, want the diagnostics of both inputs", messages(diags))
	}
}

func TestMissingInputsAreReportedOnlyUnderAsTemplate(t *testing.T) {
	t.Parallel()

	const spec = "spec:\n  inputs:\n    first:\n    second:\n      type: number\n---\njob:\n  script: [ok]\n"
	files := map[string]string{"tmpl.yml": spec}

	asked := func() ([]resolve.ValueSource, errs.List) {
		return []resolve.ValueSource{carried(askedSource, map[string]any{"first": "answer"})}, errs.List{}
	}
	none := func() ([]resolve.ValueSource, errs.List) { return nil, errs.List{} }
	variables := resolve.IncludeVariables{Collection: func() vars.Collection { return vars.NewCollection(nil) }}

	missedBy := func(inputs resolve.InputSources) (resolve.MissingInputs, errs.List) {
		root := repo(t, files)
		st := stateOver(resolve.TemplateRootFile, nil, nil)
		parsed, diags := resolve.Parse(resolve.TemplateRootFile, resolve.TemplateRoot("tmpl.yml"))
		if !diags.IsEmpty() {
			t.Fatalf("Parse: %v", diags)
		}
		body, diags := resolve.ExpandAnchors(resolve.TemplateRootFile, parsed.Body, yamlutil.NewAliasBudget())
		if !diags.IsEmpty() {
			t.Fatalf("ExpandAnchors: %v", diags)
		}
		st.SetBody(body)
		st.Specs = parsed.Specs
		st.Target, _ = gitlabver.Resolve(gitlabver.Sources{})
		_, got := resolve.RunIncludePhase(resolve.NewTemplateIncludePhase(resolve.NewLocalLoader(root), inputs, variables), st)

		return st.MissingInputs, got
	}

	t.Run("the template file reports what the form can still fill", func(t *testing.T) {
		t.Parallel()

		got, diags := missedBy(asked)

		want := resolve.MissingInputs{Names: []string{"second"}, Diags: diags.Len()}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("MissingInputs (-want +got):\n%s\ndiagnostics: %v", diff, messages(diags))
		}
		if diags.IsEmpty() {
			t.Errorf("the missing input of the template was not reported")
		}
	})

	t.Run("without an answer both inputs are missed", func(t *testing.T) {
		t.Parallel()

		got, diags := missedBy(none)

		want := resolve.MissingInputs{Names: []string{"first", "second"}, Diags: diags.Len()}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("MissingInputs (-want +got):\n%s\ndiagnostics: %v", diff, messages(diags))
		}
	})

	t.Run("an ordinary root reports none", func(t *testing.T) {
		t.Parallel()

		const root = "spec:\n  inputs:\n    first:\n---\njob:\n  script: [ok]\n"
		parsed, diags := resolve.Parse(rootFile, []byte(root))
		if !diags.IsEmpty() {
			t.Fatalf("Parse: %v", diags)
		}
		st := stateOver(rootFile, parsed.Body, nil)
		st.Specs = parsed.Specs
		st.Target, _ = gitlabver.Resolve(gitlabver.Sources{})
		_, got := resolve.RunIncludePhase(resolve.NewIncludePhase(resolve.NewLocalLoader(testfs.TempDir(t)), nil, variables), st)

		if got.IsEmpty() {
			t.Fatalf("control: the root with a required input and no source reported nothing, want a missing-input diagnostic")
		}
		if len(st.MissingInputs.Names) != 0 || st.MissingInputs.Diags != 0 {
			t.Errorf("MissingInputs = %+v, want none for an ordinary root", st.MissingInputs)
		}
	})
}

func TestOrdinaryRootTakesNoAnswerOfTheForm(t *testing.T) {
	t.Parallel()

	const root = "spec:\n  inputs:\n    count:\n      type: number\n    stage:\n      options: [build, test]\n---\njob:\n  script: [ok]\n"
	variables := resolve.IncludeVariables{Collection: func() vars.Collection { return vars.NewCollection(nil) }}

	phaseOver := func(source resolve.ValueSource) (*resolve.State, errs.List) {
		parsed, diags := resolve.Parse(rootFile, []byte(root))
		if !diags.IsEmpty() {
			t.Fatalf("Parse: %v", diags)
		}
		st := stateOver(rootFile, parsed.Body, nil)
		st.Specs = parsed.Specs
		st.Target, _ = gitlabver.Resolve(gitlabver.Sources{})
		inputs := func() ([]resolve.ValueSource, errs.List) { return []resolve.ValueSource{source}, errs.List{} }
		_, got := resolve.RunIncludePhase(resolve.NewIncludePhase(resolve.NewLocalLoader(testfs.TempDir(t)), inputs, variables), st)

		return st, got
	}
	values := map[string]any{"count": "5", "stage": "build"}

	t.Run("control: the same values off --input are accepted", func(t *testing.T) {
		t.Parallel()

		_, got := phaseOver(carried(resolve.SourceInputFlag, values))
		if !got.IsEmpty() {
			t.Fatalf("--input values were refused: %v", messages(got))
		}
	})

	t.Run("the answers of the form leave the inputs missing", func(t *testing.T) {
		t.Parallel()

		st, got := phaseOver(carried(askedSource, values))
		if got.IsEmpty() {
			t.Fatal("ADR-0297 D1: the answers of the form filled the inputs of an ordinary root, want a refusal")
		}
		if len(st.MissingInputs.Names) != 0 || st.MissingInputs.Diags != 0 {
			t.Errorf("MissingInputs = %+v, want none for an ordinary root", st.MissingInputs)
		}
	})
}
