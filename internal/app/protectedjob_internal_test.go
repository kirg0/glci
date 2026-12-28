package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

type protectedJobRun struct {
	declared  []config.Secret
	stored    []vars.Var
	protected bool
	cli       []vars.Var
	profile   []vars.Var
	dotenv    []vars.Var
	job       func(*model.ResolvedJob)
}

func (p protectedJobRun) run(t *testing.T) jobVariables {
	t.Helper()

	opts := LintOptions{ProfileInput: ProfileInput{Source: "push", Ref: "main", Protected: p.protected, Variables: p.profile}, Vars: p.cli, Environ: []string{}}
	var res CheckResult
	res.loaded.Config.Secrets = p.declared
	res.stored = p.stored
	res.variables = newRunVariables(context.Background(), testfs.TempDir(t), opts, vars.Local{DefaultBranch: "main"})
	facts := res.variables.facts()
	facts.ProjectDir = zzzProjectDir
	tables := newJobTables(res, opts, facts)
	tables.dotenv = p.dotenv
	got, diags := tables.of(zzzJob(p.job), 1, time.Time{})
	if !diags.IsEmpty() {
		t.Fatalf("diagnostics: %v", diags.Error())
	}

	return got
}

// How the runner got a name: "file", "env" or "" when the job has no such variable
func gotName(v jobVariables, name string) (how, value string) {
	for _, f := range v.fileVars {
		if f.Name == name {
			how, value = "file", f.Value
		}
	}
	for _, kv := range v.env {
		if n, val, _ := strings.Cut(kv, "="); n == name {
			if how == "file" {
				return "both", val
			}
			how, value = "env", val
		}
	}

	return how, value
}

func jobSecret(name string, file *bool) func(*model.ResolvedJob) {
	return func(rj *model.ResolvedJob) {
		rj.Secrets = map[string]model.Secret{name: {Name: name, File: file}}
	}
}

func TestSecretsKeyOfAJobShapesTheVariable(t *testing.T) {
	t.Parallel()

	const value = "zzz-s3cret-Qx7"
	const literal = "pa$$word-Qx7"
	yes, no := new(true), new(false)
	declared := []config.Secret{{Name: "ZZZ_X"}}
	typed := []config.Secret{{Name: "ZZZ_X", Type: config.SecretTypeFile}}
	stored := []vars.Var{{Name: "ZZZ_X", Value: value, Masked: true, Level: vars.LevelSecret}}
	cli := []vars.Var{{Name: "ZZZ_X", Value: "zzz-cli-Qx7", Level: vars.LevelCLI, Source: vars.SourceFlag}}
	yaml := func(rj *model.ResolvedJob) {
		rj.Env = model.Variables{Values: map[string]model.Variable{"ZZZ_X": {Value: "zzz-yaml"}}, Order: []string{"ZZZ_X"}}
		jobSecret("ZZZ_X", nil)(rj)
	}

	tests := []struct {
		name   string
		why    string
		run    protectedJobRun
		how    string
		value  string
		masked bool
	}{
		{name: "file not stated", why: "a file by default", run: protectedJobRun{declared: declared, stored: stored, job: jobSecret("ZZZ_X", nil)}, how: "file", value: value, masked: true},
		{name: "file true", why: "the default, stated", run: protectedJobRun{declared: declared, stored: stored, job: jobSecret("ZZZ_X", yes)}, how: "file", value: value, masked: true},
		{name: "file false over type file", why: "the job decides", run: protectedJobRun{declared: typed, stored: stored, job: jobSecret("ZZZ_X", no)}, how: "env", value: value, masked: true},
		{name: "a neighbour job keeps type file", why: "type of config.yml acts in the other jobs", run: protectedJobRun{declared: typed, stored: stored}, how: "file", value: value, masked: true},
		{name: "a neighbour job without a type", why: "control: nothing makes it a file", run: protectedJobRun{declared: declared, stored: stored}, how: "env", value: value, masked: true},
		{
			name: "a value with dollars", why: "Raw, so it is not expanded",
			run: protectedJobRun{declared: declared, stored: []vars.Var{{Name: "ZZZ_X", Value: literal, Masked: true, Level: vars.LevelSecret}}, job: jobSecret("ZZZ_X", no)},
			how: "env", value: literal, masked: true,
		},
		{name: "--var", why: "a value of levels 1-5 takes the form", run: protectedJobRun{declared: declared, stored: stored, cli: cli, job: jobSecret("ZZZ_X", nil)}, how: "file", value: "zzz-cli-Qx7", masked: true},
		{
			name: "a variable of the profile", why: "level 3",
			run: protectedJobRun{declared: declared, profile: []vars.Var{{Name: "ZZZ_X", Value: "zzz-prof-Qx7", Level: vars.LevelProfile, Source: vars.SourceDeclared}}, job: jobSecret("ZZZ_X", nil)},
			how: "file", value: "zzz-prof-Qx7", masked: true,
		},
		{
			name: "type file, typed into the form", why: "a value of the form follows type file",
			run: protectedJobRun{declared: typed, cli: []vars.Var{{Name: "ZZZ_X", Value: "zzz-form-Qx7", Masked: true, Level: vars.LevelCLI, Source: vars.SourceAsked}}},
			how: "file", value: "zzz-form-Qx7", masked: true,
		},
		{name: "type file, --var", why: "a flag stays a value", run: protectedJobRun{declared: typed, stored: stored, cli: cli}, how: "env", value: "zzz-cli-Qx7"},
		{name: "variables of the job without a value of levels 1-5", why: "a YAML value is left alone", run: protectedJobRun{declared: declared, job: yaml}, how: "env", value: "zzz-yaml"},
		{
			name: "dotenv", why: "a dotenv value is left alone",
			run: protectedJobRun{declared: declared, dotenv: []vars.Var{{Name: "ZZZ_X", Value: "zzz-dotenv", Level: vars.LevelDotenv}}, job: jobSecret("ZZZ_X", nil)},
			how: "env", value: "zzz-dotenv",
		},
		{name: "not declared in config.yml", why: "the job gets no variable", run: protectedJobRun{stored: stored, job: jobSecret("ZZZ_X", nil)}},
		{
			name: "protected, named by the job", why: "the filter comes before the form",
			run: protectedJobRun{declared: []config.Secret{{Name: "ZZZ_X", Protected: true}}, stored: stored, job: jobSecret("ZZZ_X", nil)},
		},
		{
			name: "protected on a protected ref", why: "control of the row above",
			run: protectedJobRun{declared: []config.Secret{{Name: "ZZZ_X", Protected: true}}, stored: stored, protected: true, job: jobSecret("ZZZ_X", nil)},
			how: "file", value: value, masked: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.run.run(t)
			how, val := gotName(got, "ZZZ_X")
			if how != tc.how || val != tc.value {
				t.Errorf("why: %s\nZZZ_X = %q %q, want %q %q", tc.why, how, val, tc.how, tc.value)
			}
			if tc.masked && !slices.Contains(got.masked, tc.value) {
				t.Errorf("why: %s\nmasked = %q, want it to hold %q", tc.why, got.masked, tc.value)
			}
		})
	}
}

func TestHiddenSecretIsStillMaskedInAJob(t *testing.T) {
	t.Parallel()

	const value = "zzz-hidden-Qx7"
	run := protectedJobRun{
		declared: []config.Secret{{Name: "ZZZ_X", Protected: true}},
		stored:   []vars.Var{{Name: "ZZZ_X", Value: value, Masked: true, Level: vars.LevelSecret}},
	}
	control := run
	control.protected = true
	if how, val := gotName(control.run(t), "ZZZ_X"); how != "env" || val != value {
		t.Fatalf("control: a protected ref gives the job %q %q, want the value", how, val)
	}

	got := run.run(t)
	if how, val := gotName(got, "ZZZ_X"); how != "" {
		t.Errorf("ZZZ_X = %q %q, want no variable on an unprotected ref", how, val)
	}
	if !slices.Contains(got.masked, value) {
		t.Errorf("masked = %q, want the hidden value: a script that prints it must not reach the log", got.masked)
	}
}

func TestHiddenSecretReachesNoReference(t *testing.T) {
	t.Parallel()

	const value = "zzz-hidden-Qx7"
	run := protectedJobRun{
		declared: []config.Secret{{Name: "ZZZ_X", Protected: true}},
		stored:   []vars.Var{{Name: "ZZZ_X", Value: value, Masked: true, Level: vars.LevelSecret}},
		job: func(rj *model.ResolvedJob) {
			rj.Env = model.Variables{
				Values: map[string]model.Variable{"Y": {Value: "$ZZZ_X"}, "Z": {Value: "${}"}},
				Order:  []string{"Y", "Z"},
			}
		},
	}
	control := run
	control.protected = true
	if _, val := gotName(control.run(t), "Y"); val != value {
		t.Fatalf("control: Y = %q on a protected ref, want the secret", val)
	}

	got := run.run(t)
	for _, name := range []string{"Y", "Z"} {
		if how, val := gotName(got, name); how != "env" || strings.Contains(val, value) {
			t.Errorf("%s = %q %q, want a variable without the hidden value", name, how, val)
		}
	}
	if !slices.Contains(got.masked, value) {
		t.Errorf("masked = %q, want the hidden value", got.masked)
	}
}
