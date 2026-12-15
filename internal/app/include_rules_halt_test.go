package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
)

func TestBadIncludeRulesAreOneRefusalAndStopTheRunAfterPhase3(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		files   map[string]string
		message string
		lacks   []string
		at      string
		reached int
	}{
		{
			name: "rules against a file that does not exist",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: nope.yml\n    rules:\n      - foo: 1\njob:\n  script: [make]\n",
			},
			message: "include:rule config contains unknown keys: foo",
			at:      "foo: 1",
			reached: 3,
		},
		{
			name: "two entries with bad rules: the first alone",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: a.yml\n    rules:\n      - foo: 1\n  - local: b.yml\n    rules: x\njob:\n  script: [make]\n",
				"a.yml":          "a-job:\n  script: [make]\n",
				"b.yml":          "b-job:\n  script: [make]\n",
			},
			message: "include:rule config contains unknown keys: foo",
			lacks:   []string{"include:rules config should be an array"},
			at:      "foo: 1",
			reached: 3,
		},
		{
			name: "three errors in one rule: the unknown key alone",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: lib.yml\n    rules:\n      - if: '$A =='\n        when: sometimes\n        foo: 1\njob:\n  script: [make]\n",
				"lib.yml":        "lib-job:\n  script: [make]\n",
			},
			message: "include:rule config contains unknown keys: foo",
			lacks:   []string{"invalid expression syntax", "unknown value: sometimes"},
			at:      "foo: 1",
			reached: 3,
		},
		{
			name: "a bad if of a trigger include",
			files: map[string]string{
				".gitlab-ci.yml": "child:\n  trigger:\n    include:\n      - local: child.yml\n        rules:\n          - if: '$A =='\n",
				"child.yml":      "child-job:\n  script: [make]\n",
			},
			message: "jobs:child:trigger:include:include:rules:rule if invalid expression syntax",
			at:      "'$A =='",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, tc.files)
			res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v", err)
			}

			if len(res.Diags.Errs) != 1 {
				t.Fatalf("diagnostics = %v, want exactly one cfg.rules", res.Diags.Errs)
			}
			got := res.Diags.Errs[0]
			if got.Code != "cfg.rules" {
				t.Errorf("code = %q, want cfg.rules", got.Code)
			}
			text := got.Msg + " " + got.Hint
			if !strings.Contains(text, tc.message) {
				t.Errorf("message = %q, hint = %q, want one of them to hold %q", got.Msg, got.Hint, tc.message)
			}
			for _, banned := range tc.lacks {
				if strings.Contains(text, banned) {
					t.Errorf("message = %q, hint = %q, want %q out of both: the first error alone", got.Msg, got.Hint, banned)
				}
			}
			if got.Pos.File != ".gitlab-ci.yml" || !lineHolds(tc.files[".gitlab-ci.yml"], got.Pos.Line, got.Pos.Col, tc.at) {
				t.Errorf("pos = %s, want the line of the fixture there to start with %q", got.Pos, tc.at)
			}
			if tc.reached != 0 {
				if rep := app.ResolveReportOf(res); rep.Reached != tc.reached {
					t.Errorf("Reached = %d, want %d: a refused include rule stops the run after phase 3", rep.Reached, tc.reached)
				}
			}
		})
	}
}

func lineHolds(src string, line, col int, prefix string) bool {
	lines := strings.Split(src, "\n")
	if line < 1 || line > len(lines) || col < 1 || col > len(lines[line-1]) {
		return false
	}

	return strings.HasPrefix(lines[line-1][col-1:], prefix)
}

func TestAFetchOfAnIncludeIsAskedOnlyWhenItsRulesAreRead(t *testing.T) {
	t.Parallel()

	const bad = "include:\n  - local: nope.yml\n    rules:\n      - foo: 1\njob:\n  script: [make]\n"
	const control = "include:\n  - local: nope.yml\n    rules:\n      - when: always\njob:\n  script: [make]\n"

	lint := func(t *testing.T, src string) []errs.Error {
		t.Helper()

		root := writeRepo(t, map[string]string{".gitlab-ci.yml": src})
		res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
		if err != nil {
			t.Fatalf("Lint returned an environment error: %v", err)
		}

		return res.Diags.Errs
	}

	withControl := lint(t, control)
	if len(withControl) != 1 || withControl[0].Code != "inc.local" {
		t.Fatalf("control run diagnostics = %v, want one inc.local: the file is asked for when the rules let it in", withControl)
	}
	refused := lint(t, bad)
	for _, d := range refused {
		if d.Code == "inc.local" {
			t.Errorf("diagnostics = %v, want no inc.local: the file of a refused rule is never asked for", refused)
		}
	}
}
