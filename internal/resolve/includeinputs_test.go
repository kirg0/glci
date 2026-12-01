package resolve_test

import (
	"testing"
)

func TestValuesSaysOnlyThatARequiredInputWasNotProvided(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		decl string
	}{
		{name: "a string with options and a regex", decl: "      options: [low, high]\n      regex: ^(low|high)$\n"},
		{name: "a number with options", decl: "      type: number\n      options: [1, 2]\n"},
		{name: "a boolean", decl: "      type: boolean\n"},
		{name: "an array", decl: "      type: array\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			t.Log("expectation from the GitLab 18.11.9 facts of the M3.2 brief, not an oracle case: a missing required value stops the other checks of that input")
			_, diags := settleIncluded(t, "spec:\n  inputs:\n    x:\n"+tt.decl)
			wantValues(t, diags, []string{
				`no value was provided for the required input "x"`,
				`input "x" is declared here and takes no default`,
			})
		})
	}
}

func TestIncludeInputsIntoAFileWithoutASpec(t *testing.T) {
	t.Parallel()

	const src = "include:\n" +
		"  - local: /ci/a.yml\n" +
		"    inputs:\n" +
		"      stage: test\n" +
		"      count: 5\n"

	for _, tt := range []struct {
		name string
		body string
		says string
		hint string
	}{
		{
			name: "a file with no header",
			body: "a:\n  script: echo\n",
			says: `include:inputs passes "stage", "count", but "ci/a.yml" has no spec:inputs header`,
			hint: noSpecHint,
		},
		{
			name: "a file with a header that declares other inputs",
			body: "spec:\n  inputs:\n    other:\n      default: d\n---\na:\n  script: echo\n",
			says: `include:inputs passes "stage", "count", which the file does not declare`,
			hint: "GitLab refuses the pipeline: unknown input arguments: stage, count",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/a.yml": tt.body})

			_, diags := run(t, root, src)

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want one diagnostic for both names", messages(diags), codesOf(diags))
			}
			got := diags.Errs[0]
			if got.Code != "inc.inputs" {
				t.Errorf("code = %q, want inc.inputs", got.Code)
			}
			if want := siteOf(t, rootFile, src, "inputs:"); got.Pos != want {
				t.Errorf("pos = %s, want %s, the inputs: mapping that holds both names", got.Pos, want)
			}
			if got.Msg != tt.says {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.says)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
		})
	}
}
