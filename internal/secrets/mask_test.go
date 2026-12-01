package secrets_test

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/secrets"
	"github.com/kiril/glci/internal/vars"
)

func TestMaskTextMatchesVars(t *testing.T) {
	t.Parallel()

	if secrets.MaskText != vars.MaskText {
		t.Errorf("secrets.MaskText = %q, vars.MaskText = %q", secrets.MaskText, vars.MaskText)
	}
	if secrets.MaskText != "[MASKED]" {
		t.Errorf("secrets.MaskText = %q, want %q", secrets.MaskText, "[MASKED]")
	}
}

func TestMaskPhrases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		values []string
		want   []string
		why    string
	}{
		{"nil input", nil, []string{}, "no values, no phrases"},
		{"empty value", []string{""}, []string{}, "no form of the empty value survives"},
		{"blank values", []string{"", " ", "  ", "\t\n"}, []string{}, "blank after TrimSpace contributes no phrases, not even derived forms"},
		{
			"forms coinciding with the raw value collapse",
			[]string{"abc"},
			[]string{"YWJj", "YmM=", "Yw==", "abc"},
			"quote, json, url and xml forms of a plain word equal the raw value; three base64 shifts remain",
		},
		{
			"base64 shifts need the value to be longer than the shift",
			[]string{"ab"},
			[]string{"YWI=", "Yg==", "ab"},
			"shifts 0 and 1 only; there is no unpadded base64 form",
		},
		{
			"space becomes %20 and plus is not a form",
			[]string{"a b"},
			[]string{"a%20b", "IGI=", "YSBi", "Yg==", "a b"},
			"url form is QueryEscape with + replaced by %20",
		},
		{
			"at and colon are escaped only by the url form",
			[]string{"a@b:c"},
			[]string{"a%40b%3Ac", "QGI6Yw==", "YUBiOmM=", "a@b:c", "Yjpj"},
			"three base64 shifts, url form with %40 and %3A",
		},
		{
			"double quote has quote, json, url and xml forms",
			[]string{`a"b`},
			[]string{`a&#34;b`, `a%22b`, "ImI=", "YSJi", "Yg==", `a\"b`, `a"b`},
			"quote and json forms both give a backslash-escaped quote and collapse",
		},
		{
			"json form escapes html characters, xml form uses entities",
			[]string{"<&"},
			[]string{`\u003c\u0026`, `&lt;&amp;`, `%3C%26`, "Jg==", "PCY=", "<&"},
			"json.Marshal with HTML escaping on",
		},
		{
			"apostrophe is escaped by the xml and url forms only",
			[]string{"a'b"},
			[]string{"a&#39;b", "a%27b", "J2I=", "YSdi", "Yg==", "a'b"},
			"json leaves the apostrophe alone",
		},
		{
			"forms are derived from the untrimmed value, then trimmed",
			[]string{"ab\n"},
			[]string{"ab&#xA;", "ab%0A", "Cg==", "YWIK", "Ygo=", `ab\n`, "ab"},
			"trailing newline survives in base64, url, xml and json forms",
		},
		{
			"leading space is kept by the url form",
			[]string{" ab"},
			[]string{"%20ab", "IGFi", "YWI=", "Yg==", "ab"},
			"raw, json and xml forms trim to ab",
		},
		{
			"percent-encoded newline is decoded before derived forms",
			[]string{"a%0Ab"},
			[]string{"a&#xA;b", "a%0Ab", "CmI=", "YQpi", "Yg==", `a\nb`, "a\nb"},
			"raw keeps the literal %0A; url form of the decoded value equals the raw one",
		},
		{
			"percent-encoded percent is decoded before derived forms",
			[]string{"100%25"},
			[]string{"MTAwJQ==", "100%25", "100%", "MCU=", "MDAl"},
			"raw keeps %25; base64 and others use 100%",
		},
		{
			"values are unioned and deduplicated",
			[]string{"ab", "ab"},
			[]string{"YWI=", "Yg==", "ab"},
			"identical values add nothing",
		},
		{
			"length descending, then lexicographic across values",
			[]string{"ab", "abc"},
			[]string{"YWI=", "YWJj", "Yg==", "YmM=", "Yw==", "abc", "ab"},
			"sort order across values",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := secrets.MaskPhrases(tc.values)
			if len(got) != 0 || len(tc.want) != 0 {
				if diff := cmp.Diff(tc.want, got); diff != "" {
					t.Errorf("MaskPhrases(%q) mismatch (-want +got), why: %s\n%s", tc.values, tc.why, diff)
				}
			}
			if diff := cmp.Diff(got, secrets.MaskPhrases(tc.values)); diff != "" {
				t.Errorf("MaskPhrases(%q) not deterministic:\n%s", tc.values, diff)
			}
		})
	}
}

func TestMaskPhrasesOrderIndependent(t *testing.T) {
	t.Parallel()

	a := secrets.MaskPhrases([]string{"ab", "a b", "abc"})
	b := secrets.MaskPhrases([]string{"abc", "ab", "a b"})
	if diff := cmp.Diff(a, b); diff != "" {
		t.Errorf("permuted input changed the phrase list (-a +b):\n%s", diff)
	}
}

func TestMaskString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		in     string
		values []string
		want   string
		why    string
	}{
		{"no values", "plain text", nil, "plain text", "pass-through"},
		{"blank values only", "plain text", []string{"", " "}, "plain text", "blank is never a phrase"},
		{"derived forms of a blank value are not masked", "x ICA= %20%20 y", []string{"  "}, "x ICA= %20%20 y", "blank value yields no phrases"},
		{"raw value", "token=hunter2 end", []string{"hunter2"}, "token=[MASKED] end", "raw form"},
		{"every occurrence", "hunter2 hunter2-hunter2", []string{"hunter2"}, "[MASKED] [MASKED]-[MASKED]", "one mask per occurrence"},
		{"trimmed value", "x hunter2 y", []string{" hunter2\n"}, "x [MASKED] y", "value is trimmed"},
		{"base64 padded", "auth: YWI= done", []string{"ab"}, "auth: [MASKED] done", "shift 0"},
		{"base64 shifted by one byte", "auth: Yg== done", []string{"ab"}, "auth: [MASKED] done", "shift 1"},
		{"base64 unpadded is not a form", "auth: YWI done", []string{"ab"}, "auth: YWI done", "only padded StdEncoding"},
		{"base64 of longer value", "Basic YWJj", []string{"abc"}, "Basic [MASKED]", "base64 form"},
		{"secret inside base64 at group boundary", "dXNlYWJj", []string{"abc"}, "dXNl[MASKED]", "prefix of 3 bytes, shift 0"},
		{"secret inside base64 one byte into a group", "dXNlcjphYmM=", []string{"abc"}, "dXNlcjph[MASKED]", "user:abc, shift 1"},
		{"secret inside base64 two bytes into a group", "dWFiYw==", []string{"abc"}, "dWFi[MASKED]", "prefix of 1 byte, shift 2"},
		{"plus is not a form", "q=a+b&", []string{"a b"}, "q=a+b&", "url form uses %20"},
		{"space as percent twenty", "/a%20b/", []string{"a b"}, "/[MASKED]/", "url form"},
		{"url form of special chars", "u=a%40b%3Ac", []string{"a@b:c"}, "u=[MASKED]", "QueryEscape of @ and :"},
		{"quote escaped for json", `x=a\"b y`, []string{`a"b`}, "x=[MASKED] y", "backslash-escaped quote"},
		{"quote as xml entity", "<t>a&#34;b</t>", []string{`a"b`}, "<t>[MASKED]</t>", "xml form"},
		{"json html escaping", `{"k":"\u003c\u0026"}`, []string{"<&"}, `{"k":"[MASKED]"}`, "json.Marshal escapes < and &"},
		{"xml entities", "<t>&lt;&amp;</t>", []string{"<&"}, "<t>[MASKED]</t>", "xml form"},
		{"apostrophe as xml entity", "<t>a&#39;b</t>", []string{"a'b"}, "<t>[MASKED]</t>", "xml form"},
		{"literal percent-encoded newline", "a%0Ab", []string{"a%0Ab"}, "[MASKED]", "raw form is kept"},
		{"decoded newline", "a\nb", []string{"a%0Ab"}, "[MASKED]", "forms use the decoded value"},
		{"quoted value of nine bytes is unquoted", "x=abcdefg y", []string{`"abcdefg"`}, "x=[MASKED] y", "length > 8"},
		{"quoted value of eight bytes is not unquoted", "x=abcdef y", []string{`"abcdef"`}, "x=abcdef y", "length 8 is not enough"},
		{"quoted value of eight bytes still masked quoted", `x="abcdef" y`, []string{`"abcdef"`}, "x=[MASKED] y", "raw form"},
		{"long phrase first", "abc b", []string{"b", "abc"}, "[MASKED] [MASKED]", "short phrase is a substring of the long one"},
		{"long phrase first regardless of order", "abc b", []string{"abc", "b"}, "[MASKED] [MASKED]", "input order is irrelevant"},
		{"short phrase filters the result of the long one", "abc|b", []string{"abc", "b"}, "[MASKED]|[MASKED]", "cascade"},
		{"self-overlap takes leftmost", "aaab", []string{"aab"}, "a[MASKED]", "ReplaceAll semantics"},
		{"self-overlap repeated", "ababab", []string{"abab"}, "[MASKED]ab", "ReplaceAll semantics"},
		{"no match", "nothing here", []string{"zzz-secret"}, "nothing here", "untouched"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := secrets.MaskString(tc.in, tc.values)
			if got != tc.want {
				t.Errorf("MaskString(%q, %q) = %q, want %q, why: %s", tc.in, tc.values, got, tc.want, tc.why)
			}
		})
	}
}

func writeChunks(t *testing.T, values []string, chunks []string) string {
	t.Helper()

	var out bytes.Buffer
	w := secrets.NewMaskWriter(&out, values)
	for _, c := range chunks {
		n, err := w.Write([]byte(c))
		if err != nil {
			t.Fatalf("Write(%q): %v", c, err)
		}
		if n != len(c) {
			t.Fatalf("Write(%q) = %d, want %d", c, n, len(c))
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	return out.String()
}

func splitBytes(s string) []string {
	parts := make([]string, 0, len(s))
	for i := range len(s) {
		parts = append(parts, s[i:i+1])
	}

	return parts
}

func TestMaskWriterFixedCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		values []string
		chunks []string
		want   string
		why    string
	}{
		{"split inside value", []string{"hunter2"}, []string{"pw=hun", "ter2!"}, "pw=[MASKED]!", "carry across chunks"},
		{"one byte per write", []string{"hunter2"}, splitBytes("pw=hunter2!"), "pw=[MASKED]!", "carry across 1-byte chunks"},
		{"held tail never matched", []string{"hunter2"}, []string{"pw=hunt"}, "pw=hunt", "flushed on Close"},
		{"held tail then unrelated", []string{"hunter2"}, []string{"pw=hunt", "ing"}, "pw=hunting", "tail released"},
		{"self-overlap aab", []string{"aab"}, splitBytes("aaab"), "a[MASKED]", "leftmost match in overlapping prefix"},
		{"self-overlap abab", []string{"abab"}, splitBytes("ababab"), "[MASKED]ab", "leftmost match in overlapping prefix"},
		{"no phrases", nil, []string{"ab", "c"}, "abc", "pass-through"},
		{"blank phrases", []string{"  "}, []string{"ab", "c"}, "abc", "pass-through"},
		{"empty chunks", []string{"hunter2"}, []string{"", "hun", "", "ter2", ""}, "[MASKED]", "empty writes are harmless"},
		{"base64 split", []string{"ab"}, []string{"x YW", "I= y"}, "x [MASKED] y", "derived form across chunks"},
		{"cascade long first", []string{"b", "abc"}, []string{"a", "bc b"}, "[MASKED] [MASKED]", "cascade across chunks"},
		{"no input", []string{"hunter2"}, nil, "", "empty stream"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := writeChunks(t, tc.values, tc.chunks)
			if got != tc.want {
				t.Errorf("stream(%q, %q) = %q, want %q, why: %s", tc.values, tc.chunks, got, tc.want, tc.why)
			}
			if again := writeChunks(t, tc.values, tc.chunks); again != got {
				t.Errorf("second run differs: %q vs %q", again, got)
			}
		})
	}
}

var propertyCases = []struct {
	values []string
	in     string
}{
	{[]string{"hunter2"}, "a hunter2 b hunter2hunter2 hunt hunter"},
	{[]string{"aab"}, "aaab aab aaaab aa"},
	{[]string{"abab"}, "ababab abab aba"},
	{[]string{"ab", "abc", "b"}, "abc b ab YWI= YWI YWJj bb abcabc"},
	{[]string{"a b", "a@b:c"}, "a b a+b a%20b a@b:c a%40b%3Ac YSBi YUBiOmM= YUBiOmM"},
	{[]string{"secret", "sec"}, "sec secret secsecret se"},
	{[]string{"x"}, "xxxxx"},
	{[]string{"x"}, ""},
	{nil, "anything goes"},
	{[]string{"ab", "ba"}, "abababa bab"},
}

func TestMaskWriterEqualsMaskStringOnAllSplits(t *testing.T) {
	t.Parallel()

	for _, tc := range propertyCases {
		want := secrets.MaskString(tc.in, tc.values)
		n := len(tc.in)
		for i := 0; i <= n; i++ {
			if got := writeChunks(t, tc.values, []string{tc.in[:i], tc.in[i:]}); got != want {
				t.Errorf("values=%q in=%q split at %d: got %q, want %q", tc.values, tc.in, i, got, want)
			}
			for j := i; j <= n; j++ {
				if got := writeChunks(t, tc.values, []string{tc.in[:i], tc.in[i:j], tc.in[j:]}); got != want {
					t.Errorf("values=%q in=%q split at %d,%d: got %q, want %q", tc.values, tc.in, i, j, got, want)
				}
			}
		}
		if got := writeChunks(t, tc.values, splitBytes(tc.in)); got != want {
			t.Errorf("values=%q in=%q bytewise: got %q, want %q", tc.values, tc.in, got, want)
		}
	}
}

func TestMaskWriterEqualsMaskStringOnRandomSplits(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(20260101, 42))
	for _, tc := range propertyCases {
		want := secrets.MaskString(tc.in, tc.values)
		for range 200 {
			var chunks []string
			rest := tc.in
			for rest != "" {
				k := rng.IntN(len(rest)) + 1
				chunks = append(chunks, rest[:k])
				rest = rest[k:]
			}
			if got := writeChunks(t, tc.values, chunks); got != want {
				t.Fatalf("values=%q in=%q chunks=%q: got %q, want %q", tc.values, tc.in, chunks, got, want)
			}
		}
	}
}

func TestMaskWriterLargeStream(t *testing.T) {
	t.Parallel()

	values := []string{"hunter2"}
	in := strings.Repeat("line with hunter2 and filler text\n", 500)
	want := secrets.MaskString(in, values)
	if strings.Contains(want, "hunter2") || !strings.Contains(in, "hunter2") {
		t.Fatalf("fixture sanity: marker must be in the input and absent from the masked output")
	}

	var chunks []string
	for rest := in; rest != ""; {
		k := min(7, len(rest))
		chunks = append(chunks, rest[:k])
		rest = rest[k:]
	}
	if got := writeChunks(t, values, chunks); got != want {
		t.Errorf("large stream differs from MaskString")
	}
}

type closeSpy struct {
	bytes.Buffer
	closed bool
}

func (c *closeSpy) Close() error {
	c.closed = true

	return nil
}

func TestMaskWriterCloseDoesNotCloseUnderlying(t *testing.T) {
	t.Parallel()

	var spy closeSpy
	w := secrets.NewMaskWriter(&spy, []string{"hunter2"})
	if _, err := w.Write([]byte("hunt")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if spy.closed {
		t.Errorf("Close closed the underlying writer")
	}
	if got := spy.String(); got != "hunt" {
		t.Errorf("output = %q, want %q", got, "hunt")
	}
}

var errSink = errors.New("sink failed")

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errSink }

func TestMaskWriterPropagatesWriterError(t *testing.T) {
	t.Parallel()

	w := secrets.NewMaskWriter(failWriter{}, []string{"hunter2"})
	_, werr := w.Write([]byte(strings.Repeat("plain filler text ", 100)))
	cerr := w.Close()
	if !errors.Is(werr, errSink) && !errors.Is(cerr, errSink) {
		t.Errorf("neither Write (%v) nor Close (%v) returned the sink error", werr, cerr)
	}
}
