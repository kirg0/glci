package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/gitlabver"
)

const runJobConfig = "build:\n  run:\n    - name: hello\n      script: echo hello\n"

const gatePrefix = "run: is available since GitLab 17.4, target version is "

type versionRun struct {
	res  app.LintResult
	err  error
	rec  *recorder
	root string
}

func lintWithSources(t *testing.T, flag, configYml string, environ []string) versionRun {
	t.Helper()

	files := map[string]string{".gitlab-ci.yml": runJobConfig}
	if configYml != "" {
		files[".glci/config.yml"] = configYml
	}
	root := writeRepo(t, files)
	rec := &recorder{}
	res, err := app.Lint(context.Background(), app.LintOptions{
		File: ".gitlab-ci.yml", Root: root, NoGit: true,
		GitLabVersion: flag,
		Environ:       environ,
	}, emitter(rec))

	return versionRun{res: res, err: err, rec: rec, root: root}
}

func targetNamed(t *testing.T, l errs.List) string {
	t.Helper()

	for _, e := range l.Errs {
		if v, ok := strings.CutPrefix(e.Msg, gatePrefix); ok {
			return v
		}
	}

	return ""
}

func versionNotes(l errs.List) []errs.Error {
	var out []errs.Error
	for _, e := range l.Errs {
		if e.Code == check.CfgVersion.String() {
			out = append(out, e)
		}
	}

	return out
}

func TestTargetVersionChain(t *testing.T) {
	t.Parallel()

	latest := gitlabver.LatestKnown().String()
	tests := []struct {
		name      string
		flag      string
		configYml string
		environ   []string
		target    string
		note      bool
		noteHas   []string
	}{
		{
			name: "no source at all",
			note: true, noteHas: []string{latest, "the latest version known to glci"},
		},
		{name: "the flag", flag: "16.11", target: "16.11"},
		{name: "gitlab.version of config.yml", configYml: "gitlab:\n  version: \"17.0\"\n", target: "17.0"},
		{
			name: "CI_SERVER_VERSION inside a GitLab job", environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=17.1.2"},
			target: "17.1.2",
		},
		{
			name: "the edition suffix is cut", environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=17.2.1-ee"},
			target: "17.2.1",
		},
		{
			name: "a suffix outside any list is cut by form", environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=17.3.0-rc42+build.7"},
			target: "17.3",
		},
		{name: "the flag cuts the suffix too", flag: "16.11.3-ee", target: "16.11.3"},
		{
			name: "a CI_SERVER_VERSION that is not a version is skipped and named", environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=banana"},
			note: true, noteHas: []string{latest, `skipped CI_SERVER_VERSION "banana"`},
		},
		{
			name: "CI_SERVER_VERSION without GITLAB_CI is not a source", environ: []string{"CI_SERVER_VERSION=16.11"},
			note: true, noteHas: []string{latest},
		},
		{
			name: "CI_SERVER_VERSION under GITLAB_CI=True is not a source", environ: []string{"GITLAB_CI=True", "CI_SERVER_VERSION=16.11"},
			note: true, noteHas: []string{latest},
		},
		{
			name: "CI_SERVER_VERSION under GITLAB_CI=1 is not a source", environ: []string{"GITLAB_CI=1", "CI_SERVER_VERSION=16.11"},
			note: true, noteHas: []string{latest},
		},
		{
			name: "a broken CI_SERVER_VERSION outside a job is not even read", environ: []string{"CI_SERVER_VERSION=banana"},
			note: true, noteHas: []string{latest},
		},
		{
			name: "the flag outranks gitlab.version", flag: "16.11", configYml: "gitlab:\n  version: \"17.0\"\n",
			target: "16.11",
		},
		{
			name: "gitlab.version outranks CI_SERVER_VERSION", configYml: "gitlab:\n  version: \"17.0\"\n",
			environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=16.11"}, target: "17.0",
		},
		{
			name: "a stated target is not undone by a broken CI_SERVER_VERSION", flag: "16.11",
			environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=banana"}, target: "16.11",
		},
		{
			name: "the flag outranks a broken gitlab.version", flag: "16.11", configYml: "gitlab:\n  version: banana\n",
			target: "16.11",
		},
		{
			name: "the latest version, stated", flag: latest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			run := lintWithSources(t, tt.flag, tt.configYml, tt.environ)
			if run.err != nil {
				t.Fatalf("Lint returned an environment error: %v; no case of this table stops the chain", run.err)
			}

			if got := targetNamed(t, run.res.Diags); got != tt.target {
				t.Errorf("target named by the gate = %q, want %q (empty: 17.4 or later)\ndiagnostics: %v", got, tt.target, run.res.Diags.Error())
			}
			if n := versionNotes(run.res.Diags); len(n) != 0 {
				t.Errorf("cfg.version among the diagnostics that invalidate the configuration: %v; it is an Info", n)
			}

			notes := versionNotes(run.res.Warnings)
			if !tt.note {
				if len(notes) != 0 {
					t.Errorf("cfg.version = %v, want none: a source named the version", notes)
				}

				return
			}
			if len(notes) != 1 {
				t.Fatalf("cfg.version said %d times, want exactly once (SPEC §9.9)\nwarnings: %v", len(notes), run.res.Warnings.Error())
			}
			note := notes[0]
			for _, sub := range tt.noteHas {
				if !strings.Contains(note.Msg, sub) {
					t.Errorf("cfg.version reads %q, want it to hold %q", note.Msg, sub)
				}
			}
			if note.Pos != (errs.Position{}) {
				t.Errorf("cfg.version at %+v, want no position: it is about the run, not about a place in a file", note.Pos)
			}
			for _, sub := range []string{"--gitlab-version", "gitlab.version"} {
				if !strings.Contains(note.Hint, sub) {
					t.Errorf("hint = %q, want it to name %s", note.Hint, sub)
				}
			}
			var inStream int
			for _, code := range errorEventCodes(t, run.rec) {
				if code == check.CfgVersion.String() {
					inStream++
				}
			}
			if inStream != 1 {
				t.Errorf("cfg.version events = %d, want 1", inStream)
			}
		})
	}
}

func TestVersionNoteLeadsTheWarnings(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{".gitlab-ci.yml": "build:\n  script: make\n  only: [main]\n"})
	rec := &recorder{}
	res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true}, emitter(rec))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	codes := codesOf(res.Warnings)
	if len(codes) < 2 || codes[0] != check.CfgVersion.String() {
		t.Errorf("warnings = %v, want cfg.version first and the deprecated only: after it", codes)
	}
	if diff := cmp.Diff(codes, errorEventCodes(t, rec)); diff != "" {
		t.Errorf("error events (-warnings +stream):\n%s", diff)
	}
}

func TestAVersionStatedBrokenStopsTheRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		flag      string
		configYml string
		environ   []string
		msgHas    string
		pos       errs.Position
	}{
		{name: "a broken flag", flag: "seventeen", msgHas: `--gitlab-version "seventeen"`},
		{name: "a broken flag over a valid gitlab.version", flag: "17.x", configYml: "gitlab:\n  version: \"17.0\"\n", msgHas: `--gitlab-version "17.x"`},
		{name: "a broken flag inside a job with a valid CI_SERVER_VERSION", flag: "v17", environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=17.1"}, msgHas: `--gitlab-version "v17"`},
		{
			name: "a broken gitlab.version", configYml: "version: 1\ngitlab:\n  version: banana\n",
			msgHas: `gitlab.version "banana"`, pos: errs.At(".glci/config.yml", 3, 3),
		},
		{
			name: "a broken gitlab.version inside a job with a valid CI_SERVER_VERSION", configYml: "gitlab:\n  version: \"17\"\n",
			environ: []string{"GITLAB_CI=true", "CI_SERVER_VERSION=17.1"},
			msgHas:  `gitlab.version "17"`, pos: errs.At(".glci/config.yml", 2, 3),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			run := lintWithSources(t, tt.flag, tt.configYml, tt.environ)
			if run.err == nil {
				t.Fatalf("Lint returned no environment error; a stated version that is not one is exit code 3\ndiagnostics: %v", run.res.Diags.Error())
			}

			if got := len(run.res.Diags.Errs); got != 1 {
				t.Fatalf("diagnostics = %d, want exactly 1: %v", got, run.res.Diags.Error())
			}
			d := run.res.Diags.Errs[0]
			if d.Code != "" {
				t.Errorf("code = %q, want empty (ADR-0072)", d.Code)
			}
			if !strings.Contains(d.Msg, tt.msgHas) {
				t.Errorf("message = %q, want it to hold %q", d.Msg, tt.msgHas)
			}
			if d.Pos != tt.pos {
				t.Errorf("position = %+v, want %+v", d.Pos, tt.pos)
			}
			if n := versionNotes(run.res.Warnings); len(n) != 0 {
				t.Errorf("cfg.version = %v, want none: a run that never reached phase 1 checked nothing against any version", n)
			}
			if run.res.Reached != "" {
				t.Errorf("Reached = %q, want no phase: the run stops before phase 1", run.res.Reached)
			}

			wantTypes := []events.Type{events.TypeRunStarted, events.TypeError}
			if got := run.rec.types(); !sameTypes(got, wantTypes) {
				t.Fatalf("stream = %v, want %v", got, wantTypes)
			}
			data, ok := run.rec.got[1].Data.(events.Error)
			if !ok {
				t.Fatalf("error event carries %T", run.rec.got[1].Data)
			}
			if data.Code != "" {
				t.Errorf("error event code = %q, want empty", data.Code)
			}
			if tt.pos == (errs.Position{}) && data.Pos != nil {
				t.Errorf("error event pos = %+v, want none: a flag has no place in a file", *data.Pos)
			}
			if tt.pos != (errs.Position{}) && (data.Pos == nil || data.Pos.Line != tt.pos.Line || data.Pos.Col != tt.pos.Col) {
				t.Errorf("error event pos = %+v, want %d:%d", data.Pos, tt.pos.Line, tt.pos.Col)
			}
		})
	}
}

func TestCfgVersionCheckOverALintRun(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConfiguration}})

	tests := []struct {
		name    string
		flag    string
		missing bool
		want    string
	}{
		{name: "no target given", want: "fail"},
		{name: "a target given", flag: "17.4", want: "pass"},
		{name: "a broken flag stops before phase 1", flag: "seventeen", want: "skip/not_applicable"},
		{name: "a missing file stops before phase 1", missing: true, want: "skip/not_applicable"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": "build:\n  script: make\n"}
			if tt.missing {
				files = map[string]string{"README.md": "no configuration here\n"}
			}
			root := writeRepo(t, files)
			res, _ := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: tt.flag}, emitter(&recorder{}))

			env := app.NewCheckEnvFor(config.Checks{}, true, app.CheckInputs{Root: root, NoGit: true, Resolve: app.ResolveReportOf(res)})
			outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			var got, detail string
			for _, o := range outcomes {
				if o.Spec.ID != check.CfgVersion {
					continue
				}
				got = o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					got += "/" + o.Result.Reason.String()
				}
				detail = o.Result.Detail
				if o.Spec.Severity != check.SeverityInfo {
					t.Errorf("severity = %v, want Info (SPEC §5.4)", o.Spec.Severity)
				}
			}
			if got != tt.want {
				t.Errorf("cfg.version = %q (%s), want %q", got, detail, tt.want)
			}
		})
	}
}
