package app_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

const configCasesDir = "../../testdata/checks/config"

func TestConfigChecksOverALintRun(t *testing.T) {
	t.Parallel()

	const (
		pass   = "pass"
		fail   = "fail"
		warn   = "warn"
		gated  = "skip/depends_failed"
		notApp = "skip/not_applicable"
	)
	tests := []struct {
		name         string
		dir          string
		envErr       bool
		allowUnknown bool
		reached      int
		leading      []string
		want         map[check.ID]string
		detail       map[check.ID]string
		lacks        map[check.ID]string
	}{
		{
			name: "clean", dir: "clean", reached: 8,
			want: map[check.ID]string{
				check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass,
				check.CfgExtends: pass, check.CfgReference: pass, check.CfgAccepted: pass, check.CfgDeprecated: pass,
				check.CfgSchema: pass, check.CfgStages: pass, check.CfgRules: pass, check.CfgNeeds: pass,
				check.CfgLimits: pass, check.CfgScript: pass, check.CfgJobname: pass,
				check.CfgSpec: pass, check.CfgInterp: pass,
			},
		},
		{
			name: "a clean template", dir: "spec-clean", reached: 8,
			want: map[check.ID]string{check.CfgSpec: pass, check.CfgInterp: pass, check.CfgSchema: pass, check.CfgRules: pass},
		},
		{
			name: "an unclosed interpolation block is a literal", dir: "interp-unclosed", reached: 8,
			want: map[check.ID]string{check.CfgSpec: pass, check.CfgInterp: pass, check.CfgSchema: pass},
		},
		{
			name: "the first document without spec warns", dir: "spec-no-header", reached: 8,
			want:   map[check.ID]string{check.CfgSpec: warn, check.CfgInterp: pass, check.CfgSchema: pass, check.CfgYaml: pass},
			detail: map[check.ID]string{check.CfgSpec: ".gitlab-ci.yml:5:"},
			lacks:  map[check.ID]string{check.CfgSpec: " more"},
		},
		{
			name: "a third document warns", dir: "spec-three-docs", reached: 8,
			want:   map[check.ID]string{check.CfgSpec: warn, check.CfgInterp: pass, check.CfgSchema: pass, check.CfgYaml: pass},
			detail: map[check.ID]string{check.CfgSpec: ".gitlab-ci.yml:6:"},
		},
		{
			name: "an unanchored regex warns", dir: "spec-regex-unanchored", reached: 8,
			want:   map[check.ID]string{check.CfgSpec: warn, check.CfgInterp: pass, check.CfgSchema: pass},
			detail: map[check.ID]string{check.CfgSpec: ".gitlab-ci.yml:5:"},
			lacks:  map[check.ID]string{check.CfgSpec: " more"},
		},
		{
			name: "an unknown input type", dir: "spec-type-unknown", reached: -1,
			leading: []string{"cfg.spec"},
			want:    map[check.ID]string{check.CfgSpec: fail, check.CfgYaml: pass},
			detail:  map[check.ID]string{check.CfgSpec: ".gitlab-ci.yml:4:"},
			lacks:   map[check.ID]string{check.CfgSpec: " more"},
		},
		{
			name: "a default that does not fit the type", dir: "spec-default-type", reached: -1,
			leading: []string{"cfg.spec"},
			want:    map[check.ID]string{check.CfgSpec: fail},
			detail:  map[check.ID]string{check.CfgSpec: ".gitlab-ci.yml:5:"},
			lacks:   map[check.ID]string{check.CfgSpec: " more"},
		},
		{
			name: "a default outside the options", dir: "spec-default-options", reached: -1,
			leading: []string{"cfg.spec"},
			want:    map[check.ID]string{check.CfgSpec: fail},
			detail:  map[check.ID]string{check.CfgSpec: ".gitlab-ci.yml:5:"},
			lacks:   map[check.ID]string{check.CfgSpec: " more"},
		},
		{
			name: "a regex that does not compile", dir: "spec-regex-broken", reached: -1,
			leading: []string{"cfg.spec"},
			want:    map[check.ID]string{check.CfgSpec: fail},
			detail:  map[check.ID]string{check.CfgSpec: ".gitlab-ci.yml:5:"},
			lacks:   map[check.ID]string{check.CfgSpec: " more"},
		},
		{
			name: "a rule of an input that reads an undeclared input", dir: "spec-rules-undefined", reached: -1,
			leading: []string{"cfg.inputrefs"},
			want:    map[check.ID]string{check.CfgInputrefs: fail, check.CfgSpec: pass, check.CfgRules: pass},
			detail:  map[check.ID]string{check.CfgInputrefs: ".gitlab-ci.yml:5:"},
		},
		{
			name: "the rules of two inputs that read each other", dir: "spec-rules-cycle", reached: -1,
			leading: []string{"cfg.inputrefs"},
			want:    map[check.ID]string{check.CfgInputrefs: fail, check.CfgSpec: pass, check.CfgRules: pass},
			detail:  map[check.ID]string{check.CfgInputrefs: ".gitlab-ci.yml:3:"},
		},
		{
			name: "an interpolation of an undeclared input", dir: "interp-undefined", reached: -1,
			leading: []string{"cfg.interp"},
			want:    map[check.ID]string{check.CfgInterp: fail, check.CfgSpec: pass},
			detail:  map[check.ID]string{check.CfgInterp: ".gitlab-ci.yml:7:11: unknown interpolation provided: `nosuch` in `inputs.nosuch`"},
			lacks:   map[check.ID]string{check.CfgInterp: " more"},
		},
		{
			name: "an unknown interpolation function", dir: "interp-function-unknown", reached: -1,
			leading: []string{"cfg.interp"},
			want:    map[check.ID]string{check.CfgInterp: fail, check.CfgSpec: pass},
			detail:  map[check.ID]string{check.CfgInterp: ".gitlab-ci.yml:7:11: no function matching `nosuch`: check that the function name, arguments, and types are correct"},
			lacks:   map[check.ID]string{check.CfgInterp: " more"},
		},
		{
			name: "an interpolation function of the wrong arity", dir: "interp-arity", reached: -1,
			leading: []string{"cfg.interp"},
			want:    map[check.ID]string{check.CfgInterp: fail, check.CfgSpec: pass},
			detail:  map[check.ID]string{check.CfgInterp: ".gitlab-ci.yml:7:11: no function matching `truncate(2)`: check that the function name, arguments, and types are correct"},
			lacks:   map[check.ID]string{check.CfgInterp: " more"},
		},
		{
			name: "a fourth function in one block", dir: "interp-four-functions", reached: -1,
			leading: []string{"cfg.interp"},
			want:    map[check.ID]string{check.CfgInterp: fail, check.CfgSpec: pass},
			detail:  map[check.ID]string{check.CfgInterp: ".gitlab-ci.yml:7:11: too many functions in interpolation block"},
			lacks:   map[check.ID]string{check.CfgInterp: " more"},
		},
		{
			name: "a string function on a number input", dir: "interp-type", reached: -1,
			leading: []string{"cfg.interp"},
			want:    map[check.ID]string{check.CfgInterp: fail, check.CfgSpec: pass},
			detail:  map[check.ID]string{check.CfgInterp: ".gitlab-ci.yml:8:11: error in `truncate` function: invalid input type: truncate can only be used with string inputs"},
			lacks:   map[check.ID]string{check.CfgInterp: " more"},
		},
		{
			name: "script and trigger in one job", dir: "script-and-trigger", reached: 8,
			leading: []string{"cfg.script", "cfg.schema"},
			want:    map[check.ID]string{check.CfgScript: fail, check.CfgSchema: fail, check.CfgStages: pass},
			detail: map[check.ID]string{
				check.CfgScript: ".gitlab-ci.yml:1:1: jobs:job config these keys cannot be used together: script, trigger",
				check.CfgSchema: "jobs:job config contains unknown keys: trigger",
			},
			lacks: map[check.ID]string{check.CfgScript: " more"},
		},
		{
			name: "script and trigger in one job under allow-unknown-keys", dir: "script-and-trigger", reached: 8, allowUnknown: true,
			leading: []string{"cfg.script"},
			want:    map[check.ID]string{check.CfgScript: fail, check.CfgSchema: warn},
		},
		{
			name: "a job name over 255 characters", dir: "jobname-long", reached: 8,
			leading: []string{"cfg.jobname"},
			want:    map[check.ID]string{check.CfgJobname: fail, check.CfgScript: pass, check.CfgSchema: pass, check.CfgStages: pass},
			detail: map[check.ID]string{
				check.CfgJobname: ".gitlab-ci.yml:1:1: jobs:" + strings.Repeat("a", 256) + " name is too long (maximum is 255 characters)",
			},
			lacks: map[check.ID]string{check.CfgJobname: " more"},
		},
		{
			name: "a job named by a number", dir: "jobname-symbol", reached: 8,
			leading: []string{"cfg.jobname"},
			want:    map[check.ID]string{check.CfgJobname: fail, check.CfgScript: pass, check.CfgSchema: pass},
			detail:  map[check.ID]string{check.CfgJobname: ".gitlab-ci.yml:1:1: jobs:1 name should be a symbol"},
		},
		{
			name: "a job named by a number under allow-unknown-keys", dir: "jobname-symbol", reached: 8, allowUnknown: true,
			leading: []string{"cfg.jobname"},
			want:    map[check.ID]string{check.CfgJobname: fail, check.CfgSchema: pass},
		},
		{
			name: "a job with none of script, run and trigger", dir: "script-missing", reached: 8,
			leading: []string{"cfg.script"},
			want:    map[check.ID]string{check.CfgScript: fail, check.CfgSchema: pass, check.CfgStages: pass},
			detail:  map[check.ID]string{check.CfgScript: ".gitlab-ci.yml:1:1: jobs job config should implement the script:, run:, or trigger: keyword"},
		},
		{
			name: "too many paths in a job rule", dir: "limits-rules", reached: 8,
			want: map[check.ID]string{
				check.CfgRules: fail, check.CfgLimits: pass, check.CfgSchema: pass, check.CfgStages: pass,
			},
			detail: map[check.ID]string{check.CfgRules: ".gitlab-ci.yml:5:9: jobs:job:rules:rule:changes config has too many entries (maximum 50)"},
			lacks:  map[check.ID]string{check.CfgRules: " more"},
		},
		{
			name: "too many paths in an include rule", dir: "limits-include", reached: 3,
			want:   map[check.ID]string{check.CfgRules: fail, check.CfgLimits: notApp, check.CfgSchema: notApp},
			detail: map[check.ID]string{check.CfgRules: ".gitlab-ci.yml:6:13: include:rule:exists paths has too many entries (maximum 50)"},
			lacks:  map[check.ID]string{check.CfgRules: " more"},
		},
		{
			name: "an if of 100 tokens in a rule of spec:inputs", dir: "limits-spec-if", reached: 3,
			want:   map[check.ID]string{check.CfgRules: fail, check.CfgLimits: notApp, check.CfgStages: notApp},
			detail: map[check.ID]string{check.CfgRules: ".gitlab-ci.yml:5:15: `stage` input: if invalid expression syntax"},
			lacks:  map[check.ID]string{check.CfgRules: " and 1 more"},
		},
		{
			name: "too many paths in an include rule of a run stopped in phase 3", dir: "limits-include-halted", reached: 3,
			want:   map[check.ID]string{check.CfgRules: fail, check.CfgLimits: notApp, check.CfgSchema: notApp},
			detail: map[check.ID]string{check.CfgRules: ".gitlab-ci.yml:5:11: include:rule:changes config has too many entries (maximum 50)"},
		},
		{
			name: "valid needs", dir: "needs-valid", reached: 8,
			want: map[check.ID]string{check.CfgNeeds: pass, check.CfgStages: pass, check.CfgSchema: pass},
		},
		{
			name: "a need on a missing job", dir: "needs-undefined", reached: 8,
			leading: []string{"cfg.needs"},
			want:    map[check.ID]string{check.CfgNeeds: fail, check.CfgSchema: pass, check.CfgStages: pass},
			detail:  map[check.ID]string{check.CfgNeeds: ".gitlab-ci.yml:3:1: test job: undefined need: ghost"},
			lacks:   map[check.ID]string{check.CfgNeeds: " more"},
		},
		{
			name: "a forward need and a cycle: the first error alone", dir: "needs-two", reached: 8,
			leading: []string{"cfg.needs"},
			want:    map[check.ID]string{check.CfgNeeds: fail, check.CfgStages: pass},
			detail: map[check.ID]string{
				check.CfgNeeds: ".gitlab-ci.yml:2:1: build job: need test is not defined in current or prior stages",
			},
			lacks: map[check.ID]string{check.CfgNeeds: " more"},
		},
		{
			name: "unknown key", dir: "schema-unknown", reached: 8,
			leading: []string{"cfg.schema"},
			want:    map[check.ID]string{check.CfgSchema: fail, check.CfgStages: pass, check.CfgAccepted: pass},
			detail:  map[check.ID]string{check.CfgSchema: ".gitlab-ci.yml:3:3: jobs:job config contains unknown keys: zeta"},
		},
		{
			name: "a root that is not a mapping stops before phase 8", dir: "schema-root-sequence", reached: -1,
			leading: []string{"cfg.schema"},
			want:    map[check.ID]string{check.CfgYaml: pass, check.CfgSchema: fail, check.CfgStages: notApp, check.CfgRules: notApp, check.CfgNeeds: notApp},
			detail:  map[check.ID]string{check.CfgSchema: ".gitlab-ci.yml:1:1: Invalid configuration format"},
		},
		{
			name: "unknown key under allow-unknown-keys", dir: "schema-unknown", reached: 8, allowUnknown: true,
			want:   map[check.ID]string{check.CfgSchema: warn, check.CfgStages: pass, check.CfgAccepted: pass},
			detail: map[check.ID]string{check.CfgSchema: ".gitlab-ci.yml:3:3: "},
		},
		{
			name: "parallel 0", dir: "parallel-zero", reached: 8,
			leading: []string{"cfg.schema"},
			want:    map[check.ID]string{check.CfgSchema: fail, check.CfgStages: pass},
			detail:  map[check.ID]string{check.CfgSchema: "jobs:job:parallel config must be greater than or equal to 1"},
			lacks:   map[check.ID]string{check.CfgSchema: " more"},
		},
		{
			name: "undeclared stage beside an unused one", dir: "stages-undeclared", reached: 8,
			leading: []string{"cfg.stages"},
			want:    map[check.ID]string{check.CfgSchema: pass, check.CfgStages: fail},
			detail:  map[check.ID]string{check.CfgStages: ".gitlab-ci.yml:3:3: job job: chosen stage deploy does not exist"},
			lacks:   map[check.ID]string{check.CfgStages: " more"},
		},
		{
			name: "unused stage", dir: "stages-unused", reached: 8,
			want:   map[check.ID]string{check.CfgSchema: pass, check.CfgStages: pass},
			detail: map[check.ID]string{check.CfgStages: ".gitlab-ci.yml:1:10: stages: stage build "},
		},
		{
			name: "an if of a job rule that does not parse", dir: "rules-if-job", reached: 8,
			leading: []string{"cfg.rules"},
			want:    map[check.ID]string{check.CfgRules: fail, check.CfgSchema: pass, check.CfgStages: pass},
			detail:  map[check.ID]string{check.CfgRules: "jobs:job:rules:rule if invalid expression syntax"},
			lacks:   map[check.ID]string{check.CfgRules: " more"},
		},
		{
			name: "an if of a workflow rule that does not parse", dir: "rules-if-workflow", reached: 8,
			leading: []string{"cfg.rules"},
			want:    map[check.ID]string{check.CfgRules: fail, check.CfgSchema: pass},
			detail:  map[check.ID]string{check.CfgRules: "workflow:rules:rule if invalid expression syntax"},
		},
		{
			name: "an if of an include rule that does not parse", dir: "rules-if-include",
			leading: []string{"cfg.rules"}, reached: -1,
			want:   map[check.ID]string{check.CfgRules: fail},
			detail: map[check.ID]string{check.CfgRules: ".gitlab-ci.yml:4:"},
		},
		{
			name: "an if of a rule of spec:inputs that does not parse", dir: "rules-if-spec",
			leading: []string{"cfg.rules"}, reached: -1,
			want:   map[check.ID]string{check.CfgRules: fail},
			detail: map[check.ID]string{check.CfgRules: ".gitlab-ci.yml:5:"},
		},
		{
			name: "when manual in a workflow rule", dir: "rules-when-workflow", reached: 8,
			leading: []string{"cfg.rules"},
			want:    map[check.ID]string{check.CfgRules: fail, check.CfgSchema: pass},
			detail:  map[check.ID]string{check.CfgRules: "workflow:rules:rule when unknown value: manual"},
		},
		{
			name: "extends cycle", dir: "extends-cycle", reached: 4,
			leading: []string{"cfg.extends"},
			want: map[check.ID]string{
				check.CfgYaml: pass, check.CfgDupes: pass,
				check.CfgExtends: fail, check.CfgReference: notApp, check.CfgAccepted: notApp, check.CfgDeprecated: notApp,
			},
			detail: map[check.ID]string{check.CfgExtends: ".gitlab-ci.yml:2:3: "},
		},
		{
			name: "reference to a missing path", dir: "reference-missing", reached: 5,
			leading: []string{"cfg.reference"},
			want: map[check.ID]string{
				check.CfgYaml: pass, check.CfgDupes: pass,
				check.CfgExtends: pass, check.CfgReference: fail, check.CfgAccepted: notApp, check.CfgDeprecated: notApp,
			},
			detail: map[check.ID]string{check.CfgReference: ".gitlab-ci.yml:2:11: "},
		},
		{
			name: "accepted key", dir: "accepted", reached: 8,
			want: map[check.ID]string{
				check.CfgYaml: pass, check.CfgDupes: pass,
				check.CfgExtends: pass, check.CfgReference: pass, check.CfgAccepted: fail, check.CfgDeprecated: pass,
			},
			detail: map[check.ID]string{check.CfgAccepted: ".gitlab-ci.yml:3:3: jobs:job:id_tokens "},
		},
		{
			name: "only without rules", dir: "deprecated", reached: 8,
			want: map[check.ID]string{
				check.CfgYaml: pass, check.CfgDupes: pass,
				check.CfgExtends: pass, check.CfgReference: pass, check.CfgAccepted: pass, check.CfgDeprecated: fail,
			},
			detail: map[check.ID]string{check.CfgDeprecated: ".gitlab-ci.yml:3:3: jobs:job:only "},
		},
		{
			name: "bom", dir: "bom", reached: -1,
			want:   map[check.ID]string{check.CfgFile: pass, check.CfgBom: fail, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass},
			detail: map[check.ID]string{check.CfgBom: ".gitlab-ci.yml:1:1: "},
		},
		{
			name: "crlf", dir: "crlf", reached: -1,
			want:   map[check.ID]string{check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: fail, check.CfgYaml: pass, check.CfgDupes: pass},
			detail: map[check.ID]string{check.CfgCrlf: ".gitlab-ci.yml:1:5: 2 lines end with CRLF"},
		},
		{
			name: "duplicate key", dir: "dupes", reached: -1,
			want:   map[check.ID]string{check.CfgFile: pass, check.CfgBom: pass, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: fail},
			detail: map[check.ID]string{check.CfgDupes: ".gitlab-ci.yml:"},
		},
		{
			name: "syntax error after a bom and crlf", dir: "syntax", reached: 1,
			leading: []string{"cfg.yaml", "cfg.bom", "cfg.crlf"},
			want:    map[check.ID]string{check.CfgFile: pass, check.CfgBom: fail, check.CfgCrlf: fail, check.CfgYaml: fail, check.CfgDupes: gated},
			detail:  map[check.ID]string{check.CfgYaml: ".gitlab-ci.yml:", check.CfgBom: ".gitlab-ci.yml:1:1: "},
		},
		{
			name: "empty file", dir: "empty", reached: -1,
			leading: []string{"cfg.file"},
			want:    map[check.ID]string{check.CfgFile: fail, check.CfgBom: gated, check.CfgCrlf: gated, check.CfgYaml: gated, check.CfgDupes: gated},
		},
		{
			name: "no file", dir: "", envErr: true, reached: 0,
			leading: []string{"cfg.file"},
			want:    map[check.ID]string{check.CfgFile: fail, check.CfgBom: gated, check.CfgCrlf: gated, check.CfgYaml: gated, check.CfgDupes: gated},
			detail:  map[check.ID]string{check.CfgFile: ".gitlab-ci.yml"},
		},
		{
			name: "bom in an included file", dir: "include-bom", reached: -1,
			want:   map[check.ID]string{check.CfgFile: pass, check.CfgBom: fail, check.CfgCrlf: pass, check.CfgYaml: pass, check.CfgDupes: pass},
			detail: map[check.ID]string{check.CfgBom: "inc.yml:1:1: "},
			lacks:  map[check.ID]string{check.CfgBom: ".gitlab-ci.yml"},
		},
	}

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConfiguration}})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			if tc.dir != "" {
				if err := os.CopyFS(root, os.DirFS(filepath.Join(configCasesDir, tc.dir))); err != nil {
					t.Fatalf("copying the case %s: %v", tc.dir, err)
				}
			}

			opts := app.LintOptions{File: ".gitlab-ci.yml", Root: root, AllowUnknownKeys: tc.allowUnknown, GitLabVersion: pinnedVersion}
			res, err := app.Lint(context.Background(), opts, emitter(&recorder{}))
			if (err != nil) != tc.envErr {
				t.Fatalf("Lint error = %v, want an environment error: %t", err, tc.envErr)
			}

			rep := app.ResolveReportOf(res)
			if tc.reached >= 0 && rep.Reached != tc.reached {
				t.Errorf("Reached = %d, want %d", rep.Reached, tc.reached)
			}
			if tc.reached < 0 && rep.Reached < 1 {
				t.Errorf("Reached = %d, want phase 1 at least: the file was read", rep.Reached)
			}
			codes := append(codesOf(rep.Diags), codesOf(rep.Warnings)...)
			if len(codes) < len(tc.leading) || !slices.Equal(codes[:len(tc.leading)], tc.leading) {
				t.Errorf("report codes = %v, want them to start with %v", codes, tc.leading)
			}

			if tc.dir == "schema-root-sequence" {
				if len(rep.Diags.Errs) != 1 {
					t.Fatalf("diagnostics = %v, want exactly one", rep.Diags.Errs)
				}
				if got, want := rep.Diags.Errs[0].Msg, "Invalid configuration format"; got != want {
					t.Errorf("Msg = %q, want %q", got, want)
				}
				if got, want := rep.Diags.Errs[0].Hint, "the top level of the configuration must be a mapping of keys"; got != want {
					t.Errorf("Hint = %q, want %q", got, want)
				}
			}

			env := app.NewCheckEnvFor(config.Checks{}, true, app.CheckInputs{Root: root, NoGit: true, Resolve: rep})
			outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			got := map[check.ID]string{}
			details := map[check.ID]string{}
			for _, o := range outcomes {
				if _, ours := tc.want[o.Spec.ID]; !ours {
					continue
				}
				s := o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					s += "/" + o.Result.Reason.String()
				}
				got[o.Spec.ID] = s
				details[o.Spec.ID] = o.Result.Detail
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("outcomes (-want +got):\n%s\nreport: %v", diff, rep.Diags.Error())
			}
			for id, sub := range tc.detail {
				if !strings.Contains(details[id], sub) {
					t.Errorf("%s: Detail = %q, want it to hold %q", id, details[id], sub)
				}
			}
			for id, sub := range tc.lacks {
				if strings.Contains(details[id], sub) {
					t.Errorf("%s: Detail = %q, want it not to hold %q", id, details[id], sub)
				}
			}
		})
	}
}
