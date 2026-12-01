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
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

func flagVar(name, value string) vars.Var {
	return vars.Var{Name: name, Value: value, Level: vars.LevelCLI, Source: vars.SourceFlag, Origin: vars.LevelCLI.String()}
}

func ladderRepo(t *testing.T) string {
	t.Helper()

	return writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - local: /ci/$CI_PIPELINE_SOURCE.yml\n",
		"ci/push.yml":    "from-predefined:\n  script: make\n",
		"ci/web.yml":     "from-ci-env:\n  script: make\n",
		"ci/host.yml":    "from-host:\n  script: make\n",
		"ci/file1.yml":   "from-file1:\n  script: make\n",
		"ci/file2.yml":   "from-file2:\n  script: make\n",
		"ci/cli.yml":     "from-cli:\n  script: make\n",
		"ci/profile.yml": "from-profile:\n  script: make\n",
		"one.env":        "CI_PIPELINE_SOURCE=file1\n",
		"two.yml":        "CI_PIPELINE_SOURCE: file2\n",
	})
}

var profileSource = []config.FlatVariable{{Name: "CI_PIPELINE_SOURCE", Value: "profile"}}

func TestLintVariablePrecedenceOnAnIncludeValue(t *testing.T) {
	t.Parallel()

	hostEnv := []string{"CI_PIPELINE_SOURCE=host"}

	tests := []struct {
		name     string
		vars     []vars.Var
		varFiles []string
		profile  []config.FlatVariable
		hostEnv  bool
		environ  []string
		want     string
	}{
		{name: "predefined alone", want: "from-predefined"},
		{name: "the host without --host-env is not a source", environ: hostEnv, want: "from-predefined"},
		{name: "--host-env beats predefined", hostEnv: true, environ: hostEnv, want: "from-host"},
		{name: "GITLAB_CI=true answers the predefined row from the environment",
			environ: []string{"GITLAB_CI=true", "CI_PIPELINE_SOURCE=web"}, want: "from-ci-env"},
		{name: "--var-file beats the host", varFiles: []string{"one.env"}, hostEnv: true, environ: hostEnv, want: "from-file1"},
		{name: "--var-file beats predefined", varFiles: []string{"one.env"}, want: "from-file1"},
		{name: "the last --var-file wins", varFiles: []string{"one.env", "two.yml"}, want: "from-file2"},
		{name: "the last --var-file wins, reversed", varFiles: []string{"two.yml", "one.env"}, want: "from-file1"},
		{name: "--var beats every file and the host",
			vars: []vars.Var{flagVar("CI_PIPELINE_SOURCE", "cli")}, varFiles: []string{"one.env", "two.yml"},
			hostEnv: true, environ: hostEnv, want: "from-cli"},
		{name: "the last --var wins",
			vars: []vars.Var{flagVar("CI_PIPELINE_SOURCE", "file1"), flagVar("CI_PIPELINE_SOURCE", "cli")}, want: "from-cli"},
		{name: "the profile beats predefined", profile: profileSource, want: "from-profile"},
		{name: "the profile beats the host", profile: profileSource, hostEnv: true, environ: hostEnv, want: "from-profile"},
		{name: "the profile beats the environment under GITLAB_CI=true", profile: profileSource,
			environ: []string{"GITLAB_CI=true", "CI_PIPELINE_SOURCE=web"}, want: "from-profile"},
		{name: "--var-file beats the profile", profile: profileSource, varFiles: []string{"one.env"}, want: "from-file1"},
		{name: "--var beats the profile", profile: profileSource,
			vars: []vars.Var{flagVar("CI_PIPELINE_SOURCE", "cli")}, want: "from-cli"},
		{name: "--var-file, the profile and the host on one name", profile: profileSource,
			varFiles: []string{"two.yml"}, hostEnv: true, environ: hostEnv, want: "from-file2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			profile := app.ProfileInput{Profile: "default"}
			if tt.profile != nil {
				profile = app.FixtureProfile(config.Fixture{
					Path:      "fixtures/ladder.yml",
					Variables: config.FlatVariables{Entries: tt.profile},
				}, profile, nil)
			}
			res, err := app.Lint(context.Background(), app.LintOptions{
				File:         ".gitlab-ci.yml",
				Root:         ladderRepo(t),
				ProfileInput: profile,
				NoGit:        true,
				Vars:         tt.vars,
				VarFiles:     tt.varFiles,
				HostEnv:      tt.hostEnv,
				Environ:      tt.environ,
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if got := jobNames(res); !slices.Equal(got, []string{tt.want}) {
				t.Errorf("jobs = %v, want [%s]", got, tt.want)
			}
		})
	}
}

func TestLintVarFileValueIsTheTextAsWritten(t *testing.T) {
	t.Parallel()

	const others = "A: nUll\nB: 010\nC: 2024-01-01\nF: 1.10\nE: no\n"
	tests := []struct {
		name string
		file string
		want string
	}{
		{"a number with a leading zero", "T: 010\n", "from-010"},
		{"a boolean", "T: true\n", "from-true"},
		{"a quoted string", "T: 'a b'\n", "from-a-b"},
		{"a float as written", "T: 1.50\n", "from-1.50"},
		{"null in mixed case is text", others + "T: nUll\n", "from-nUll"},
		{"a leading zero beside the others", others + "T: 010\n", "from-010"},
		{"a date is text and refuses nothing", others + "T: 2024-01-01\n", "from-2024-01-01"},
		{"a float keeps its trailing zero", others + "T: 1.10\n", "from-1.10"},
		{"no is the boolean false", others + "T: no\n", "from-false"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml":    "include:\n  - local: '/ci/$T.yml'\n",
				"ci/010.yml":        "from-010:\n  script: make\n",
				"ci/true.yml":       "from-true:\n  script: make\n",
				"ci/a b.yml":        "from-a-b:\n  script: make\n",
				"ci/1.50.yml":       "from-1.50:\n  script: make\n",
				"ci/nUll.yml":       "from-nUll:\n  script: make\n",
				"ci/2024-01-01.yml": "from-2024-01-01:\n  script: make\n",
				"ci/1.10.yml":       "from-1.10:\n  script: make\n",
				"ci/false.yml":      "from-false:\n  script: make\n",
				"vars.yml":          tt.file,
			})
			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: true, VarFiles: []string{"vars.yml"},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if got := jobNames(res); !slices.Equal(got, []string{tt.want}) {
				t.Errorf("jobs = %v, want [%s]", got, tt.want)
			}
		})
	}
}

type varFileFinding struct {
	Code string
	Pos  errs.Position
}

func TestLintReportsABrokenVarFileEagerly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		path  string
		file  string
		want  []varFileFinding
		msgIs string
	}{
		{name: "a dotenv line without equals", path: "vars.env", file: "A=1\nBROKEN\n",
			want: []varFileFinding{{"cfg.file", errs.At("vars.env", 2, 1)}}},
		{name: "a dotenv bad name", path: "vars.env", file: "A=1\n\n  9A=x\n",
			want: []varFileFinding{{"cfg.varname", errs.At("vars.env", 3, 3)}}},
		{name: "a file without an extension is dotenv", path: "vars", file: "A: 1\n",
			want: []varFileFinding{{"cfg.file", errs.At("vars", 1, 1)}}},
		{name: "YAML whose root is a sequence", path: "vars.yml", file: "- A\n",
			want: []varFileFinding{{"cfg.file", errs.At("vars.yml", 1, 1)}}, msgIs: "must be a mapping"},
		{name: "YAML whose root is a scalar", path: "vars.yaml", file: "A\n",
			want: []varFileFinding{{"cfg.file", errs.At("vars.yaml", 1, 1)}}, msgIs: "must be a mapping"},
		{name: "YAML value that is a sequence", path: "vars.yml", file: "A: 1\nB:\n  - x\n",
			want: []varFileFinding{{"cfg.file", errs.At("vars.yml", 3, 3)}}, msgIs: "variable B"},
		{name: "YAML value that is a mapping", path: "vars.yml", file: "B: {x: 1}\n",
			want: []varFileFinding{{"cfg.file", errs.At("vars.yml", 1, 4)}}, msgIs: "variable B"},
		{name: "YAML bad name", path: "vars.yml", file: "A: 1\n1B: x\n",
			want: []varFileFinding{{"cfg.varname", errs.At("vars.yml", 2, 1)}}, msgIs: `"1B"`},
		{name: "YAML null key is the name ~", path: "vars.yml", file: "~: x\n",
			want: []varFileFinding{{"cfg.varname", errs.At("vars.yml", 1, 1)}}, msgIs: `invalid variable name "~"`},
		{name: "every bad YAML entry at once", path: "vars.yml", file: "1A: x\nB: [x]\nC-D: y\n",
			want: []varFileFinding{
				{"cfg.varname", errs.At("vars.yml", 1, 1)},
				{"cfg.file", errs.At("vars.yml", 2, 4)},
				{"cfg.varname", errs.At("vars.yml", 3, 1)},
			}},
		{name: "the extension is read case-insensitively", path: "vars.YML", file: "- A\n",
			want: []varFileFinding{{"cfg.file", errs.At("vars.YML", 1, 1)}}, msgIs: "must be a mapping"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": "job:\n  script: make\n"}
			if tt.file != "" {
				files[tt.path] = tt.file
			}
			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: writeRepo(t, files), NoGit: true, VarFiles: []string{tt.path},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v; a broken --var-file is a diagnostic", err)
			}
			var got []varFileFinding
			for _, e := range res.Diags.Errs {
				got = append(got, varFileFinding{e.Code, e.Pos})
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Fatalf("diagnostics (-want +got):\n%s\nfull list: %v", diff, res.Diags.Error())
			}
			if tt.msgIs != "" && !strings.Contains(res.Diags.Errs[0].Msg, tt.msgIs) {
				t.Errorf("message = %q, want it to mention %q", res.Diags.Errs[0].Msg, tt.msgIs)
			}
		})
	}
}

func TestLintReportsVarFileYAMLSyntaxAsCfgYAML(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "job:\n  script: make\n",
		"vars.yml":       "A: [x\n",
	})
	res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, VarFiles: []string{"vars.yml"}},
		emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if got := codesOf(res.Diags); !slices.Equal(got, []string{"cfg.yaml"}) {
		t.Fatalf("codes = %v, want [cfg.yaml]; full list: %v", got, res.Diags.Error())
	}
	if f := res.Diags.Errs[0].Pos.File; f != "vars.yml" {
		t.Errorf("the diagnostic is in %q, want vars.yml", f)
	}
}

func TestLintAcceptsAnEmptyVarFile(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"empty.yml", "comments.yml", "empty.env", "comments.env"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := ""
			if strings.HasPrefix(name, "comments") {
				src = "# nothing here\n\n"
			}
			root := writeRepo(t, map[string]string{".gitlab-ci.yml": "job:\n  script: make\n", name: src})
			res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, VarFiles: []string{name}},
				emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if res.Failed() {
				t.Errorf("diagnostics = %v, want none", res.Diags.Error())
			}
		})
	}
}

func TestLintReportsEveryVarFileInOrder(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - local: /ci/$T.yml\n",
		"ci/x.yml":       "from-x:\n  script: make\n",
		"good.env":       "T=x\n",
		"bad.yml":        "- x\n",
	})
	res, err := app.Lint(context.Background(), app.LintOptions{
		File: ".gitlab-ci.yml", Root: root, NoGit: true,
		VarFiles: []string{"../outside.env", "good.env", "bad.yml"},
	}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	var files []string
	for _, e := range res.Diags.Errs {
		files = append(files, e.Code+"@"+e.Pos.File)
	}
	if want := []string{"cfg.file@../outside.env", "cfg.file@bad.yml"}; !slices.Equal(files, want) {
		t.Errorf("diagnostics = %v, want %v; full list: %v", files, want, res.Diags.Error())
	}
	if _, ok := res.Pipeline.Jobs["from-x"]; !ok {
		t.Errorf("jobs = %v, want from-x: good.env still defines T", jobNames(res))
	}
}

func TestLintReturnsAnErrorForAVarFileThatCannotBeRead(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "job:\n  script: make\n",
		"adir/inner.env": "A=1\n",
	})
	for _, path := range []string{"missing.env", "adir"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			_, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: true, VarFiles: []string{path},
			}, emitter(&recorder{}))
			if err == nil {
				t.Fatal("Lint returned no error: an unreadable --var-file is an environment error, code 3")
			}
			if !strings.Contains(err.Error(), "no such file") {
				t.Errorf("error = %q, want it to say no such file", err)
			}
			for _, osText := range []string{"Incorrect function", "is a directory"} {
				if strings.Contains(err.Error(), osText) {
					t.Errorf("error = %q, carries the operating system text %q", err, osText)
				}
			}
		})
	}
}

func TestLintReportsVarFileDiagnosticsWhereInputFileOnesStand(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - local: /missing.yml\njob:\n  script: make\n",
		"bad.yml":        "- x\n",
	})
	rec := &recorder{}
	res, err := app.Lint(context.Background(), app.LintOptions{
		File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion,
		InputFiles: []string{inputOutsideRepo},
		VarFiles:   []string{"bad.yml"},
	}, emitter(rec))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	var got []string
	for _, e := range res.Diags.Errs {
		got = append(got, e.Code+"@"+e.Pos.File)
	}
	want := []string{"cfg.file@" + inputOutsideRepo, "cfg.file@bad.yml", "inc.local@.gitlab-ci.yml"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("diagnostics (-want +got):\n%s\nfull list: %v", diff, res.Diags.Error())
	}
	if diff := cmp.Diff(codesOf(res.Diags), errorEventCodes(t, rec)); diff != "" {
		t.Errorf("error events of the stream (-LintResult.Diags +stream):\n%s", diff)
	}
}

func TestLintRefusesAVarFileOutsideTheRepository(t *testing.T) {
	t.Parallel()

	outside := testfs.TempDir(t)
	outsideFile := filepath.Join(outside, "outside.env")
	if err := os.WriteFile(outsideFile, []byte("T=x\n"), 0o600); err != nil {
		t.Fatalf("write %s: %v", outsideFile, err)
	}

	tests := []struct {
		name    string
		path    func(root string) string
		symlink bool
	}{
		{name: "dot-dot", path: func(string) string { return "../outside.env" }},
		{name: "dot-dot with backslashes", path: func(string) string { return `..\outside.env` }},
		{name: "dot-dot after a directory", path: func(string) string { return "sub/../../outside.env" }},
		{name: "absolute path of the host", path: func(string) string { return outsideFile }},
		{name: "symlink inside the root pointing outside", path: func(string) string { return "link.env" }, symlink: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			parent := testfs.TempDir(t)
			root := filepath.Join(parent, "repo")
			if err := os.WriteFile(filepath.Join(parent, "outside.env"), []byte("T=x\n"), 0o600); err != nil {
				t.Fatalf("write the outside file: %v", err)
			}
			files := map[string]string{
				".gitlab-ci.yml": "include:\n  - local: /ci/a$T.yml\n",
				"ci/ax.yml":      "from-x:\n  script: make\n",
				"ci/a.yml":       "from-nothing:\n  script: make\n",
				"sub/keep":       "",
			}
			for rel, src := range files {
				path := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
					t.Fatalf("write %s: %v", rel, err)
				}
			}
			if tt.symlink {
				if err := os.Symlink(outsideFile, filepath.Join(root, "link.env")); err != nil {
					t.Skipf("os.Symlink: %v; creating symlinks needs Developer Mode on Windows - this row is obligatory on the Linux job of CI", err)
				}
			}
			path := tt.path(root)

			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: true, VarFiles: []string{path},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if got := codesOf(res.Diags); !slices.Equal(got, []string{"cfg.file"}) {
				t.Fatalf("codes = %v, want [cfg.file]; full list: %v", got, res.Diags.Error())
			}
			if f := res.Diags.Errs[0].Pos.File; f != path {
				t.Errorf("the diagnostic is at %q, want the path as given, %q", f, path)
			}
			if _, ok := res.Pipeline.Jobs["from-x"]; ok {
				t.Errorf("jobs = %v: the file outside the root was read", jobNames(res))
			}
		})
	}
}

func TestLintStrictVars(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		strict bool
		vars   []vars.Var
		codes  []string
		job    string
	}{
		{name: "without the flag the unknown name is empty", job: "from-nothing"},
		{name: "with the flag the unknown name is var.undefined", strict: true, codes: []string{"var.undefined"}},
		{name: "a defined name satisfies the flag", strict: true, vars: []vars.Var{flagVar("NOPE", "x")}, job: "from-x"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml": "include:\n  - local: /ci/a$NOPE.yml\n",
				"ci/a.yml":       "from-nothing:\n  script: make\n",
				"ci/ax.yml":      "from-x:\n  script: make\n",
			})
			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: true, StrictVars: tt.strict, Vars: tt.vars,
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if diff := cmp.Diff(tt.codes, codesOf(res.Diags)); diff != "" {
				t.Errorf("codes (-want +got):\n%s\nfull list: %v", diff, res.Diags.Error())
			}
			if tt.job != "" {
				if _, ok := res.Pipeline.Jobs[tt.job]; !ok {
					t.Errorf("jobs = %v, want %s", jobNames(res), tt.job)
				}
			}
		})
	}
}
