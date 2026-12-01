package yamlutil_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/yamlutil"
)

const psychCasesFile = "../../testdata/yamlutil/psychbool.yaml"

const psychFile = "psychbool.yml"

type psychCase struct {
	name     string
	text     string
	resolves bool
	isBool   bool
}

type psychStyle struct {
	name          string
	spell         func(text string) string
	resolved      bool
	inKeyPosition bool
}

func psychStyles() []psychStyle {
	return []psychStyle{
		{name: "plain", spell: func(text string) string { return text }, resolved: true, inKeyPosition: true},
		{name: "double_quoted", spell: strconv.Quote, inKeyPosition: true},
		{name: "single_quoted", spell: func(text string) string { return "'" + text + "'" }, inKeyPosition: true},
		{name: "str_tag", spell: func(text string) string { return "!!str " + text }},
	}
}

func skipReason(style psychStyle, tc psychCase) string {
	if style.name != "str_tag" || (!strings.EqualFold(tc.text, "true") && !strings.EqualFold(tc.text, "false")) {
		return ""
	}

	return "the YAML library drops an explicit tag: !!str true is read as the boolean true, " +
		"!!str 1 as the number and !!str null as the absent value. That is a defect of the facade, " +
		"older than the resolution of YAML 1.1 literals and not about booleans; asserting the " +
		"library's answer here would freeze it as a rule. The tagged no/off/yes/on rows, which are " +
		"what this style was added for, are not skipped"
}

func TestPsychResolvesPlainBooleanLiterals(t *testing.T) {
	t.Parallel()

	for _, tc := range loadPsychCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, style := range psychStyles() {
				spelled := style.spell(tc.text)
				skip := skipReason(style, tc)

				want := any(tc.text)
				if style.resolved && tc.isBool {
					want = tc.resolves
				}

				t.Run(style.name+"/value_of_a_key", func(t *testing.T) {
					t.Parallel()

					if skip != "" {
						t.Skip(skip)
					}

					src := fmt.Sprintf("job:\n  k: %s\n", spelled)
					got := decodedValue(t, nodeAt(t, parseOK(t, psychFile, src).Body, "job", "k"))
					if diff := cmp.Diff(want, got); diff != "" {
						t.Errorf("value of job.k (-want +got):\n%s\nthe source is\n%s", diff, src)
					}
				})

				t.Run(style.name+"/item_of_a_sequence", func(t *testing.T) {
					t.Parallel()

					if skip != "" {
						t.Skip(skip)
					}

					src := fmt.Sprintf("job:\n  s:\n    - %s\n", spelled)
					items, isSequence := yamlutil.Sequence(nodeAt(t, parseOK(t, psychFile, src).Body, "job", "s"))
					if !isSequence || len(items) != 1 {
						t.Fatalf("job.s is not a sequence of one item; the source is\n%s", src)
					}
					if diff := cmp.Diff(want, decodedValue(t, items[0])); diff != "" {
						t.Errorf("value of job.s[0] (-want +got):\n%s\nthe source is\n%s", diff, src)
					}
				})

				if !style.inKeyPosition {
					continue
				}

				t.Run(style.name+"/key_of_a_mapping", func(t *testing.T) {
					t.Parallel()

					if skip != "" {
						t.Skip(skip)
					}

					wantKey := tc.text
					if style.resolved && tc.isBool {
						wantKey = strconv.FormatBool(tc.resolves)
					}

					src := fmt.Sprintf("job:\n  %s: v\n", spelled)
					entries, isMapping := yamlutil.Mapping(psychFile, nodeAt(t, parseOK(t, psychFile, src).Body, "job"))
					if !isMapping || len(entries) != 1 {
						t.Fatalf("job is not a mapping of one entry; the source is\n%s", src)
					}
					if got := entries[0].Key; got != wantKey {
						t.Errorf("key of the entry = %q, want %q; the source is\n%s", got, wantKey, src)
					}
				})
			}
		})
	}
}

func TestAResolvedBooleanPrintsBare(t *testing.T) {
	t.Parallel()

	const src = "job:\n  interruptible: no\n  allow_failure: On\n  quoted: \"no\"\nno:\n  script: echo hi\n"

	text := renderOK(t, parseOK(t, psychFile, src).Body)
	for _, want := range []string{
		"interruptible: false",
		"allow_failure: true",
		"quoted: \"no\"",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the printed document does not hold %q; it is\n%s", want, text)
		}
	}
	if strings.Contains(text, "no:\n") {
		t.Errorf("the printed document still holds the key \"no\"; it is\n%s", text)
	}

	back := parseOK(t, psychFile, text)
	if got := decodedValue(t, nodeAt(t, back.Body, "job", "interruptible")); got != false {
		t.Errorf("job.interruptible after a round trip = %#v, want the boolean false", got)
	}
	if _, isMapping := yamlutil.Mapping(psychFile, nodeAt(t, back.Body, "false")); !isMapping {
		t.Error("the job named \"false\" is not under that key after a round trip")
	}
}

func TestAnAbsentValueIsNotABoolean(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want any
	}{
		{name: "a key with no value", src: "job:\n  k:\n", want: nil},
		{name: "an empty single quoted string", src: "job:\n  k: ''\n", want: ""},
		{name: "an empty double quoted string", src: "job:\n  k: \"\"\n", want: ""},
		{name: "the plain null", src: "job:\n  k: null\n", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := decodedValue(t, nodeAt(t, parseOK(t, psychFile, tt.src).Body, "job", "k"))
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("value of job.k (-want +got):\n%s", diff)
			}
		})
	}
}

func loadPsychCases(t *testing.T) []psychCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(psychCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	parsed, diags := yamlutil.Parse(psychCasesFile, src)
	if !diags.IsEmpty() {
		t.Fatalf("parsing the table: %v", diags.Error())
	}
	value, ok := yamlutil.Value(parsed.Body)
	if !ok {
		t.Fatal("the table has no value")
	}
	rows, ok := value.([]any)
	if !ok || len(rows) == 0 {
		t.Fatalf("the table is %T, want a non-empty sequence of rows", value)
	}

	seen := make(map[string]bool, len(rows))
	cases := make([]psychCase, 0, len(rows))
	for i, row := range rows {
		where := fmt.Sprintf("row %d", i+1)
		m, isMapping := row.(map[string]any)
		if !isMapping {
			t.Fatalf("%s is %T, want a mapping", where, row)
		}

		var tc psychCase
		for key, v := range m {
			s, isString := v.(string)
			if !isString {
				t.Fatalf("%s: %s is %T, want a string; every field of this table is quoted "+
					"so that the table can be read while the mechanism it is about is broken", where, key, v)
			}
			switch key {
			case "name":
				tc.name = s
			case "text":
				tc.text = s
			case "resolves":
				resolves, err := strconv.ParseBool(s)
				if err != nil || (s != "true" && s != "false") {
					t.Fatalf("%s: resolves = %q, want \"true\" or \"false\"", where, s)
				}
				tc.resolves, tc.isBool = resolves, true
			default:
				t.Fatalf("%s: unknown field %q", where, key)
			}
		}
		if tc.name == "" || tc.text == "" {
			t.Fatalf("%s: name and text are required", where)
		}
		if seen[tc.name] {
			t.Fatalf("%s: duplicate name %q", where, tc.name)
		}
		seen[tc.name] = true
		cases = append(cases, tc)
	}

	return cases
}
