package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
)

func TestIncInputsAsksOnlyWhenEveryFailureIsAnInputAnAnswerCanFill(t *testing.T) {
	t.Parallel()

	missing := func(name string) []errs.Error {
		return []errs.Error{
			diag("inc.inputs", 3, `no value was provided for the required input "`+name+`"`, ""),
			diag("inc.inputs", 4, `input "`+name+`" is declared here and takes no default`, ""),
		}
	}
	refused := diag("inc.inputs", 7, `--input gives input "other" a value that is not a number`, "")

	count := check.MissingInput{Name: "count", Type: model.InputType("number"), Description: "How many runners"}
	stage := check.MissingInput{Name: "stage", Type: model.InputType("string"), Options: []any{"build", "test"}}

	fixes := []check.Fix{
		{Kind: check.FixPromptValue, Field: "inputs.count", Label: "How many runners", Hint: "type: number", Store: check.StoreSession},
		{Kind: check.FixPromptValue, Field: "inputs.stage", Label: "stage", Hint: `type: string, options: "build", "test"`, Store: check.StoreSession},
	}

	tests := []struct {
		name   string
		diags  []errs.Error
		miss   []check.MissingInput
		missed int
		prompt bool
		status check.Status
		fixes  []check.Fix
		why    string
	}{
		{
			name:  "two missing inputs with the screen connected",
			diags: append(missing("count"), missing("stage")...), miss: []check.MissingInput{count, stage}, missed: 4,
			prompt: true, status: check.StatusNeedsInput, fixes: fixes,
			why: "ADR-0297 D1: NeedsInput when the run can ask",
		},
		{
			name:  "two missing inputs without a screen",
			diags: append(missing("count"), missing("stage")...), miss: []check.MissingInput{count, stage}, missed: 4,
			prompt: false, status: check.StatusFail, fixes: fixes,
			why: "ADR-0297 D1: Fixes are filled in both cases",
		},
		{
			name:  "a refused flag value ahead of a missing input",
			diags: append([]errs.Error{refused}, missing("count")...), miss: []check.MissingInput{count}, missed: 2,
			prompt: true, status: check.StatusFail, fixes: fixes[:1],
			why: "ADR-0297 D1: an answer leaves the refused flag value standing",
		},
		{
			name:  "a refused flag value after a missing input",
			diags: append(missing("count"), refused), miss: []check.MissingInput{count}, missed: 2,
			prompt: true, status: check.StatusFail, fixes: fixes[:1],
			why: "the order of the findings does not decide",
		},
		{
			name:  "nothing the form can fill",
			diags: []errs.Error{refused}, miss: nil, missed: 0,
			prompt: true, status: check.StatusFail, fixes: nil,
			why: "ADR-0297 D1: consumer-side failures carry no field",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rep := &check.ResolveReport{
				Reached: 3,
				Diags:   errs.List{Errs: tt.diags},
				Missing: tt.miss, MissingDiags: tt.missed,
			}
			env := check.NewEnv(check.EnvOptions{Resolve: rep, AsTemplate: true, Prompt: tt.prompt})

			got := configCheck(t, check.IncInputs).Run(t.Context(), env)

			if got.Status != tt.status {
				t.Errorf("status = %s (%q), want %s\nwhy: %s", got.Status, got.Detail, tt.status, tt.why)
			}
			if diff := cmp.Diff(tt.fixes, got.Fixes); diff != "" {
				t.Errorf("Fixes (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}

func TestInputsOfAnotherCheckCarryNoFixes(t *testing.T) {
	t.Parallel()

	t.Log("control: inc.inputs with the same report carries the Fix")
	rep := &check.ResolveReport{
		Reached: 3,
		Diags: errs.List{Errs: []errs.Error{
			diag("inc.inputs", 3, `no value was provided for the required input "count"`, ""),
			diag("inc.local", 4, "a missing include", ""),
		}},
		Missing:      []check.MissingInput{{Name: "count", Type: model.InputType("number")}},
		MissingDiags: 1,
	}
	env := check.NewEnv(check.EnvOptions{Resolve: rep, AsTemplate: true, Prompt: true})

	if got := configCheck(t, check.IncInputs).Run(t.Context(), env); len(got.Fixes) != 1 || got.Status != check.StatusNeedsInput {
		t.Fatalf("control: inc.inputs = %s with %d fixes, want needs_input with 1", got.Status, len(got.Fixes))
	}
	got := configCheck(t, check.IncLocal).Run(t.Context(), env)
	if got.Status != check.StatusFail || len(got.Fixes) != 0 {
		t.Errorf("inc.local = %s with %d fixes, want fail with none", got.Status, len(got.Fixes))
	}
}

func TestInputFieldPrefixIsFixed(t *testing.T) {
	t.Parallel()

	if check.InputFieldPrefix != "inputs." {
		t.Errorf("InputFieldPrefix = %q, want %q", check.InputFieldPrefix, "inputs.")
	}
}
