package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/vars"
)

func TestFixKindLabels(t *testing.T) {
	t.Parallel()
	table := []struct {
		kind check.FixKind
		want string
	}{
		{check.FixPromptValue, "prompt_value"},
		{check.FixPromptSecret, "prompt_secret"},
		{check.FixPromptChoice, "prompt_choice"},
		{check.FixRunAction, "run_action"},
		{check.FixManual, "manual"},
		{check.FixKind(0), "unknown"},
		{check.FixManual + 1, "unknown"},
	}
	for _, c := range table {
		if got := c.kind.String(); got != c.want {
			t.Errorf("FixKind(%d).String() = %q, want %q", c.kind, got, c.want)
		}
	}
	if check.FixPromptValue != 1 || check.FixManual != 5 {
		t.Errorf("FixKind values moved: prompt_value = %d, manual = %d, want 1 and 5", check.FixPromptValue, check.FixManual)
	}
}

func TestStoreTargetLabels(t *testing.T) {
	t.Parallel()
	table := []struct {
		target check.StoreTarget
		want   string
	}{
		{check.StoreConfig, "config"},
		{check.StoreSecrets, "secrets"},
		{check.StoreLocal, "local"},
		{check.StoreSession, "session"},
		{check.StoreTarget(0), "unknown"},
		{check.StoreSession + 1, "unknown"},
	}
	for _, c := range table {
		if got := c.target.String(); got != c.want {
			t.Errorf("StoreTarget(%d).String() = %q, want %q", c.target, got, c.want)
		}
	}
	if check.StoreConfig != 1 || check.StoreSession != 4 {
		t.Errorf("StoreTarget values moved: config = %d, session = %d, want 1 and 4", check.StoreConfig, check.StoreSession)
	}
}

func undefinedOutcome(t *testing.T, ci string, defined []vars.Var, opts check.EnvOptions, run check.RunOptions) check.Outcome {
	t.Helper()

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupData}})
	store := vars.NewStore()
	for _, v := range defined {
		store.Set(v)
	}
	in := &check.VarsInput{Chain: store.Raw(), IfNames: lexIfNames(t)}
	in.Predefined, _ = vars.ConfigPredefined(vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main"}})
	opts.Pipeline = typedCI(t, ci)
	opts.Vars = in
	outcomes, err := check.Run(t.Context(), plan, check.NewEnv(opts), run)
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	for _, o := range outcomes {
		if o.Spec.ID == check.VarUndefined {
			return o
		}
	}
	t.Fatalf("no outcome of %s among %d", check.VarUndefined, len(outcomes))

	return check.Outcome{}
}

func TestVarUndefinedFixes(t *testing.T) {
	t.Parallel()
	const ci = "first:\n  script: echo $ZED\nsecond:\n  image: $ALPHA\n  script: echo $ZED $ALPHA\n"
	wantFixes := []check.Fix{
		{Kind: check.FixPromptValue, Field: "ALPHA", Label: "ALPHA", Hint: "used in jobs:second:script, jobs:second:image", Store: check.StoreSession},
		{Kind: check.FixPromptValue, Field: "ZED", Label: "ZED", Hint: "used in jobs:first:script, jobs:second:script", Store: check.StoreSession},
	}
	table := []struct {
		name   string
		prompt bool
		run    check.RunOptions
		status check.Status
		why    string
	}{
		{"prompt on", true, check.RunOptions{}, check.StatusNeedsInput, "ADR-0294 D2: with the screen the finding asks for the value"},
		{"prompt off", false, check.RunOptions{}, check.StatusFail, "ADR-0294 D5: without the screen the finding is the plain failure, fixes stay for the JSON consumer"},
		{"prompt on, non-interactive", true, check.RunOptions{NonInteractive: true}, check.StatusFail, "ADR-0294 D5: the scheduler collapses needs_input to fail"},
	}
	var control check.Outcome
	for _, c := range table {
		o := undefinedOutcome(t, ci, nil, check.EnvOptions{Prompt: c.prompt}, c.run)
		if c.name == "prompt off" {
			control = o
		}
		if o.Result.Status != c.status {
			t.Errorf("%s: Status = %s, want %s\nwhy: %s", c.name, o.Result.Status, c.status, c.why)
		}
		if diff := cmp.Diff(wantFixes, o.Result.Fixes); diff != "" {
			t.Errorf("%s: Fixes (-want +got):\n%s\nwhy: %s", c.name, diff, c.why)
		}
	}
	if control.Result.Status != check.StatusFail {
		t.Fatalf("control: prompt off ends in %s, want fail", control.Result.Status)
	}
	for _, c := range table[:1] {
		o := undefinedOutcome(t, ci, nil, check.EnvOptions{Prompt: c.prompt}, c.run)
		if o.Severity != control.Severity {
			t.Errorf("Severity = %s with prompt, %s without; the prompt must not change it", o.Severity, control.Severity)
		}
		if o.Result.Detail != control.Result.Detail || o.Result.Long != control.Result.Long {
			t.Errorf("why: the prompt changes the status only\nprompt: %q / %q\nplain:  %q / %q", o.Result.Detail, o.Result.Long, control.Result.Detail, control.Result.Long)
		}
	}
}

func TestVarUndefinedFixesTwice(t *testing.T) {
	t.Parallel()
	const ci = "a:\n  script: echo $ZED $MID $ALPHA\n"
	first := undefinedOutcome(t, ci, nil, check.EnvOptions{Prompt: true}, check.RunOptions{})
	for range 5 {
		again := undefinedOutcome(t, ci, nil, check.EnvOptions{Prompt: true}, check.RunOptions{})
		if diff := cmp.Diff(first.Result, again.Result, cmpopts.IgnoreFields(check.Result{}, "Duration")); diff != "" {
			t.Fatalf("why: the order of fixes is by name, not by map iteration\nresults (-first +again):\n%s", diff)
		}
	}
	var names []string
	for _, f := range first.Result.Fixes {
		names = append(names, f.Field)
	}
	if diff := cmp.Diff([]string{"ALPHA", "MID", "ZED"}, names); diff != "" {
		t.Errorf("fix fields (-want +got):\n%s", diff)
	}
}

func TestVarUndefinedWithoutFindingsAsksNothing(t *testing.T) {
	t.Parallel()
	const ci = "a:\n  script: echo $ZED\n"
	defined := []vars.Var{{Name: "ZED", Value: "v", Level: vars.LevelCLI, Source: vars.SourceAsked, Origin: "session"}}
	missing := undefinedOutcome(t, ci, nil, check.EnvOptions{Prompt: true}, check.RunOptions{})
	if missing.Result.Status != check.StatusNeedsInput {
		t.Fatalf("control: the undefined variable ends in %s, want needs_input", missing.Result.Status)
	}
	got := undefinedOutcome(t, ci, defined, check.EnvOptions{Prompt: true}, check.RunOptions{})
	if got.Result.Status != check.StatusPass || len(got.Result.Fixes) != 0 {
		t.Errorf("why: ADR-0294 D4: a session answer defines the name, the recheck passes with no fixes\nStatus = %s, Fixes = %v", got.Result.Status, got.Result.Fixes)
	}
}
