package resolve_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

func interpolateVars(t *testing.T, src string, values map[string]any, coll *vars.Collection) (string, []string, []string) {
	t.Helper()

	parsed, diags := resolve.Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, messages(diags))
	}
	opts := resolve.InterpOptions{Values: values, Target: target(t, "")}
	if coll != nil {
		opts.Variables = func() vars.Collection { return *coll }
	}
	res, diags := resolve.Interpolate("t.yml", parsed.Body, opts)

	var body string
	if res.Body != nil {
		body = res.Body.String()
	}

	return body, messages(diags), codesOf(diags)
}

func TestInterpolateExpandVarsIsExpandExisting(t *testing.T) {
	t.Parallel()

	coll := vars.NewCollection([]vars.Var{
		{Name: "A", Value: "a", Raw: true, Level: vars.LevelPredefined},
		{Name: "EMPTY", Value: "", Raw: true, Level: vars.LevelPredefined},
		{Name: "SECRET", Value: "s3cret", Masked: true, Level: vars.LevelSecret},
	})
	const src = "job:\n  script: \"[$[[ inputs.p | expand_vars ]]]\"\n"

	tests := []struct {
		name     string
		value    string
		coll     *vars.Collection
		want     string
		wantDiag []string
	}{
		{name: "$VAR", value: "$A", coll: &coll, want: "[a]"},
		{name: "${VAR} and %VAR%", value: "${A}/%A%", coll: &coll, want: "[a/a]"},
		{name: "defined and empty", value: "<$EMPTY>", coll: &coll, want: "[<>]"},
		{name: "an unknown name stays as written", value: "$NOPE-${NOPE}-%NOPE%", coll: &coll, want: "[$NOPE-${NOPE}-%NOPE%]"},
		{name: "the second dollar of $$ starts a reference", value: "x$$A", coll: &coll, want: "[x$a]"},
		{name: "without a collection every name stays", value: "$A", coll: nil, want: "[$A]"},
		{name: "a masked variable nobody names is no refusal", value: "$A", coll: &coll, want: "[a]"},
		{name: "a masked variable is refused", value: "$SECRET", coll: &coll, wantDiag: []string{
			"error in `expand_vars` function: variable expansion error: masked variables cannot be expanded"}},
		{name: "a masked variable in braces is refused", value: "x-${SECRET}", coll: &coll, wantDiag: []string{
			"error in `expand_vars` function: variable expansion error: masked variables cannot be expanded"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, msgs, codes := interpolateVars(t, src, map[string]any{"p": tt.value}, tt.coll)
			if tt.wantDiag != nil {
				if len(msgs) != 1 {
					t.Fatalf("Interpolate(p=%q) = %v, want one diagnostic", tt.value, msgs)
				}
				for _, part := range tt.wantDiag {
					if !strings.Contains(msgs[0], part) {
						t.Errorf("the diagnostic is %q, want it to contain %q", msgs[0], part)
					}
				}
				if codes[0] != "cfg.interp" {
					t.Errorf("the diagnostic is %q, want cfg.interp", codes[0])
				}
				if strings.Contains(msgs[0]+body, "s3cret") {
					t.Errorf("the masked value leaked: diagnostic %q, tree %q", msgs[0], body)
				}

				return
			}
			if len(msgs) != 0 {
				t.Fatalf("Interpolate(p=%q) = %v, want no diagnostics", tt.value, msgs)
			}
			if !strings.Contains(body, tt.want) {
				t.Errorf("Interpolate(p=%q) = %q, want it to contain %q", tt.value, body, tt.want)
			}
		})
	}
}
