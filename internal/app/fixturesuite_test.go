package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/events"
)

func TestCanonicalProfileName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		in   app.ProfileInput
		want string
	}{
		{
			name: "nothing stated",
			why:  "ROADMAP M4.3: default is reserved for the run without --source and --ref",
			in:   app.ProfileInput{},
			want: "default",
		},
		{
			name: "source and ref",
			in:   app.ProfileInput{Source: "push", Ref: "main"},
			want: "src=push,ref=main",
		},
		{
			name: "source alone",
			why:  "a stated source is no longer the default run; the empty ref is spelled out",
			in:   app.ProfileInput{Source: "merge_request_event"},
			want: "src=merge_request_event,ref=",
		},
		{
			name: "ref alone",
			why:  "ADR-0256 D6: an empty source is push, internal/vars/predefined.go:663",
			in:   app.ProfileInput{Ref: "main"},
			want: "src=push,ref=main",
		},
		{
			name: "the ref of the profile over the ref of the flag",
			why:  "ADR-0240 D2: a field of the fixture outranks the flag",
			in:   app.ProfileInput{Source: "push", Ref: "main", ProfileRef: "feature"},
			want: "src=push,ref=feature",
		},
		{
			name: "a tag",
			in:   app.ProfileInput{Source: "push", ProfileRef: "v1.2.3", RefTag: true},
			want: "src=push,ref=v1.2.3,tag",
		},
		{
			name: "a protected ref",
			in:   app.ProfileInput{Source: "push", Ref: "main", Protected: true},
			want: "src=push,ref=main,prot",
		},
		{
			name: "a protected tag",
			why:  "tag before prot, whatever the order of the fields",
			in:   app.ProfileInput{Source: "push", Ref: "v1", RefTag: true, Protected: true},
			want: "src=push,ref=v1,tag,prot",
		},
		{
			name: "a tag alone is not the default",
			why:  "ADR-0256 D6: an empty source is push",
			in:   app.ProfileInput{RefTag: true},
			want: "src=push,ref=,tag",
		},
		{
			name: "protected alone is not the default",
			why:  "ADR-0256 D6: an empty source is push",
			in:   app.ProfileInput{Protected: true},
			want: "src=push,ref=,prot",
		},
		{
			name: "base ref, changes and a profile name stay out of the name",
			why:  "ROADMAP M4.3: the name is src=<source>,ref=<ref>[,tag][,prot] and nothing else",
			in:   app.ProfileInput{Profile: "zzz-profile", BaseRef: "main", Changes: []string{"a.go"}, Changed: []string{"b.go"}},
			want: "default",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.in.CanonicalName(); got != tc.want {
				t.Errorf("why: %s\nCanonicalName(%+v) = %q, want %q", tc.why, tc.in, got, tc.want)
			}
		})
	}
}

func maskWord(word string) func(string) string {
	return func(s string) string { return strings.ReplaceAll(s, word, "[MASKED]") }
}

func sectionWith(mask func(string) string, failOn config.FailOn) app.CheckSection {
	return app.CheckSection{CheckResult: app.CheckResult{Mask: mask, FailOn: failOn}}
}

func TestCheckSuiteMasksTheSecretsOfEverySection(t *testing.T) {
	t.Parallel()

	suite := app.CheckSuite{Sections: []app.CheckSection{
		sectionWith(maskWord("zzz-first"), config.FailOnBlock),
		sectionWith(nil, config.FailOnBlock),
		sectionWith(maskWord("zzz-third"), config.FailOnBlock),
	}}
	mask := suite.Mask()
	if mask == nil {
		t.Fatal("Mask() = nil over sections that mask")
	}
	const in = "a zzz-first and a zzz-third, zzz-second stays"
	if got, want := mask(in), "a [MASKED] and a [MASKED], zzz-second stays"; got != want {
		t.Errorf("mask(%q) = %q, want %q: a secret of one fixture is masked in the report of all", in, got, want)
	}
}

func TestCheckSuiteWithoutMasksHasNone(t *testing.T) {
	t.Parallel()

	for name, suite := range map[string]app.CheckSuite{
		"no section":            {},
		"sections without mask": {Sections: []app.CheckSection{sectionWith(nil, config.FailOnWarn)}},
	} {
		if suite.Mask() != nil {
			t.Errorf("%s: Mask() is not nil; nil is what tells the report there is nothing to mask", name)
		}
	}
}

func TestCheckSuiteFailOnIsTheRunsOwn(t *testing.T) {
	t.Parallel()

	const clean = "stages: [build]\nbuild:\n  stage: build\n  script: [make]\n"
	tests := []struct {
		name        string
		why         string
		config      string
		flag        config.FailOn
		template    string
		patterns    []string
		firstFailed bool
		noSection   bool
		want        config.FailOn
	}{
		{
			name:     "neither the configuration nor the flag",
			why:      "SPEC §4.3: block by default",
			patterns: []string{"fx/a.yml"},
			want:     config.FailOnBlock,
		},
		{
			name:     "checks.fail_on of the configuration",
			why:      "SPEC §4.3: the configuration sets the threshold of the run",
			config:   "checks:\n  fail_on: warn\n",
			patterns: []string{"fx/a.yml"},
			want:     config.FailOnWarn,
		},
		{
			name:     "the flag over the configuration",
			why:      "SPEC §4.3: --fail-on outranks checks.fail_on",
			config:   "checks:\n  fail_on: warn\n",
			flag:     config.FailOnBlock,
			patterns: []string{"fx/a.yml"},
			want:     config.FailOnBlock,
		},
		{
			name:        "a first section that stops before its checks",
			why:         "the threshold is the run's: a template that cannot be read reads no checks.fail_on and must not lower it",
			config:      "checks:\n  fail_on: warn\n",
			template:    "zzz-missing.yml",
			patterns:    []string{"fx/a.yml"},
			firstFailed: true,
			want:        config.FailOnWarn,
		},
		{
			name:      "a refused set, no section at all",
			why:       "the threshold is known once the configuration is loaded, sections or not",
			config:    "checks:\n  fail_on: warn\n",
			patterns:  []string{"zzz/*.yml"},
			noSection: true,
			want:      config.FailOnWarn,
		},
		{
			name:      "a configuration that does not load, with the flag",
			why:       "before the configuration the flag alone decides",
			config:    "zzz_unknown: kept\n",
			flag:      config.FailOnWarn,
			patterns:  []string{"fx/a.yml"},
			noSection: true,
			want:      config.FailOnWarn,
		},
		{
			name:      "a configuration that does not load, without the flag",
			why:       "before the configuration the default decides",
			config:    "zzz_unknown: kept\n",
			patterns:  []string{"fx/a.yml"},
			noSection: true,
			want:      config.FailOnBlock,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"fx/a.yml": clean}
			if tc.config != "" {
				files[".glci/config.yml"] = tc.config
			}
			root := writeRepo(t, files)
			opts := app.LintOptions{
				Root: root, NoGit: true, Environ: runtimeEnviron([]string{}), GitLabVersion: pinnedVersion,
				ProfileInput: app.ProfileInput{Source: "push", Ref: "main"},
			}
			if tc.template != "" {
				opts.File = tc.template
				opts.AsTemplate = new(true)
			}
			suite := app.CheckFixtures(context.Background(), opts, app.CheckFlags{FailOn: tc.flag, NonInteractive: true}, tc.patterns, nil, events.NewEmitter(nil, nil))

			if tc.noSection != (len(suite.Sections) == 0) {
				t.Fatalf("why: %s\nthe run holds %d sections; the row expects none: %v", tc.why, len(suite.Sections), tc.noSection)
			}
			if tc.firstFailed && (suite.Sections[0].Err == nil || len(suite.Sections[0].Checks) != 0) {
				t.Fatalf("why: %s\nthe first section ran its checks (err %v); the row needs it stopped before them", tc.why, suite.Sections[0].Err)
			}
			if got := suite.FailOn(); got != tc.want {
				t.Errorf("why: %s\nFailOn() = %q, want %q", tc.why, got, tc.want)
			}
		})
	}
}
