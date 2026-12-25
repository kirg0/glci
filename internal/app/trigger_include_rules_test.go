package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
)

const arrayOfHashes = "jobs:child:trigger:include:include rules should be an array of hashes"

const childPrefix = "jobs:child:trigger:include: "

func TestTriggerIncludeRulesAreReadLikeIncludeRules(t *testing.T) {
	t.Parallel()

	tokens := make([]string, 0, 34)
	for i := range 34 {
		tokens = append(tokens, `$A == "`+string(rune('a'+i%26))+`"`)
	}
	tests := []struct {
		name  string
		rules string
		has   string
		own   bool
	}{
		{name: "a scalar", rules: "x", has: arrayOfHashes, own: true},
		{name: "a mapping", rules: "{if: $A}", has: arrayOfHashes, own: true},
		{name: "an empty list", rules: "[]", has: "jobs:child:trigger:include:include:rules config can't be blank"},
		{name: "a list of an empty rule", rules: "[{}]", has: "jobs:child:trigger:include:include:rules:rule config can't be blank"},
		{name: "a list of a scalar", rules: "[x]", has: arrayOfHashes, own: true},
		{name: "an unknown key", rules: "[{foo: 1}]"},
		{name: "when alone", rules: "[{when: on_success}]"},
		{name: "a bad if", rules: `[{if: "$A =="}]`, has: "jobs:child:trigger:include:include:rules:rule if invalid expression syntax"},
		{name: "exists with an unknown key", rules: "[{exists: {foo: 1}}]"},
		{name: "exists with a ref and no project", rules: "[{exists: {paths: [a], ref: x}}]"},
		{name: "an if of 100 tokens", rules: `[{if: '` + strings.Join(tokens, " || ") + `'}]`, has: "jobs:child:trigger:include:include:rules:rule if invalid expression syntax"},
	}

	lint := func(t *testing.T, files map[string]string) app.LintResult {
		t.Helper()

		root := writeRepo(t, files)
		res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
		if err != nil {
			t.Fatalf("Lint returned an environment error: %v", err)
		}

		return res
	}
	const child = "inner:\n  script: [make]\n"

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			viaInclude := lint(t, map[string]string{
				".gitlab-ci.yml": "include:\n  - local: child.yml\n    rules: " + tc.rules + "\n  - local: plain.yml\njob:\n  script: [make]\n",
				"child.yml":      child,
				"plain.yml":      "plain:\n  script: [make]\n",
			})
			viaTrigger := lint(t, map[string]string{
				".gitlab-ci.yml": "child:\n  trigger:\n    include:\n      - local: child.yml\n        rules: " + tc.rules + "\n      - local: plain.yml\n",
				"child.yml":      child,
				"plain.yml":      "plain:\n  script: [make]\n",
			})

			all := append(append([]errs.Error{}, viaTrigger.Diags.Errs...), viaTrigger.Warnings.Errs...)
			for _, d := range all {
				if strings.HasPrefix(d.Msg, childPrefix) {
					t.Errorf("diagnostic %q comes from the child run: the rules are the parent's to read", d.Msg)
				}
			}

			if len(viaInclude.Diags.Errs) == 0 {
				if tc.has != "" {
					t.Errorf("include: says nothing, want a diagnostic like %q", tc.has)
				}
				if len(viaTrigger.Diags.Errs) != 0 {
					t.Errorf("trigger:include diagnostics = %v, include: says none", viaTrigger.Diags.Errs)
				}
				if got, want := len(limitsOf(viaTrigger.Warnings.Errs)), len(limitsOf(viaInclude.Warnings.Errs)); got != want {
					t.Errorf("trigger:include cfg.limits warnings = %d, include: has %d", got, want)
				}

				return
			}
			if len(viaTrigger.Diags.Errs) == 0 {
				t.Fatalf("trigger:include says nothing, include: says %v", viaInclude.Diags.Errs)
			}
			for _, d := range viaTrigger.Diags.Errs {
				if d.Code != "cfg.rules" {
					t.Errorf("trigger:include diagnostic %q has code %q, want cfg.rules", d.Msg, d.Code)
				}
			}
			first := viaTrigger.Diags.Errs[0].Msg
			if tc.has != "" && first != tc.has {
				t.Errorf("first trigger:include diagnostic = %q, want %q", first, tc.has)
			}
			if tc.own {
				return
			}
			want := viaInclude.Diags.Errs[0].Msg
			got := strings.Replace(strings.TrimPrefix(first, "jobs:child:trigger:include:"), ":rules:rule", ":rule", 1)
			if got != want {
				t.Errorf("first trigger:include diagnostic = %q, the include: path says %q", first, want)
			}
		})
	}
}

func limitsOf(list []errs.Error) []errs.Error {
	var out []errs.Error
	for _, d := range list {
		if d.Code == "cfg.limits" {
			out = append(out, d)
		}
	}

	return out
}

func TestTriggerIncludeStillReportsBadRulesOfANestedInclude(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "child:\n  trigger:\n    include: child.yml\n",
		"child.yml":      "include:\n  - local: other.yml\n    rules: x\ninner:\n  script: [make]\n",
		"other.yml":      "deep:\n  script: [make]\n",
	})
	res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint returned an environment error: %v", err)
	}

	if len(res.Diags.Errs) == 0 {
		t.Fatal("no diagnostic: the bad rules of an include inside child.yml were lost")
	}
	for _, d := range res.Diags.Errs {
		if d.Code != "cfg.rules" || !strings.HasPrefix(d.Msg, childPrefix) {
			t.Errorf("diagnostic %q (%s), want cfg.rules from the child run, prefixed %q", d.Msg, d.Code, childPrefix)
		}
	}
}
