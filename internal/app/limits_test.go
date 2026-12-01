package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/errs"
)

var twoIncludes = map[string]string{
	".gitlab-ci.yml": "include:\n  - local: a.yml\n  - local: b.yml\n",
	"a.yml":          "a:\n  script: echo a\n",
	"b.yml":          "b:\n  script: echo b\n",
}

func lintRepoWithConfig(t *testing.T, configYml string) (app.LintResult, error) {
	t.Helper()

	files := make(map[string]string, len(twoIncludes)+1)
	for name, src := range twoIncludes {
		files[name] = src
	}
	if configYml != "" {
		files[".glci/config.yml"] = configYml
	}
	root := writeRepo(t, files)

	return app.Lint(context.Background(), app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default"},
		GitLabVersion: pinnedVersion,
		NoGit:         true,
	}, emitter(&recorder{}))
}

func includeLimitRefusals(l errs.List) []errs.Error {
	var out []errs.Error
	for _, e := range l.Errs {
		if e.Code == "inc.limits" {
			out = append(out, e)
		}
	}

	return out
}

func TestConfigLimitsReachTheIncludeBudget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		configYml string
		hint      string
	}{
		{name: "no config.yml keeps the default", configYml: ""},
		{name: "no limits section keeps the default", configYml: "version: 1\ngitlab:\n  version: \"18.0\"\n"},
		{name: "another limit stated keeps the default", configYml: "version: 1\ngitlab:\n  limits:\n    ci_needs_size_limit: 5\n"},
		{name: "zero is not stated", configYml: "version: 1\ngitlab:\n  limits:\n    ci_max_includes: 0\n"},
		{
			name:      "a stated limit is the budget",
			configYml: "version: 1\ngitlab:\n  limits:\n    ci_max_includes: 1\n",
			hint:      "GitLab refuses the pipeline: Maximum of 1 nested includes are allowed!",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := lintRepoWithConfig(t, tc.configYml)
			if err != nil {
				t.Fatalf("Lint: %v\n%s", err, res.Diags.Error())
			}
			for _, w := range res.Warnings.Errs {
				if w.Code == "cfg.limits" {
					t.Errorf("warning %q: past ci_max_includes is a blocking inc.limits, not a cfg.limits warning", w.Msg)
				}
			}

			refusals := includeLimitRefusals(res.Diags)
			if tc.hint == "" {
				if res.Failed() {
					t.Fatalf("diagnostics = %s, want none: the default of 150 is far above two includes", res.Diags.Error())
				}
				if jobs := len(res.Pipeline.Jobs); jobs != 2 {
					t.Errorf("jobs = %d, want 2: both included files are attached", jobs)
				}

				return
			}
			if len(refusals) != 1 || res.Diags.Len() != 1 {
				t.Fatalf("diagnostics = %s, want exactly one inc.limits", res.Diags.Error())
			}
			if refusals[0].Hint != tc.hint {
				t.Errorf("hint = %q\nwant   %q: the budget is the one config.yml stated", refusals[0].Hint, tc.hint)
			}
			if res.Pipeline != nil {
				t.Errorf("pipeline holds %d jobs, want none: a refused include leaves no pipeline, as GitLab leaves no merged_yaml", len(res.Pipeline.Jobs))
			}
		})
	}
}

func TestABrokenConfigLimitStopsTheRun(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		configYml string
	}{
		{name: "negative", configYml: "version: 1\ngitlab:\n  limits:\n    ci_max_includes: -1\n"},
		{name: "not a number", configYml: "version: 1\ngitlab:\n  limits:\n    ci_max_includes: many\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := lintRepoWithConfig(t, tc.configYml)
			if err == nil {
				t.Fatal("Lint returned no error; an unusable config.yml is an environment error, exit code 3")
			}
			var list errs.List
			if !errors.As(err, &list) || list.IsEmpty() {
				t.Errorf("error = %T %v, want the diagnostics of the load", err, err)
			}
			if res.Reached != "" {
				t.Errorf("Reached = %q, want no phase: the load comes before phase 1", res.Reached)
			}
			if res.Diags.IsEmpty() {
				t.Fatal("no diagnostic in the result; the counters of pipeline_finished would say errors 0")
			}
			for _, d := range res.Diags.Errs {
				if d.Code != "" {
					t.Errorf("diagnostic %q carries code %q, want none (ADR-0072)", d.Msg, d.Code)
				}
				if d.Pos.File != ".glci/config.yml" {
					t.Errorf("diagnostic %q points at %q, want .glci/config.yml", d.Msg, d.Pos.File)
				}
			}
		})
	}
}
