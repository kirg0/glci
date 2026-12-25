package resolve_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
)

const refusalPrefix = "GitLab refuses the pipeline: "

func hintsOf(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, e.Hint)
	}

	return out
}

func TestIncludeInputsCarryTheServerLineOfTheFirstThreeValueErrorsOnTheFirstFinding(t *testing.T) {
	t.Parallel()

	const body = "spec:\n  inputs:\n    a:\n      type: number\n    b:\n      type: boolean\n" +
		"    c:\n      regex: '^[0-9]$'\n    d:\n      type: number\n---\nzzz_job:\n  script: echo zzz\n"
	const passed = "      a: five\n      b: maybe\n      c: x\n      d: six\n"
	const line = "`a` input: provided value is not a number, `b` input: provided value is not a boolean, " +
		"`c` input: provided value does not match required RegEx pattern"

	for _, form := range inputsForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			_, diags, _ := form.run(t, body, passed)

			if diags.Len() != 8 {
				t.Fatalf("phase 3 = %v, want eight diagnostics: at the value and at the declaration for each of four wrong values", messages(diags))
			}
			for i, e := range diags.Errs {
				if e.Code != "inc.inputs" {
					t.Errorf("diagnostic %d has code %q, want inc.inputs", i, e.Code)
				}
				if strings.HasPrefix(e.Msg, refusalPrefix) || e.Msg == "" {
					t.Errorf("diagnostic %d message = %q, want glci's own text", i, e.Msg)
				}
				if want := []string{"include:inputs gives input ", " is declared here "}[i%2]; !strings.Contains(e.Msg, want) {
					t.Errorf("diagnostic %d message = %q, want it to hold %q", i, e.Msg, want)
				}
			}
			if want := refusalPrefix + line; diags.Errs[0].Hint != want {
				t.Errorf("hint of the first diagnostic = %q\nwant %q", diags.Errs[0].Hint, want)
			}
			for i, e := range diags.Errs[1:] {
				if e.Hint != "" {
					t.Errorf("diagnostic %d carries the hint %q, want none: the server line sits on the first one", i+1, e.Hint)
				}
			}
		})
	}
}

func TestIncludeInputsNameAMissingRequiredValueInTheHint(t *testing.T) {
	t.Parallel()

	const body = "spec:\n  inputs:\n    a:\n---\nzzz_job:\n  script: echo zzz\n"

	for _, form := range inputsForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			_, diags, _ := form.run(t, body, "")

			if diags.Len() != 2 {
				t.Fatalf("phase 3 = %v, want two diagnostics: at the include and at the declaration", messages(diags))
			}
			if want := refusalPrefix + "`a` input: required value has not been provided"; diags.Errs[0].Hint != want {
				t.Errorf("hint = %q\nwant %q", diags.Errs[0].Hint, want)
			}
			if diags.Errs[1].Hint != "" {
				t.Errorf("hint of the diagnostic at the declaration = %q, want none", diags.Errs[1].Hint)
			}
		})
	}
}

func TestIncludeUnknownInputsKeepTheServerLineWhenAValueIsWrong(t *testing.T) {
	t.Parallel()

	const body = "spec:\n  inputs:\n    a:\n      type: number\n---\nzzz_job:\n  script: echo zzz\n"

	for _, form := range inputsForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			_, diags, _ := form.run(t, body, "      z: one\n      a: five\n")

			unknown, wrong, atDecl := 0, 0, 0
			for _, e := range diags.Errs {
				switch {
				case strings.Contains(e.Msg, `passes "z"`):
					unknown++
					if strings.Contains(e.Hint, "unknown input arguments") {
						t.Errorf("hint of the unknown input = %q, want no server line: a value error answers first", e.Hint)
					}
				case e.Hint == refusalPrefix+"`a` input: provided value is not a number":
					wrong++
				case e.Hint == "" && strings.Contains(e.Msg, " is declared here "):
					atDecl++
				default:
					t.Errorf("unexpected diagnostic %q with hint %q", e.Msg, e.Hint)
				}
			}
			if unknown != 1 || wrong != 1 || atDecl != 1 {
				t.Errorf("phase 3 = %v (hints %q), want one diagnostic about z, one about the value of a and one at its declaration", messages(diags), hintsOf(diags))
			}
		})
	}
}

func TestIncludeInputsOfAFileWithAFailedHeaderAreNotChecked(t *testing.T) {
	t.Parallel()

	const tail = "---\nzzz_job:\n  stage: $[[ inputs.a ]]\n  script: echo zzz\n"
	const passed = "      a: five\n"

	for _, form := range inputsForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			_, control, _ := form.run(t, "spec:\n  inputs:\n    a:\n      type: number\n"+tail, passed)
			var controlCodes []string
			for _, e := range control.Errs {
				controlCodes = append(controlCodes, e.Code)
			}
			if len(controlCodes) != 2 || controlCodes[0] != "inc.inputs" || controlCodes[1] != "inc.inputs" {
				t.Fatalf("control with a sound header: codes = %v, want two inc.inputs: at the value and at the declaration", controlCodes)
			}

			_, diags, _ := form.run(t, "spec:\n  inputs:\n    a:\n      type: bogus\n"+tail, passed)

			var codes []string
			for _, e := range diags.Errs {
				codes = append(codes, e.Code)
			}
			if len(codes) != 1 || codes[0] != "cfg.spec" {
				t.Errorf("phase 3 = %v (codes %v), want only the cfg.spec of the header: no value check, no interpolation of the file", messages(diags), codes)
			}
		})
	}
}
