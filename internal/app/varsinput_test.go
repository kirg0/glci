package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

const varsConfigFile = ".glci/config.yml"

const varsConfig = "version: 1\n" +
	"variables:\n" +
	"  STEP_CLI:\n" +
	"    default: default\n" +
	"  STEP_FILE:\n" +
	"    default: default\n" +
	"  STEP_PROFILE:\n" +
	"    default: default\n" +
	"  STEP_DEFAULT:\n" +
	"    default: default\n" +
	"  NO_DEFAULT:\n" +
	"    description: asked for, never written\n" +
	"    protected: true\n" +
	"secrets:\n" +
	"  - name: SSH_PRIVATE_KEY\n" +
	"    type: file\n" +
	"  - name: DEPLOY_TOKEN\n" +
	"    protected: true\n" +
	"ignore_vars:\n" +
	"  - \"BASH_*\"\n"

func writeVarsRepo(t *testing.T, files map[string]string) string {
	t.Helper()

	root := testfs.TempDir(t)
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	return root
}

func loadVarsConfig(t *testing.T, root string) config.Result {
	t.Helper()

	loaded, diags := config.Loader{Root: root, NoGit: true, Env: func(string) (string, bool) { return "", false }}.Load()
	if !diags.IsEmpty() {
		t.Fatalf("loading the configuration: %v", diags)
	}

	return loaded
}

func varsLadderOptions(root string) app.LintOptions {
	return app.LintOptions{
		Root:  root,
		NoGit: true,
		ProfileInput: app.ProfileInput{
			Source:    "push",
			Ref:       "main",
			Protected: true,
			Variables: []vars.Var{
				{Name: "STEP_CLI", Value: "profile", Level: vars.LevelProfile},
				{Name: "STEP_FILE", Value: "profile", Level: vars.LevelProfile},
				{Name: "STEP_PROFILE", Value: "profile", Level: vars.LevelProfile},
			},
		},
		VarFiles:      []string{"first.env", "second.yml"},
		Vars:          []vars.Var{{Name: "STEP_CLI", Value: "--var", Level: vars.LevelCLI}},
		GitLabVersion: pinnedVersion,
	}
}

func pointedAt(src string, pos errs.Position) string {
	lines := strings.Split(src, "\n")
	if pos.Line < 1 || pos.Line > len(lines) {
		return ""
	}
	l := lines[pos.Line-1]
	if pos.Col < 1 || pos.Col > len(l)+1 {
		return ""
	}

	return l[pos.Col-1:]
}

func TestVarsInputForChainLadder(t *testing.T) {
	t.Parallel()

	root := writeVarsRepo(t, map[string]string{
		varsConfigFile: varsConfig,
		"first.env":    "STEP_CLI=first\nSTEP_FILE=first\nSTEP_SECOND=first\n",
		"second.yml":   "STEP_SECOND: second\n",
	})
	in, diags := app.VarsInputFor(context.Background(), root, varsLadderOptions(root), loadVarsConfig(t, root), app.CheckFlags{})
	if !diags.IsEmpty() {
		t.Fatalf("VarsInputFor diagnostics: %v", diags)
	}

	got := map[string]string{}
	for _, v := range in.Chain.Vars() {
		got[v.Name] = v.Value + " at " + v.Level.String()
	}
	want := map[string]string{
		"STEP_CLI":     "--var at --var",
		"STEP_FILE":    "first at --var-file",
		"STEP_SECOND":  "second at --var-file",
		"STEP_PROFILE": "profile at profile",
		"STEP_DEFAULT": "default at config",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("chain (-want +got); NO_DEFAULT has no value and is not on it:\n%s", diff)
	}

	def, ok := in.Chain.Lookup("STEP_DEFAULT")
	if !ok {
		t.Fatalf("STEP_DEFAULT is not on the chain")
	}
	if def.Pos.File != varsConfigFile {
		t.Errorf("STEP_DEFAULT is placed in %q, want %s", def.Pos.File, varsConfigFile)
	}
	if at := pointedAt(varsConfig, def.Pos); !strings.HasPrefix(at, "default") {
		t.Errorf("STEP_DEFAULT is placed at %s, which points at %q; want the default key under STEP_DEFAULT", def.Pos, at)
	}
	if line := strings.Split(varsConfig, "\n")[def.Pos.Line-2]; line != "  STEP_DEFAULT:" {
		t.Errorf("the line above the position of STEP_DEFAULT is %q, want its own key", line)
	}
}

func TestVarsInputForDeclaredIgnoreAndProfile(t *testing.T) {
	t.Parallel()

	root := writeVarsRepo(t, map[string]string{
		varsConfigFile: varsConfig,
		"first.env":    "STEP_CLI=first\n",
		"second.yml":   "STEP_SECOND: second\n",
	})
	in, diags := app.VarsInputFor(context.Background(), root, varsLadderOptions(root), loadVarsConfig(t, root), app.CheckFlags{IgnoreVars: []string{"npm_config_*"}})
	if !diags.IsEmpty() {
		t.Fatalf("VarsInputFor diagnostics: %v", diags)
	}

	type decl struct {
		Name                    string
		Secret, File, Protected bool
	}
	var got []decl
	for _, d := range in.Declared {
		got = append(got, decl{d.Name, d.Secret, d.File, d.Protected})
	}
	want := []decl{
		{Name: "NO_DEFAULT", Protected: true},
		{Name: "STEP_CLI"},
		{Name: "STEP_DEFAULT"},
		{Name: "STEP_FILE"},
		{Name: "STEP_PROFILE"},
		{Name: "SSH_PRIVATE_KEY", Secret: true, File: true},
		{Name: "DEPLOY_TOKEN", Secret: true, Protected: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Declared (-want +got):\n%s", diff)
	}
	keys := map[string]string{
		"NO_DEFAULT":      "NO_DEFAULT:",
		"STEP_CLI":        "STEP_CLI:",
		"STEP_DEFAULT":    "STEP_DEFAULT:",
		"STEP_FILE":       "STEP_FILE:",
		"STEP_PROFILE":    "STEP_PROFILE:",
		"SSH_PRIVATE_KEY": "name: SSH_PRIVATE_KEY",
		"DEPLOY_TOKEN":    "name: DEPLOY_TOKEN",
	}
	for _, d := range in.Declared {
		if d.Pos.File != varsConfigFile {
			t.Errorf("%s is placed in %q, want %s", d.Name, d.Pos.File, varsConfigFile)
		}
		if at := pointedAt(varsConfig, d.Pos); !strings.HasPrefix(at, keys[d.Name]) {
			t.Errorf("%s is placed at %s, which points at %q; want %q", d.Name, d.Pos, at, keys[d.Name])
		}
	}

	if diff := cmp.Diff([]string{"BASH_*", "npm_config_*"}, in.Ignore); diff != "" {
		t.Errorf("Ignore (-want +got), ignore_vars then the argument:\n%s", diff)
	}

	for name, value := range map[string]string{"CI_PIPELINE_SOURCE": "push", "CI_COMMIT_REF_PROTECTED": "true"} {
		p, ok := in.Predefined.Lookup(name)
		if !ok || !p.Defined || p.Value != value {
			t.Errorf("Predefined %s = %+v (found %t), want %q", name, p, ok, value)
		}
	}

	refs, err := in.IfNames(`$CI_COMMIT_BRANCH == "main" && $DEPLOY_TARGET =~ /prod/`)
	if err != nil {
		t.Fatalf("IfNames = %v", err)
	}
	wantRefs := []vars.Ref{
		{Name: "CI_COMMIT_BRANCH", Text: "$CI_COMMIT_BRANCH", Start: 0, End: 17},
		{Name: "DEPLOY_TARGET", Text: "$DEPLOY_TARGET", Start: 31, End: 45},
	}
	if diff := cmp.Diff(wantRefs, refs); diff != "" {
		t.Errorf("IfNames (-want +got):\n%s", diff)
	}
}

func TestVarsInputForReportsAMissingVarFile(t *testing.T) {
	t.Parallel()

	root := writeVarsRepo(t, map[string]string{varsConfigFile: varsConfig})
	opts := varsLadderOptions(root)
	opts.VarFiles = []string{"absent.env"}
	in, diags := app.VarsInputFor(context.Background(), root, opts, loadVarsConfig(t, root), app.CheckFlags{})
	if diags.Len() != 1 {
		t.Fatalf("diagnostics = %v, want one for absent.env", diags)
	}
	if d := diags.Errs[0]; d.Code != "cfg.file" || d.Pos.File != "absent.env" {
		t.Errorf("diagnostic = %s %s, want cfg.file on absent.env", d.Code, d.Pos)
	}
	if in == nil {
		t.Fatalf("VarsInputFor gave no input with a var file missing")
	}
	if v, _ := in.Chain.Value("STEP_CLI"); v != "--var" {
		t.Errorf("STEP_CLI = %q, want --var: the rest of the chain stays", v)
	}
}

func TestVarChecksRunOverTheAppRegistry(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupData}})
	ours := []check.ID{check.VarUndefined, check.VarEmpty, check.VarFile, check.VarShadow, check.VarProtected}

	root := writeVarsRepo(t, map[string]string{
		varsConfigFile:   varsConfig,
		"first.env":      "STEP_CLI=first\n",
		"second.yml":     "STEP_SECOND: second\n",
		".gitlab-ci.yml": "build:\n  variables:\n    CI_JOB_NAME: mine\n  script: echo $STEP_CLI $NOPE $BASH_VERSION\n",
	})
	opts := varsLadderOptions(root)
	opts.File = ".gitlab-ci.yml"
	res, err := app.Lint(context.Background(), opts, emitter(&recorder{}))
	if err != nil || res.Failed() {
		t.Fatalf("Lint = %v, diagnostics %v", err, res.Diags)
	}
	in, diags := app.VarsInputFor(context.Background(), root, opts, loadVarsConfig(t, root), app.CheckFlags{})
	if !diags.IsEmpty() {
		t.Fatalf("VarsInputFor diagnostics: %v", diags)
	}

	tests := []struct {
		name      string
		in        app.CheckInputs
		want      map[check.ID]string
		undefined string
	}{
		{
			name: "variables gathered",
			in:   app.CheckInputs{Root: root, NoGit: true, Pipeline: res.Pipeline, Vars: in},
			want: map[check.ID]string{
				check.VarUndefined: "fail", check.VarEmpty: "pass", check.VarFile: "fail",
				check.VarShadow: "fail", check.VarProtected: "pass",
			},
			undefined: "1 variable used but defined nowhere: NOPE",
		},
		{
			name: "no variables",
			in:   app.CheckInputs{Root: root, NoGit: true, Pipeline: res.Pipeline},
			want: map[check.ID]string{
				check.VarUndefined: "skip/not_applicable", check.VarEmpty: "skip/not_applicable", check.VarFile: "skip/not_applicable",
				check.VarShadow: "skip/not_applicable", check.VarProtected: "skip/not_applicable",
			},
			undefined: "the variables of the profile were not gathered in this run",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			outcomes, err := check.Run(t.Context(), plan, app.NewCheckEnvFor(config.Checks{}, true, tc.in), check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			got := map[check.ID]string{}
			for _, o := range outcomes {
				if !strings.HasPrefix(string(o.Spec.ID), "var.") || o.Spec.ID == check.VarExpand {
					continue
				}
				v := o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					v += "/" + o.Result.Reason.String()
				}
				got[o.Spec.ID] = v
				if o.Spec.ID == check.VarUndefined && o.Result.Detail != tc.undefined {
					t.Errorf("var.undefined Detail = %q, want %q", o.Result.Detail, tc.undefined)
				}
			}
			if len(got) != len(ours) {
				t.Errorf("group D planned %d var.* checks, want %v", len(got), ours)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("verdicts (-want +got):\n%s", diff)
			}
		})
	}
}

func TestVarsInputForKnowsTheProjectDirOfTheJob(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	const remote = "https://gitlab.zzz.example/grp/sub/proj.git"
	tests := []struct {
		name    string
		why     string
		origin  bool
		cli     []vars.Var
		dir     string
		wantDir string
	}{
		{"origin", "no CI_PROJECT_DIR at the moment of the configuration, the job gets /builds/<path>", true, nil, "/builds/grp/sub/proj", "/builds/grp/sub/proj"},
		{"--var", "the chain stands over the derived directory", true, []vars.Var{{Name: "CI_PROJECT_DIR", Value: "/zzz/var", Level: vars.LevelCLI}}, "/zzz/var", "/builds/grp/sub/proj"},
		{"no remote", "an unknown directory prints the reference", false, nil, "$CI_PROJECT_DIR", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := writeVarsRepo(t, map[string]string{
				varsConfigFile: "version: 1\nsecrets:\n  - name: ZZZ_KEY\n    type: file\n",
			})
			mustGit(t, root, "init", "-q")
			if tc.origin {
				mustGit(t, root, "remote", "add", "origin", remote)
			}
			opts := app.LintOptions{
				Root:          root,
				ProfileInput:  app.ProfileInput{Source: "push", Ref: "main"},
				Vars:          tc.cli,
				GitLabVersion: pinnedVersion,
			}
			in, diags := app.VarsInputFor(context.Background(), root, opts, loadVarsConfig(t, root), app.CheckFlags{})
			if !diags.IsEmpty() {
				t.Fatalf("VarsInputFor diagnostics: %v", diags)
			}
			if in.ProjectDir != tc.wantDir {
				t.Errorf("ProjectDir = %q, want %q (%s)", in.ProjectDir, tc.wantDir, tc.why)
			}

			var file check.Check
			for _, c := range check.VarChecks() {
				if c.ID == check.VarFile {
					file = c
				}
			}
			got := file.Run(t.Context(), check.NewEnv(check.EnvOptions{Vars: in, Pipeline: &model.Pipeline{}}))
			want := "ZZZ_KEY holds the path " + tc.dir + ".tmp/ZZZ_KEY, not the value"
			if !strings.HasSuffix(got.Detail, ": "+want) {
				t.Errorf("var.file = %q, want %q (%s)", got.Detail, want, tc.why)
			}
		})
	}
}
