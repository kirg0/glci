package app_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
)

const (
	askedTemplate = "spec:\n  inputs:\n    count:\n      type: number\n      description: How many runners\n" +
		"    stage:\n      options: [build, test]\n    mode:\n      default: fast\n---\njob:\n  script: [ok]\n"
	askedConsumer = "include:\n  - local: tmpl.yml\n"
)

func askedOutcome(t *testing.T, files map[string]string, file string, asTemplate bool, tweak func(*app.LintOptions), flags app.CheckFlags) check.Outcome {
	t.Helper()

	opts := app.LintOptions{
		File:          file,
		Root:          writeRepo(t, files),
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:         true,
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
		AsTemplate:    &asTemplate,
	}
	if tweak != nil {
		tweak(&opts)
	}
	rec := &recorder{}
	res, err := app.Check(context.Background(), opts, flags, nil, emitter(rec))
	if err != nil {
		t.Fatalf("Check = %v", err)
	}
	for _, o := range res.Checks {
		if o.Spec.ID == check.IncInputs {
			return o
		}
	}
	t.Fatalf("no outcome for inc.inputs among %d", len(res.Checks))

	return check.Outcome{}
}

func TestCheckAsksTheRequiredInputsOfATemplate(t *testing.T) {
	t.Parallel()

	count := check.Fix{Kind: check.FixPromptValue, Field: "inputs.count", Label: "How many runners", Hint: "type: number", Store: check.StoreSession}
	stage := check.Fix{Kind: check.FixPromptValue, Field: "inputs.stage", Label: "stage", Hint: `type: string, options: "build", "test"`, Store: check.StoreSession}
	files := map[string]string{"tmpl.yml": askedTemplate}

	tests := []struct {
		name   string
		answer map[string]string
		inputs map[string]any
		flags  app.CheckFlags
		want   check.Status
		fixes  []check.Fix
		why    string
	}{
		{
			name: "nothing given, the screen connected", flags: app.CheckFlags{Prompt: true},
			want: check.StatusNeedsInput, fixes: []check.Fix{count, stage},
			why: "ADR-0297 D1, D2: one prompt_value per missing required input in declaration order; mode has a default and is not asked",
		},
		{
			name: "nothing given, no screen", flags: app.CheckFlags{},
			want: check.StatusFail, fixes: []check.Fix{count, stage},
			why: "ADR-0297 D1: Fixes are filled when the run cannot ask",
		},
		{
			name: "both answered", answer: map[string]string{"count": "5", "stage": "build"}, flags: app.CheckFlags{Prompt: true},
			want: check.StatusPass,
			why:  "ADR-0297 D3: the answers read as their types",
		},
		{
			name: "one answered", answer: map[string]string{"count": "5"}, flags: app.CheckFlags{Prompt: true},
			want: check.StatusNeedsInput, fixes: []check.Fix{stage},
			why: "the answered input is no longer asked",
		},
		{
			name: "one refused", answer: map[string]string{"count": "five", "stage": "build"}, flags: app.CheckFlags{Prompt: true},
			want: check.StatusNeedsInput, fixes: []check.Fix{count},
			why: "ADR-0297 D1: a refused answer is asked again",
		},
		{
			name: "an option the input does not list", answer: map[string]string{"count": "5", "stage": "deploy"}, flags: app.CheckFlags{Prompt: true},
			want: check.StatusNeedsInput, fixes: []check.Fix{stage},
			why: "ADR-0297 D3: options are checked on the answer",
		},
		{
			name: "the flag outranks the answer", answer: map[string]string{"count": "five", "stage": "build"},
			inputs: map[string]any{"count": int64(7)}, flags: app.CheckFlags{Prompt: true},
			want: check.StatusPass,
			why:  "ADR-0297 D3: the answer sits below --input; a refusable answer for a given input is never read",
		},
		{
			name: "a refused flag value beside a missing input", inputs: map[string]any{"count": "five"}, flags: app.CheckFlags{Prompt: true},
			want: check.StatusFail, fixes: []check.Fix{stage},
			why: "ADR-0297 D1: an answer cannot mend a flag value, so the check does not ask",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			o := askedOutcome(t, files, "tmpl.yml", true, func(opts *app.LintOptions) {
				opts.AskedInputs = tt.answer
				opts.Inputs = tt.inputs
			}, tt.flags)

			if o.Result.Status != tt.want {
				t.Errorf("inc.inputs = %s (%q), want %s\nwhy: %s", o.Result.Status, o.Result.Detail, tt.want, tt.why)
			}
			if diff := cmp.Diff(tt.fixes, o.Result.Fixes); diff != "" {
				t.Errorf("Fixes (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}

func TestCheckAsksNothingOutsideAsTemplate(t *testing.T) {
	t.Parallel()

	files := map[string]string{"tmpl.yml": askedTemplate, "ci.yml": askedConsumer, "root.yml": askedTemplate}
	flags := app.CheckFlags{Prompt: true}

	t.Log("control: the same template under --as-template asks")
	control := askedOutcome(t, files, "tmpl.yml", true, nil, flags)
	if control.Result.Status != check.StatusNeedsInput || len(control.Result.Fixes) != 2 {
		t.Fatalf("control: inc.inputs = %s with %d fixes, want needs_input with 2", control.Result.Status, len(control.Result.Fixes))
	}

	tests := []struct {
		name   string
		file   string
		answer map[string]string
		why    string
	}{
		{
			name: "a root with a spec of its own and the answers", file: "root.yml", answer: map[string]string{"count": "5", "stage": "build"},
			why: "ADR-0297 D1: the answers of the form never fill an ordinary root",
		},
		{
			name: "a consumer that left the inputs out", file: "ci.yml",
			why: "ADR-0297 D1: the value belongs to the committed YAML of the consumer",
		},
		{
			name: "a consumer whose answers exist", file: "ci.yml", answer: map[string]string{"count": "5", "stage": "build"},
			why: "ADR-0297 D1: an answer of the session never reaches include:inputs:",
		},
		{
			name: "a root with a spec of its own", file: "root.yml",
			why: "ADR-0297 D1, ADR-0211: an ordinary root takes no value from outside the YAML",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			o := askedOutcome(t, files, tt.file, false, func(opts *app.LintOptions) { opts.AskedInputs = tt.answer }, flags)

			if len(o.Result.Fixes) != 0 {
				t.Errorf("inc.inputs carries fixes %+v, want none\nwhy: %s", o.Result.Fixes, tt.why)
			}
			if o.Result.Status == check.StatusNeedsInput {
				t.Errorf("inc.inputs = needs_input, want fail or pass\nwhy: %s", tt.why)
			}
			if o.Result.Status != check.StatusFail {
				t.Errorf("inc.inputs = %s (%q), want fail: the answers of the form fill no input here\nwhy: %s", o.Result.Status, o.Result.Detail, tt.why)
			}
		})
	}
}

func TestInputFieldPrefixOfTheAppIsTheOneOfTheCheck(t *testing.T) {
	t.Parallel()

	if app.InputFieldPrefix != "inputs." {
		t.Errorf("app.InputFieldPrefix = %q, want %q", app.InputFieldPrefix, "inputs.")
	}
}
