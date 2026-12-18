package yamlutil_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/kirg0/glci/internal/yamlutil"
)

const inspectProbesDir = "../../testdata/rules/oracle/extra"

func TestRubyInspectUnicodeTablesAreTheOracleOnes(t *testing.T) {
	t.Parallel()

	if unicode.Version != "15.0.0" {
		t.Fatalf("unicode.Version = %q, the instance's Ruby 3.3.10 has Unicode 15.0.0: retake the extra/inspect_string_* probes of testdata/rules/oracle "+
			"on an instance whose Ruby matches this Go toolchain, or hold the toolchain to Unicode 15.0.0, before the tables are trusted", unicode.Version)
	}
}

func TestRubyInspect(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
		why  string
	}{
		{name: "empty", in: "", want: `""`, why: "String#inspect of the empty string"},
		{name: "plain", in: "a b", want: `"a b"`, why: "oracle extra/inspect_string_plain_double_quoted"},
		{name: "quote", in: `a"b`, want: `"a\"b"`, why: "oracle extra/inspect_string_quote_escaped"},
		{name: "backslash", in: `a\b`, want: `"a\\b"`, why: "oracle extra/inspect_string_backslash_escaped"},
		{name: "newline", in: "a\nb", want: `"a\nb"`, why: "oracle extra/inspect_string_newline_escaped"},
		{name: "tab", in: "a\tb", want: `"a\tb"`, why: "oracle extra/inspect_string_tab_escaped"},
		{name: "escape character", in: "a\x1bb", want: `"a\eb"`, why: "oracle extra/inspect_string_escape_char"},
		{name: "carriage return", in: "a\rb", want: `"a\rb"`, why: "decision: a control with a short form in Ruby takes it; no probe"},
		{name: "vertical tab", in: "a\vb", want: `"a\vb"`, why: "decision: a control with a short form in Ruby takes it; no probe"},
		{name: "form feed", in: "a\fb", want: `"a\fb"`, why: "decision: a control with a short form in Ruby takes it; no probe"},
		{name: "backspace", in: "a\bb", want: `"a\bb"`, why: "decision: a control with a short form in Ruby takes it; no probe"},
		{name: "bell", in: "a\ab", want: `"a\ab"`, why: "decision: a control with a short form in Ruby takes it; no probe"},
		{name: "control without a short form", in: "a\x01b", want: `"a\u0001b"`, why: "oracle extra/inspect_string_control_u_form"},
		{name: "delete", in: "a\x7fb", want: `"a\u007Fb"`, why: "oracle extra/inspect_string_del_u_form"},
		{name: "next line", in: "\u0085", want: `"\u0085"`, why: "oracle extra/inspect_string_nel_u_form"},
		{name: "line separator", in: "\u2028", want: `"\u2028"`, why: "oracle extra/inspect_string_line_separator_u_form"},
		{name: "paragraph separator", in: "\u2029", want: `"\u2029"`, why: "oracle extra/inspect_string_paragraph_separator_u_form"},
		{name: "unassigned in the basic plane", in: "\u0378", want: `"\u0378"`, why: "oracle extra/inspect_string_unassigned_u_form"},
		{name: "unassigned outside the basic plane", in: "\U0010ffff", want: `"\u{10FFFF}"`, why: "oracle extra/inspect_string_astral_unassigned_u_form"},
		{name: "no-break space stays", in: "\u00a0", want: "\"\u00a0\"", why: "oracle extra/inspect_string_nbsp_raw"},
		{name: "ideographic space stays", in: "\u3000", want: "\"\u3000\"", why: "oracle extra/inspect_string_ideographic_space_raw"},
		{name: "hair space stays", in: "\u200a", want: "\"\u200a\"", why: "oracle extra/inspect_string_hair_space_raw"},
		{name: "zero width space stays", in: "\u200b", want: "\"\u200b\"", why: "oracle extra/inspect_string_zero_width_raw"},
		{name: "byte order mark stays", in: "\ufeff", want: "\"\ufeff\"", why: "oracle extra/inspect_string_bom_raw"},
		{name: "soft hyphen stays", in: "\u00ad", want: "\"\u00ad\"", why: "oracle extra/inspect_string_soft_hyphen_raw"},
		{name: "combining mark stays", in: "e\u0301", want: "\"e\u0301\"", why: "oracle extra/inspect_string_combining_raw"},
		{name: "private use stays", in: "\ue000", want: "\"\ue000\"", why: "oracle extra/inspect_string_private_use_raw"},
		{name: "latin letter stays", in: "\u00e9", want: "\"\u00e9\"", why: "oracle extra/inspect_string_latin_printable"},
		{name: "cyrillic letter stays", in: "\u0436", want: "\"\u0436\"", why: "oracle extra/inspect_string_cyrillic_printable"},
		{name: "emoji stays", in: "\U0001f600", want: "\"\U0001f600\"", why: "oracle extra/inspect_string_emoji_printable"},
		{name: "hash before a brace", in: "#{x}", want: `"\#{x}"`, why: "oracle extra/inspect_string_hash_brace_escaped"},
		{name: "hash before a dollar", in: "#$x", want: `"\#$x"`, why: "oracle extra/inspect_string_hash_dollar_escaped"},
		{name: "hash before an at sign", in: "#@x", want: `"\#@x"`, why: "oracle extra/inspect_string_hash_at_escaped"},
		{name: "hash before a letter", in: "a#b", want: `"a#b"`, why: "oracle extra/inspect_string_hash_plain"},
		{name: "hash at the end", in: "a#", want: `"a#"`, why: "decision: only # before {, $ or @ is escaped; no probe"},
		{name: "hash before a closing brace", in: "#}", want: `"#}"`, why: "decision: only # before {, $ or @ is escaped; no probe"},
		{name: "invalid byte", in: "a\xffb", want: `"a\xFFb"`, why: "decision: a byte of invalid UTF-8 is \\xXX; no probe"},
		{name: "truncated sequence", in: "a\xc3", want: `"a\xC3"`, why: "decision: a byte of invalid UTF-8 is \\xXX; no probe"},
		{
			name: "hash brace with format and space characters",
			in:   "a#{b}\u200B\u00A0",
			want: "\"a\\#{b}\u200b\u00a0\"",
			why:  "oracle extra/inspect_string_hash_brace_escaped with extra/inspect_string_zero_width_raw and extra/inspect_string_nbsp_raw",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if strings.Contains(tt.why, "no probe") {
				t.Logf("expectation from the decision, not from an answer of the instance: %s", tt.why)
			}
			got := yamlutil.RubyInspect(tt.in)
			if got != tt.want {
				t.Errorf("RubyInspect(%q) = %q, want %q (%s)", tt.in, got, tt.want, tt.why)
			}
			if again := yamlutil.RubyInspect(tt.in); again != got {
				t.Errorf("RubyInspect(%q) twice: %q then %q", tt.in, got, again)
			}
		})
	}
}

type inspectProbeSpec struct {
	Inputs struct {
		A struct {
			Default []string `yaml:"default"`
		} `yaml:"a"`
		Out struct {
			Rules []struct {
				If string `yaml:"if"`
			} `yaml:"rules"`
		} `yaml:"out"`
	} `yaml:"inputs"`
}

type inspectProbeFile struct {
	Spec inspectProbeSpec `yaml:"spec"`
}

func TestRubyInspectAgreesWithTheInstanceOnEveryStringProbe(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(inspectProbesDir)
	if err != nil {
		t.Fatalf("read %s: %v", inspectProbesDir, err)
	}

	checked, disagreements, matching := 0, 0, 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "inspect_string_") {
			continue
		}
		dir := filepath.Join(inspectProbesDir, e.Name())

		input, err := os.ReadFile(filepath.Join(dir, "input.yml"))
		if err != nil {
			t.Fatal(err)
		}
		header, _, found := strings.Cut(string(input), "\n---\n")
		if !found {
			t.Fatalf("%s: input.yml has no spec header", e.Name())
		}
		var file inspectProbeFile
		if _, err := yamlutil.Decode(e.Name(), []byte(header), &file); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		spec := file.Spec.Inputs
		if len(spec.A.Default) != 1 || len(spec.Out.Rules) == 0 {
			t.Fatalf("%s: the probe holds %d strings and %d rules, want one string and a rule", e.Name(), len(spec.A.Default), len(spec.Out.Rules))
		}
		_, quoted, ok := strings.Cut(spec.Out.Rules[0].If, "=~ /")
		if !ok || !strings.HasSuffix(quoted, "/") {
			t.Fatalf("%s: the rule %q is not a match against a literal pattern", e.Name(), spec.Out.Rules[0].If)
		}
		pattern, err := regexp.Compile(strings.TrimSuffix(quoted, "/"))
		if err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}

		var answer struct {
			Response struct {
				Jobs []struct {
					Name string `json:"name"`
				} `json:"jobs"`
			} `json:"response"`
		}
		raw, err := os.ReadFile(filepath.Join(dir, "oracle-simulated.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &answer); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		var instanceMatches bool
		var verdicts []string
		for _, j := range answer.Response.Jobs {
			if strings.HasPrefix(j.Name, "probe-") {
				verdicts = append(verdicts, j.Name)
				instanceMatches = j.Name == "probe-T"
			}
		}
		if len(verdicts) != 1 {
			t.Fatalf("%s: the instance answered with %d probe jobs %q, want one", e.Name(), len(verdicts), verdicts)
		}

		text := "[" + yamlutil.RubyInspect(spec.A.Default[0]) + "]"
		got := pattern.MatchString(text)
		checked++
		if instanceMatches {
			matching++
		}
		if got != instanceMatches {
			disagreements++
			t.Errorf("%s: the instance says its inspect of [%q] matches /%s/: %v; RubyInspect gives %q, which matches: %v",
				e.Name(), spec.A.Default[0], pattern, instanceMatches, text, got)
		}
	}

	if checked == 0 {
		t.Fatalf("no inspect_string_* probe found under %s", inspectProbesDir)
	}
	if matching == 0 || matching == checked {
		t.Errorf("%d of %d probes match on the instance: the sweep needs both outcomes", matching, checked)
	}
	fmt.Printf("rubyinspect: %d oracle strings, %d the instance matched, %d disagreements\n", checked, matching, disagreements)
}
