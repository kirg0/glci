package config_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/errs"
)

func TestParseFixturesOfTheSecondForm(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/fixtures.yml")
	cfg, _, d := config.ParseConfig(".glci/config.yml", src)
	if !d.Errors.IsEmpty() || !d.Warnings.IsEmpty() {
		t.Fatalf("a well-formed file was reported\n%s\n%s", report("errors", d.Errors), report("warnings", d.Warnings))
	}

	want := []config.Fixture{
		{
			Path:      "fixtures/mr.yml",
			Source:    "merge_request_event",
			Ref:       "feature/x",
			Tag:       new(false),
			Protected: new(true),
			BaseRef:   "origin/main",
			Changes:   []string{"src/a.go", "docs/b.md"},
			Variables: config.FlatVariables{Entries: []config.FlatVariable{
				{Name: "LEADING_ZERO", Value: "010"},
				{Name: "DECIMAL", Value: "1.0"},
				{Name: "EXPONENT", Value: "1e3"},
				{Name: "HEX", Value: "0x1F"},
				{Name: "FLAG", Value: "true"},
				{Name: "DISABLED", Value: "false"},
				{Name: "QUOTED", Value: "010"},
				{Name: "EMPTY", Value: ""},
				{Name: "WORD", Value: "release"},
				{Name: "OFF", Value: "on"},
				{Name: "No", Value: "yes"},
			}},
		},
		{Path: "fixtures/tag.yml", Ref: "v1.2.3", Tag: new(true)},
		{Path: "fixtures/nothing-changed.yml", Source: "push", Changes: []string{}},
		{Path: "fixtures/plain.yml"},
	}
	if diff := cmp.Diff(want, cfg.Template.Fixtures); diff != "" {
		t.Errorf("template.fixtures (-want +got):\n%s", diff)
	}
}

func TestFixtureVariablesKeepBlockScalarText(t *testing.T) {
	t.Parallel()

	src := []byte("version: 1\n" +
		"template:\n" +
		"  fixtures:\n" +
		"    - path: fixtures/a.yml\n" +
		"      variables:\n" +
		"        SCRIPT: |\n" +
		"          make\n" +
		"          make test\n" +
		"        AFTER: x\n")
	cfg, _, d := config.ParseConfig(".glci/config.yml", src)
	if !d.Errors.IsEmpty() {
		t.Fatalf("a well-formed file was reported\n%s", report("errors", d.Errors))
	}
	want := config.FlatVariables{Entries: []config.FlatVariable{
		{Name: "SCRIPT", Value: "make\nmake test\n"},
		{Name: "AFTER", Value: "x"},
	}}
	if diff := cmp.Diff(want, cfg.Template.Fixtures[0].Variables); diff != "" {
		t.Errorf("variables (-want +got):\n%s", diff)
	}
}

func TestValidateFixturesReportsEveryMistakeAtOnce(t *testing.T) {
	t.Parallel()

	src := fixture(t, "config/fixtures-bad.yml")
	cfg, _, d := config.ParseConfig(".glci/config.yml", src)

	wants := []struct {
		msg string
		key string
	}{
		{
			msg: "template.fixtures[0].variables.DEPLOY must be a string, a number or a boolean: fixture variables are a flat mapping, without nesting or inheritance",
			key: "DEPLOY:",
		},
		{
			msg: "template.fixtures[0].variables.REGIONS must be a string, a number or a boolean: fixture variables are a flat mapping, without nesting or inheritance",
			key: "REGIONS:",
		},
		{
			msg: "template.fixtures[1].variables must be a flat mapping of variable names to values",
			key: "variables:",
		},
		{
			msg: `a fixture names profile "mr-to-main" and also states tag, which are two ways of saying the same thing`,
			key: "profile:",
		},
		{
			msg: `a fixture names profile "mr-to-main" and also states source, ref, tag, protected, base_ref, changes, variables, which are two ways of saying the same thing`,
			key: "profile:",
		},
	}
	for _, w := range wants {
		e := wantMessage(t, "errors", d.Errors, w.msg)
		if e.Msg != "" {
			pointsAt(t, "the diagnostic "+w.msg, src, e.Pos, w.key)
		}
	}
	if got, want := d.Errors.Len(), len(wants); got != want {
		t.Errorf("%d diagnostics, want %d: one per mistake\n%s", got, want, report("errors", d.Errors))
	}

	if diff := cmp.Diff([]config.FlatVariable{{Name: "GOOD", Value: "yes"}}, cfg.Template.Fixtures[0].Variables.Entries); diff != "" {
		t.Errorf("the scalar entries next to nested ones (-want +got):\n%s", diff)
	}
}

func TestFixtureVariableWrittenTwice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   string
		errs  []string
		warns []string
		at    []int
	}{
		{
			name: "a fixture variable twice is an error",
			src: "version: 1\n" +
				"template:\n" +
				"  fixtures:\n" +
				"    - path: a.yml\n" +
				"    - path: b.yml\n" +
				"      variables:\n" +
				"        A: x\n" +
				"        B: y\n" +
				"        A: z\n",
			errs: []string{"template.fixtures[1].variables.A is written twice: fixture variables are a flat mapping, and each name is set once"},
			at:   []int{7},
		},
		{
			name: "OFF and No are not the same name",
			src: "version: 1\n" +
				"template:\n" +
				"  fixtures:\n" +
				"    - path: a.yml\n" +
				"      variables:\n" +
				"        OFF: on\n" +
				"        No: yes\n",
		},
		{
			name: "variables: itself twice is a duplicate key, not a variable",
			src: "version: 1\n" +
				"template:\n" +
				"  fixtures:\n" +
				"    - path: a.yml\n" +
				"      variables:\n" +
				"        A: x\n" +
				"      variables:\n" +
				"        B: y\n",
			warns: []string{`duplicate key "variables" is dropped`},
			at:    []int{5},
		},
		{
			name: "a duplicate elsewhere in config.yml stays a warning",
			src: "version: 1\n" +
				"checks:\n" +
				"  fail_on: warn\n" +
				"  fail_on: block\n",
			warns: []string{`duplicate key "fail_on" is dropped`},
			at:    []int{3},
		},
		{
			name: "template.inputs twice stays a warning",
			src: "version: 1\n" +
				"template:\n" +
				"  inputs:\n" +
				"    A: x\n" +
				"    A: y\n",
			warns: []string{`duplicate key "A" is dropped`},
			at:    []int{4},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, _, d := config.ParseConfig(".glci/config.yml", []byte(tt.src))
			lines := tt.at
			check := func(label string, list errs.List, want []string) {
				t.Helper()
				if got := list.Len(); got != len(want) {
					t.Errorf("%d %s, want %d\n%s", got, label, len(want), report(label, list))

					return
				}
				for i, w := range want {
					e := list.Errs[i]
					if !strings.Contains(e.Msg, w) {
						t.Errorf("%s[%d] = %q, want it to hold %q", label, i, e.Msg, w)
					}
					if e.Pos.Line != lines[0] {
						t.Errorf("%s[%d] at line %d, want line %d, the first occurrence", label, i, e.Pos.Line, lines[0])
					}
					lines = lines[1:]
				}
			}
			check("errors", d.Errors, tt.errs)
			check("warnings", d.Warnings, tt.warns)
		})
	}
}

func TestKeysHasTellsAZeroValueFromNoKey(t *testing.T) {
	t.Parallel()

	_, keys, _ := config.ParseConfig(".glci/config.yml", fixture(t, "config/fixtures-bad.yml"))
	tests := []struct {
		dotted string
		want   bool
	}{
		{"template.fixtures[2].tag", true},
		{"template.fixtures[2].profile", true},
		{"template.fixtures[2].ref", false},
		{"template.fixtures[3].protected", true},
		{"template.fixtures[3].changes", true},
		{"template.fixtures[0].tag", false},
		{"template.fixtures[9].tag", false},
		{"template.nothing", false},
	}
	for _, tt := range tests {
		if got := keys.Has(tt.dotted); got != tt.want {
			t.Errorf("Has(%q) = %v, want %v", tt.dotted, got, tt.want)
		}
	}
}

func TestKeysHasOnAFileThatDidNotParse(t *testing.T) {
	t.Parallel()

	_, keys, d := config.ParseConfig(".glci/config.yml", []byte("version: [1\n"))
	if d.Errors.IsEmpty() {
		t.Fatal("the broken file was not reported: the case does not exercise an unparsed file")
	}
	if keys.Has("version") {
		t.Error(`Has("version") on a file that did not parse = true, want false`)
	}
	if (config.Keys{}).Has("version") {
		t.Error(`Has("version") on the zero Keys = true, want false`)
	}
}
