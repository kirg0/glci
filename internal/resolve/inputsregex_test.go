package resolve_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/resolve"
)

func TestValuesMatchesTheRegexOfAStringInputAgainstRubyToS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pattern string
		value   any
		match   bool
	}{
		{name: "an array against its inspect form", pattern: `^\["a", "b"\]$`, value: []any{"a", "b"}, match: true},
		{name: "an array against a pattern of its first element only", pattern: `^a`, value: []any{"a", "b"}},
		{name: "a mapping against its inspect form", pattern: `"k"=>"v"`, value: map[string]any{"k": "v"}, match: true},
		{name: "a mapping against the whole inspect form", pattern: `^\{"k"=>"v"\}$`, value: map[string]any{"k": "v"}, match: true},
		{name: "a mapping against a pattern of its key only", pattern: `^k`, value: map[string]any{"k": "v"}},
		{name: "an empty mapping", pattern: `^\{\}$`, value: map[string]any{}, match: true},
		{name: "an empty array", pattern: `^\[\]$`, value: []any{}, match: true},
		{
			name: "keys in alphabetical order", pattern: `^\{"a"=>2, "z"=>1\}$`,
			value: map[string]any{"z": int64(1), "a": int64(2)}, match: true,
		},
		{
			name: "a nested mapping", pattern: `^\{"a"=>\{"b"=>\["c"\]\}\}$`,
			value: map[string]any{"a": map[string]any{"b": []any{"c"}}}, match: true,
		},
		{
			name: "a mapping of nil, a number and a boolean", pattern: `^\{"b"=>true, "f"=>1\.5, "i"=>5, "n"=>nil\}$`,
			value: map[string]any{"n": nil, "i": int64(5), "f": float64(1.5), "b": true}, match: true,
		},
		{name: "an array of nil, a boolean and a number", pattern: `^\[nil, true, 5\]$`, value: []any{nil, true, int64(5)}, match: true},
		{name: "a plain string stays literal", pattern: `^value$`, value: "value", match: true},
	}

	refusal := func(pattern string) []string {
		return []string{`gives input "x" a value that does not match its regex "` + pattern + `"`}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "spec:\n  inputs:\n    x:\n      regex: '" + tt.pattern + "'\n"
			_, diags := settle(t, src, carried(resolve.SourceInputFlag, map[string]any{"x": tt.value}))
			if tt.match {
				wantValues(t, diags, nil)

				return
			}
			wantValues(t, diags, refusal(tt.pattern))
		})
	}
}

func TestValuesMatchesTheRegexOfADefaultAgainstRubyToS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "an array default of the declaration",
			src:  "spec:\n  inputs:\n    x:\n      regex: '^\\[\"a\", \"b\"\\]$'\n      default: [a, b]\n",
		},
		{
			name: "an array default of the declaration against a wrong pattern",
			src:  "spec:\n  inputs:\n    x:\n      regex: '^x'\n      default: [a, b]\n",
			want: []string{"`x` input: default value does not match required RegEx pattern"},
		},
		{
			name: "a mapping default of the declaration",
			src:  "spec:\n  inputs:\n    x:\n      regex: '\"k\"=>\"v\"'\n      default: {k: v}\n",
		},
		{
			name: "an array default of a rule",
			src: "spec:\n  inputs:\n    x:\n      regex: '^\\[\"a\", \"b\"\\]$'\n      rules:\n" +
				"        - default: [a, b]\n",
		},
		{
			name: "an array default of a rule against a wrong pattern",
			src:  "spec:\n  inputs:\n    x:\n      regex: '^x'\n      rules:\n        - default: [a, b]\n",
			want: []string{`the default of rule 1 of input "x" does not match its regex "^x"`},
		},
		{
			name: "a mapping default of a rule",
			src: "spec:\n  inputs:\n    x:\n      regex: '\"k\"=>\"v\"'\n      rules:\n" +
				"        - default: {k: v}\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := settle(t, tt.src)
			wantValues(t, diags, tt.want)
		})
	}
}

func TestValuesGatesAValueOfAnyTypeForAStringInputByTarget(t *testing.T) {
	t.Parallel()

	const decl = "spec:\n  inputs:\n    s:\n      regex: '^zzz'\n"
	tests := []struct {
		name    string
		version string
		value   any
		want    []string
	}{
		{
			name: "an array below the border", version: "17.10", value: []any{"a", "b"},
			want: []string{`gives input "s" a value that is not a string`},
		},
		{
			name: "a number below the border", version: "17.10", value: int64(5),
			want: []string{`gives input "s" a value that is not a string`},
		},
		{
			name: "an array at the border", version: "17.11", value: []any{"a", "b"},
			want: []string{`gives input "s" a value that does not match its regex "^zzz"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := settleWith(t, decl, tt.version, resolve.ValuesOptions{
				Sources: []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"s": tt.value})},
			})
			wantValues(t, diags, tt.want)
		})
	}
}

func TestSpecGatesADefaultOfAnyTypeForAStringInputByTarget(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    s:\n      default: 5\n"
	tests := []struct {
		name    string
		version string
		want    []string
	}{
		{name: "below the border", version: "17.10", want: []string{`the default of input "s" is not a string`}},
		{name: "at the border", version: "17.11"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := specOf(t, src, tt.version)
			got := messages(diags)
			if len(got) != len(tt.want) {
				t.Fatalf("reading the header reported %v, want %d diagnostics: %v", got, len(tt.want), tt.want)
			}
			for i, w := range tt.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("diagnostic %d is %q, want it to hold %q", i, got[i], w)
				}
				if code := diags.Errs[i].Code; code != "cfg.spec" {
					t.Errorf("diagnostic %d has code %q, want cfg.spec", i, code)
				}
			}
		})
	}
}
