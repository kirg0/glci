package yamlutil_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/yamlutil"
)

func TestDecodeStripsBOMBeforeParsing(t *testing.T) {
	t.Parallel()

	const body = "version: 1\nchecks:\n  fail_on: warn\n"

	var withBOM, withoutBOM doc
	dBOM := decodeOK(t, "config.yml", append(append([]byte{}, utf8BOM...), body...), &withBOM)
	dPlain := decodeOK(t, "config.yml", []byte(body), &withoutBOM)

	if diff := cmp.Diff(withoutBOM, withBOM); diff != "" {
		t.Errorf("a document with a UTF-8 BOM decoded differently from the same document without one (-without +with):\n%s", diff)
	}
	if withBOM.Version != 1 {
		t.Errorf("version = %d, want 1; the BOM was carried into the first key, which is exactly the failure trimBOM exists against", withBOM.Version)
	}
	if got, want := dBOM.Pos("version").String(), dPlain.Pos("version").String(); got != want {
		t.Errorf("Pos(\"version\") = %q with a BOM and %q without one; the mark is removed before parsing, so it must not shift a position either", got, want)
	}
	if got := dBOM.Pos("version").String(); got != "config.yml:1:1" {
		t.Errorf("Pos(\"version\") = %q, want %q", got, "config.yml:1:1")
	}
}

func TestDecodeIsIndifferentToLineEndings(t *testing.T) {
	t.Parallel()

	const body = "version: 1\n" +
		"gitlab:\n" +
		"  url: https://gitlab.example.com\n" +
		"  limits:\n" +
		"    ci_max_includes: 150\n" +
		"checks:\n" +
		"  fail_on: warn\n" +
		"  skip:\n" +
		"    - cfg.crlf\n" +
		"    - cfg.bom\n"

	var fromLF, fromCRLF doc
	dLF := decodeOK(t, "config.yml", []byte(body), &fromLF)
	dCRLF := decodeOK(t, "config.yml", []byte(crlf(body)), &fromCRLF)

	if diff := cmp.Diff(fromLF, fromCRLF); diff != "" {
		t.Errorf("the same document decoded differently from CRLF than from LF (-lf +crlf):\n%s", diff)
	}
	if strings.ContainsAny(fromCRLF.GitLab.URL, "\r\n") {
		t.Errorf("gitlab.url = %q from a CRLF file; the carriage return stayed inside the scalar", fromCRLF.GitLab.URL)
	}

	paths := []string{"version", "gitlab.url", "gitlab.limits.ci_max_includes", "checks.fail_on", "checks.skip[0]", "checks.skip[1]"}
	for _, p := range paths {
		lf, cr := dLF.Pos(p).String(), dCRLF.Pos(p).String()
		if lf == "" {
			t.Fatalf("Pos(%q) is empty for the LF document; the case cannot compare what it did not index", p)
		}
		if lf != cr {
			t.Errorf("Pos(%q) = %q from LF and %q from CRLF; line and column count characters of the text, not bytes of the line ending", p, lf, cr)
		}
	}
}

func TestSyntaxErrorCarriesFileLineAndColumn(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		line int
		col  int
		msg  string
	}{
		{
			name: "unclosed_flow_sequence",
			src:  "version: 1\nchecks: {skip: [a, b\n",
			line: 2, col: 16,
			msg: "sequence end token ']' not found",
		},
		{
			name: "invalid_key",
			src:  "version: 1\nchecks:\n  fail_on: : x\n",
			line: 3, col: 12,
			msg: "found an invalid key for this map",
		},
		{
			name: "value_of_the_wrong_type",
			src:  "version: notanumber\n",
			line: 1, col: 10,
			msg: "version must be an integer",
		},
		{
			name: "nested_value_of_the_wrong_type",
			src:  "gitlab:\n  limits:\n    ci_max_includes: many\n",
			line: 3, col: 22,
			msg: "gitlab.limits.ci_max_includes must be an integer",
		},
		{
			name: "integer_out_of_range",
			src:  "version: 99999999999999999999\n",
			line: 1, col: 10,
			msg: "version is out of range for an integer",
		},
		{
			name: "scalar_where_a_list_was_expected",
			src:  "checks:\n  skip: cfg.bom\n",
			line: 2, col: 9,
			msg: "checks.skip must be a list",
		},
		{
			name: "block_mapping_where_a_list_was_expected",
			src:  "checks:\n  skip:\n    a: 1\n",
			line: 3, col: 6,
			msg: "checks.skip must be a list",
		},
		{
			name: "list_where_a_mapping_was_expected_inside_a_list",
			src:  "items:\n  - [a]\n",
			line: 2, col: 5,
			msg: "items[0] must be a mapping",
		},
		{
			name: "sequence_where_a_mapping_was_expected",
			src:  "- a\n- b\n",
			line: 1, col: 1,
			msg: "sequence was used where mapping is expected",
		},
		{
			name: "scalar_where_a_mapping_was_expected",
			src:  "hello\n",
			line: 1, col: 1,
			msg: "string was used where mapping is expected",
		},
		{
			name: "second_document",
			src:  "version: 1\n---\nversion: 2\n",
			line: 3, col: 8,
			msg: "the file holds more than one YAML document",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var out doc
			_, err := yamlutil.Decode("ci/config.yml", []byte(tc.src), &out)
			syn := syntaxErrorFrom(t, err, "Decode(\"ci/config.yml\", ...)")

			if syn.Pos.File != "ci/config.yml" {
				t.Errorf("Pos.File = %q, want %q; the file name is not part of the library error and is supplied by this package", syn.Pos.File, "ci/config.yml")
			}
			if syn.Pos.Line != tc.line || syn.Pos.Col != tc.col {
				t.Errorf("Pos = %s (line %d, col %d), want line %d and col %d", syn.Pos, syn.Pos.Line, syn.Pos.Col, tc.line, tc.col)
			}
			if !strings.Contains(syn.Msg, tc.msg) {
				t.Errorf("Msg = %q, want it to hold %q", syn.Msg, tc.msg)
			}
			if strings.Contains(syn.Msg, "Go ") {
				t.Errorf("Msg = %q names the Go side of the decoding; the reader wrote a key, not a struct field", syn.Msg)
			}
			if strings.ContainsAny(syn.Msg, "\r\n") {
				t.Errorf("Msg = %q and spans more than one line; the library renders a source snippet that has to be folded away", syn.Msg)
			}
			if got, want := syn.Error(), syn.Pos.String()+": "+syn.Msg; got != want {
				t.Errorf("Error() = %q, want %q", got, want)
			}
		})
	}
}

func TestDecodeReportsEveryUnknownKeyAtOnce(t *testing.T) {
	t.Parallel()

	const src = "version: 1\n" +
		"bogus: 1\n" +
		"checks:\n" +
		"  fail_on: warn\n" +
		"  nope: 2\n" +
		"other: 3\n"

	var out doc
	d := decodeOK(t, "config.yml", []byte(src), &out)

	wantMsgs := []string{`unknown key "bogus"`, `unknown key "nope"`, `unknown key "other"`}
	wantPos := []string{"config.yml:2:1", "config.yml:5:3", "config.yml:6:1"}
	if diff := cmp.Diff(wantMsgs, messagesOf(d.Unknown)); diff != "" {
		t.Errorf("Unknown messages (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantPos, positionsOf(d.Unknown)); diff != "" {
		t.Errorf("Unknown positions (-want +got):\n%s", diff)
	}
	if out.Version != 1 || out.Checks.FailOn != "warn" {
		t.Errorf("decoded %+v, want version 1 and checks.fail_on warn: the known keys survive the removal of the unknown ones", out)
	}
}

func TestDecodeUnknownOrderIsDeterministic(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	b.WriteString("version: 1\n")
	for i := range 10 {
		b.WriteString("unknown_")
		b.WriteByte(byte('a' + i))
		b.WriteString(": 1\n")
	}
	src := []byte(b.String())

	var first []string
	const runs = 20
	for run := range runs {
		var out doc
		d := decodeOK(t, "config.yml", src, &out)
		got := positionsOf(d.Unknown)
		if len(got) != 10 {
			t.Fatalf("run %d reported %d unknown keys, want 10", run, len(got))
		}
		if run == 0 {
			first = got
			for i, p := range got {
				if want := "config.yml:" + strconv.Itoa(i+2) + ":1"; p != want {
					t.Errorf("Unknown[%d].Pos = %q, want %q: the list is ordered by position", i, p, want)
				}
			}

			continue
		}
		if diff := cmp.Diff(first, got); diff != "" {
			t.Fatalf("run %d ordered the unknown keys differently from run 0 (-run0 +run%d):\n%s", run, run, diff)
		}
	}
	t.Logf("unknown-key order: %d runs over a document with 10 unknown keys, identical every time", runs)
}

func TestDecodeStopsAtTheUnknownKeyBound(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	for i := range 1001 {
		b.WriteString("unknown_" + strconv.Itoa(i) + ": 1\n")
	}

	var out doc
	_, err := yamlutil.Decode("config.yml", []byte(b.String()), &out)
	syn := syntaxErrorFrom(t, err, "Decode over 1001 unknown keys")

	if syn.Msg != "too many unknown keys" {
		t.Errorf("Msg = %q, want %q", syn.Msg, "too many unknown keys")
	}
	if syn.Pos.File != "config.yml" {
		t.Errorf("Pos.File = %q, want %q: the diagnostic is about the file even when no single key is to blame", syn.Pos.File, "config.yml")
	}
}

func TestDecodeAcceptsDocumentsThatSayNothing(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, src string }{
		{name: "empty_file", src: ""},
		{name: "comment_only", src: "# nothing here\n"},
		{name: "document_marker_only", src: "---\n"},
		{name: "blank_lines", src: "\n\n\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var out doc
			d := decodeOK(t, "config.yml", []byte(tc.src), &out)

			if diff := cmp.Diff(doc{}, out); diff != "" {
				t.Errorf("a document that says nothing changed the destination (-want +got):\n%s", diff)
			}
			if len(d.Unknown) != 0 || len(d.Dupes) != 0 {
				t.Errorf("Unknown = %v, Dupes = %v, want both empty", d.Unknown, d.Dupes)
			}
			if got := d.Pos("version"); got != (yamlutil.Pos{}) {
				t.Errorf("Pos(\"version\") = %v, want the zero position: the file carries no such key", got)
			}
		})
	}
}

func TestDecodedPosOfNilIsZero(t *testing.T) {
	t.Parallel()

	var d *yamlutil.Decoded
	if got := d.Pos("checks.fail_on"); got != (yamlutil.Pos{}) {
		t.Errorf("(*Decoded)(nil).Pos(...) = %v, want the zero position", got)
	}
}

func TestPosString(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		pos  yamlutil.Pos
		want string
	}{
		{name: "zero", pos: yamlutil.Pos{}, want: ""},
		{name: "file_only", pos: yamlutil.Pos{File: "config.yml"}, want: "config.yml"},
		{name: "file_and_line", pos: yamlutil.Pos{File: "config.yml", Line: 12}, want: "config.yml:12"},
		{name: "full", pos: yamlutil.Pos{File: "config.yml", Line: 12, Col: 3}, want: "config.yml:12:3"},
		{name: "column_without_line", pos: yamlutil.Pos{File: "config.yml", Col: 3}, want: "config.yml"},
		{name: "line_without_file", pos: yamlutil.Pos{Line: 12, Col: 3}, want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.pos.String(); got != tc.want {
				t.Errorf("Pos%+v.String() = %q, want %q", tc.pos, got, tc.want)
			}
		})
	}
}

func TestSyntaxErrorWithoutPositionRendersTheMessageAlone(t *testing.T) {
	t.Parallel()

	err := &yamlutil.SyntaxError{Msg: "something went wrong"}
	if got, want := err.Error(), "something went wrong"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestDecodeKeepsTheTextOfAScalarInAnInlinedStruct(t *testing.T) {
	t.Parallel()

	type inner struct {
		V string `yaml:"v"`
	}
	var out struct {
		Inner inner `yaml:",inline"`
	}
	decodeOK(t, "config.yml", []byte("v: 1.10\n"), &out)

	if out.Inner.V != "1.10" {
		t.Errorf("inlined v = %q, want %q: a string field behind inline keeps the scalar as written", out.Inner.V, "1.10")
	}
}
