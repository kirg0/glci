package config_test

import (
	"bytes"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	docFile  = ".glci/config.yml"
	docToken = "Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs"
	docKey   = "includes[0].headers.X-T"
	docName  = "ZZZ_NAME"

	noValueThere  = docFile + " holds no value to move there"
	notReadsAsOld = "the edited file does not read back as the same configuration"
)

func docRule(headers string) string {
	return "includes:\n  - match: \"https://zzz.example/ci/a.yml\"\n    strategy: \"http\"\n    headers:\n" + headers
}

func readDoc(t *testing.T, src string) config.Document {
	t.Helper()

	d, err := config.ReadDocument(docFile, []byte(src))
	if err != nil {
		t.Fatalf("ReadDocument: %v\n%s", err, src)
	}

	return d
}

func assertNoFragment(t *testing.T, value string, texts ...string) {
	t.Helper()

	all := strings.Join(texts, "\x00")
	for i := 0; i+8 <= len(value); i++ {
		if strings.Contains(all, value[i:i+8]) {
			t.Fatalf("the text holds a fragment of the value: %q", all)
		}
	}
}

// Each row is the fixture and the one span that must change
func TestDocumentMoveHeaderReplacesOnlyTheValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		src    string
		key    string
		old    string
		new    string
		secret string
	}{
		{name: "plain", why: "ADR-0463 D2: a plain scalar is replaced by a quoted reference", src: docRule("      X-T: " + docToken + "\n"), old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "double quoted", why: "ADR-0463 D2", src: docRule("      X-T: \"" + docToken + "\"\n"), old: `"` + docToken + `"`, new: `"@secret:ZZZ_NAME"`},
		{name: "single quoted", why: "ADR-0463 D2", src: docRule("      X-T: '" + docToken + "'\n"), old: `'` + docToken + `'`, new: `"@secret:ZZZ_NAME"`},
		{name: "single quoted with a doubled quote", why: "the span ends at the closing quote, not at the escaped one", src: docRule("      X-T: '" + docToken + "''x'\n"), old: "'" + docToken + "''x'", new: `"@secret:ZZZ_NAME"`, secret: docToken + "'x"},
		{name: "double quoted with escapes", why: "the span ends at the closing quote, not at the escaped one", src: docRule("      X-T: \"" + docToken + `\"\\x"` + "\n"), old: `"` + docToken + `\"\\x"`, new: `"@secret:ZZZ_NAME"`, secret: docToken + `"\x`},
		{name: "trailing comment", why: "ADR-0463 D1: a comment stays", src: docRule("      X-T: " + docToken + "   # keep me\n      Y: z\n"), old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "quoted key", why: "the key is written in quotes", src: docRule("      \"X-T\": " + docToken + "\n"), old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "flow mapping", why: "ADR-0463 D1: flow form", src: docRule("      {A: b, X-T: " + docToken + ", C: d}\n"), old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "flow after non-ascii", why: "the position counts runes, the edit counts bytes", src: docRule("      {A: \"éééé\", X-T: \"" + docToken + "\"}\n"), old: `"` + docToken + `"`, new: `"@secret:ZZZ_NAME"`},
		{name: "CRLF with comment lines", why: "ADR-0463 D1: CRLF stays", src: strings.ReplaceAll("# one\n# two\n"+docRule("      # three\n      X-T: "+docToken+" # c\n")+"# end\n", "\n", "\r\n"), old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "BOM", why: "ADR-0463 D1: BOM stays", src: "\xEF\xBB\xBF" + docRule("      X-T: "+docToken+"\n"), old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "BOM on the line of the value", why: "the BOM takes no column", src: "\xEF\xBB\xBF" + `includes: [{match: "https://zzz.example/ci/a.yml", strategy: http, headers: {X-T: ` + docToken + "}}]\n", old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "no final newline", why: "bytes stay", src: docRule("      X-T: " + docToken), old: docToken, new: `"@secret:ZZZ_NAME"`},
		{name: "Bearer", why: "ADR-0463 D2: the scheme stays", src: docRule("      X-T: Bearer " + docToken + "\n"), old: "Bearer " + docToken, new: `"Bearer @secret:ZZZ_NAME"`, secret: docToken},
		{name: "basic lower case", why: "ADR-0463 D2: case does not matter", src: docRule("      X-T: basic   " + docToken + "\n"), old: "basic   " + docToken, new: `"basic   @secret:ZZZ_NAME"`, secret: docToken},
		{name: "Token", why: "ADR-0463 D2", src: docRule("      X-T: \"Token " + docToken + "\"\n"), old: `"Token ` + docToken + `"`, new: `"Token @secret:ZZZ_NAME"`, secret: docToken},
		{name: "a word that is not a scheme", why: "ADR-0463 D2: only the three words are kept", src: docRule("      X-T: ApiKey " + docToken + "\n"), old: "ApiKey " + docToken, new: `"@secret:ZZZ_NAME"`, secret: "ApiKey " + docToken},
		{name: "scheme glued to the value", why: "without a space the word is part of the value", src: docRule("      X-T: Bearer" + docToken + "\n"), old: "Bearer" + docToken, new: `"@secret:ZZZ_NAME"`, secret: "Bearer" + docToken},
		{name: "scheme alone", why: "nothing follows it, so it is the value", src: docRule("      X-T: Bearer\n"), old: "Bearer", new: `"@secret:ZZZ_NAME"`, secret: "Bearer"},
		{
			name: "mirror", why: "ADR-0463 D1: mirror sends headers",
			src: "includes:\n  - match: \"https://zzz.example/ci/a.yml\"\n    strategy: \"mirror\"\n    url: \"https://zzz.example/m.yml\"\n    headers:\n      X-T: " + docToken + "\n",
			old: docToken, new: `"@secret:ZZZ_NAME"`,
		},
		{
			name: "second include", why: "the key names the include",
			src: docRule("      X-T: zzz-first\n") + "  - match: \"https://zzz.example/ci/b.yml\"\n    strategy: \"http\"\n    headers:\n      X-T: " + docToken + "\n",
			key: "includes[1].headers.X-T", old: docToken, new: `"@secret:ZZZ_NAME"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			key, secret := tc.key, tc.secret
			if key == "" {
				key = docKey
			}
			if secret == "" {
				secret = docToken
			}
			if strings.Count(tc.src, tc.old) != 1 {
				t.Fatalf("fixture: %q occurs %d times", tc.old, strings.Count(tc.src, tc.old))
			}
			d := readDoc(t, tc.src)

			h, ok := d.Header(key)
			if !ok {
				t.Fatalf("why: %s\nHeader(%s) not found", tc.why, key)
			}
			if got := string(h.Secret()); got != secret {
				t.Errorf("why: %s\nSecret() = %q, want %q", tc.why, got, secret)
			}
			next, err := d.MoveHeader(key, docName)
			if err != nil {
				t.Fatalf("why: %s\nMoveHeader: %v", tc.why, err)
			}
			want := strings.Replace(tc.src, tc.old, tc.new, 1)
			if diff := cmp.Diff(want, string(next.Source())); diff != "" {
				t.Errorf("why: %s\nbytes (-want +got):\n%s", tc.why, diff)
			}
			if string(d.Source()) != tc.src {
				t.Errorf("why: MoveHeader leaves the document as it is\nsource = %q", d.Source())
			}
			if _, ok := next.Header(key); ok {
				t.Errorf("why: ADR-0463 D1: a value with @secret: is not offered again")
			}
		})
	}
}

func TestDocumentMoveHeaderRefuses(t *testing.T) {
	t.Parallel()

	const two = "  - match: \"https://zzz.example/ci/b.yml\"\n    strategy: \"http\"\n"

	tests := []struct {
		name string
		why  string
		src  string
		key  string
		want string
	}{
		{name: "anchored mapping used twice", why: "ADR-0463: one edit would change two headers", src: "includes:\n  - match: \"https://zzz.example/ci/a.yml\"\n    strategy: \"http\"\n    headers: &h\n      X-T: " + docToken + "\n" + two + "    headers: *h\n", want: noValueThere + "|" + notReadsAsOld},
		{name: "alias of a mapping", why: "ADR-0463: the value is written elsewhere", src: "includes:\n  - match: \"https://zzz.example/ci/a.yml\"\n    strategy: \"http\"\n    headers: &h\n      X-T: " + docToken + "\n" + two + "    headers: *h\n", key: "includes[1].headers.X-T", want: noValueThere + "|" + notReadsAsOld},
		{name: "anchored scalar", why: "ADR-0463 D1: an anchor is not a plain value", src: docRule("      X-T: &t " + docToken + "\n      Y: *t\n"), want: noValueThere},
		{name: "alias of a scalar", why: "ADR-0463 D1", src: docRule("      Y: &t " + docToken + "\n      X-T: *t\n"), want: noValueThere},
		{name: "merge key", why: "ADR-0463: the header is not written under this include", src: "includes:\n  - match: \"https://zzz.example/ci/a.yml\"\n    strategy: \"http\"\n    headers: &h\n      X-T: " + docToken + "\n" + two + "    headers:\n      <<: *h\n", key: "includes[1].headers.X-T", want: noValueThere + "|" + notReadsAsOld},
		{name: "tag", why: "ADR-0463 D1", src: docRule("      X-T: !!str " + docToken + "\n"), want: noValueThere},
		{name: "literal block", why: "ADR-0463 D1: one line only", src: docRule("      X-T: |\n        " + docToken + "\n"), want: noValueThere},
		{name: "folded block", why: "ADR-0463 D1", src: docRule("      X-T: >-\n        " + docToken + "\n"), want: noValueThere},
		{name: "double quoted over two lines", why: "ADR-0463 D1", src: docRule("      X-T: \"" + docToken + "\n        tail\"\n"), want: noValueThere},
		{name: "single quoted over two lines", why: "ADR-0463 D1", src: docRule("      X-T: '" + docToken + "\n        tail'\n"), want: noValueThere},
		{name: "plain over two lines", why: "ADR-0463 D1", src: docRule("      X-T: " + docToken + "\n        tail\n"), want: noValueThere},
		{name: "explicit key", why: "ADR-0463: the value is not after the key on its line", src: docRule("      ? X-T\n      : " + docToken + "\n"), want: noValueThere},
		{name: "value on the next line", why: "the value is not on the line of its key", src: docRule("      X-T:\n        " + docToken + "\n"), want: noValueThere},
		{name: "reference inside", why: "ADR-0463 D1", src: docRule("      X-T: \"" + docToken + "@secret:ZZZ_A\"\n"), want: noValueThere},
		{name: "newline escape", why: "ADR-0463 D1", src: docRule("      X-T: \"" + docToken + `\n"` + "\n"), want: noValueThere},
		{name: "carriage return escape", why: "ADR-0463 D1", src: docRule("      X-T: \"" + docToken + `\r"` + "\n"), want: noValueThere},
		{name: "NUL escape", why: "ADR-0463 D1", src: docRule("      X-T: \"" + docToken + `\0"` + "\n"), want: noValueThere},
		{name: "no such header", why: "nothing to move", src: docRule("      Y: " + docToken + "\n"), want: noValueThere},
		{name: "no such include", why: "nothing to move", src: docRule("      X-T: " + docToken + "\n"), key: "includes[4].headers.X-T", want: noValueThere},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			key := tc.key
			if key == "" {
				key = docKey
			}
			if !strings.Contains(tc.src, docToken) {
				t.Fatal("fixture lacks its value")
			}
			d, err := config.ReadDocument(docFile, []byte(tc.src))
			if err != nil {
				t.Fatalf("fixture does not load: %v", err)
			}

			next, err := d.MoveHeader(key, docName)

			if err == nil {
				t.Fatalf("why: %s\nMoveHeader wrote:\n%s", tc.why, next.Source())
			}
			matched := false
			for want := range strings.SplitSeq(tc.want, "|") {
				matched = matched || err.Error() == want
			}
			if !matched {
				t.Errorf("why: %s\nerror = %q, want %q", tc.why, err, tc.want)
			}
			assertNoFragment(t, docToken, err.Error())
			if string(d.Source()) != tc.src {
				t.Errorf("why: %s\nthe source changed: %q", tc.why, d.Source())
			}
		})
	}
}

func TestReadDocumentRefusalQuotesNothingOfTheFile(t *testing.T) {
	t.Parallel()

	for _, src := range []string{"includes: " + docToken + "\n", docRule("      X-T: [" + docToken + "\n"), docToken + ": 1\n"} {
		if !strings.Contains(src, docToken) {
			t.Fatal("fixture lacks its value")
		}
		_, err := config.ReadDocument(docFile, []byte(src))
		if err == nil || err.Error() != docFile+" does not load" {
			t.Errorf("why: ADR-0463 D13: fixed text\nReadDocument(%q) = %v", src, err)
		}
	}
}

func TestParseHeaderKey(t *testing.T) {
	t.Parallel()

	type parsed struct {
		Include int
		Name    string
		OK      bool
	}
	tests := []struct {
		key  string
		want parsed
		why  string
	}{
		{"includes[0].headers.X-T", parsed{0, "X-T", true}, "the shape of Fix.Field"},
		{"includes[12].headers.PRIVATE-TOKEN", parsed{12, "PRIVATE-TOKEN", true}, "two digits"},
		{"includes[0].headers.a.b", parsed{0, "a.b", true}, "a dot is an HTTP token character"},
		{"includes[01].headers.X", parsed{}, "one spelling per include"},
		{"includes[+1].headers.X", parsed{}, "one spelling per include"},
		{"includes[-1].headers.X", parsed{}, "negative"},
		{"includes[0].headers.", parsed{}, "no name"},
		{"includes[0].headers.a b", parsed{}, "ADR-0463 D1: HTTP token characters only"},
		{"includes[0].headers.é", parsed{}, "ADR-0463 D1: HTTP token characters only"},
		{"includes[0].token_secret", parsed{}, "not a header"},
		{"includes.remote:zzz", parsed{}, "a strategy field"},
	}
	for _, tc := range tests {
		include, name, ok := config.ParseHeaderKey(tc.key)
		if diff := cmp.Diff(tc.want, parsed{include, name, ok}); diff != "" {
			t.Errorf("why: %s\nParseHeaderKey(%q) (-want +got):\n%s", tc.why, tc.key, diff)
		}
	}
}

// Not a fuzz target: every fuzz target has to be listed in the fuzz task, so the seed is fixed instead
func TestDocumentMoveHeaderKeepsTheExpandedValue(t *testing.T) {
	t.Parallel()

	alphabet := []string{"a", "B", "7", " ", "  ", "'", `"`, `\`, "$", "#", " #", ":", ": ", "{", "}", "[", "]", ",", "&", "*", "!", "|", ">", "%", "`", "é", "\u0436", "@", "secret", "Bearer ", "basic ", "-", "?", "\t"}
	rng := rand.New(rand.NewPCG(463, 7))
	quote := []func(string) string{
		strconv.Quote,
		func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" },
		func(v string) string { return v },
	}
	moved := 0
	for i := range 3000 {
		var b strings.Builder
		if i%3 == 0 {
			b.WriteString([]string{"Bearer ", "Token  ", "BASIC "}[rng.IntN(3)])
		}
		for range 1 + rng.IntN(8) {
			b.WriteString(alphabet[rng.IntN(len(alphabet))])
		}
		src := docRule("      X-T: " + quote[i%len(quote)](b.String()) + "\n")
		d, err := config.ReadDocument(docFile, []byte(src))
		if err != nil {
			continue
		}
		h, ok := d.Header(docKey)
		if !ok {
			continue
		}
		before, _, _ := config.ParseConfig(docFile, []byte(src))
		old := before.Includes[0].Headers["X-T"]
		secret := h.Secret()

		next, err := d.MoveHeader(docKey, docName)
		if err != nil {
			t.Fatalf("why: ADR-0463 D1: a header that is offered moves\nMoveHeader(%q): %v", src, err)
		}
		after, _, diags := config.ParseConfig(docFile, next.Source())
		if !diags.Errors.IsEmpty() {
			t.Fatalf("the edited file does not load: %q: %v", next.Source(), diags.Errors)
		}
		got, err := config.ExpandSecretRefs(after.Includes[0].Headers["X-T"], func(name string) ([]byte, error) {
			if name != docName {
				t.Fatalf("asked for %q, source %q", name, next.Source())
			}

			return secret, nil
		})
		if err != nil || got != old {
			t.Fatalf("why: ADR-0463 D2: the request stays byte for byte\nexpanded = %q, want %q (%v)\nfile: %q", got, old, err, next.Source())
		}
		moved++
	}
	if moved < 500 {
		t.Fatalf("only %d of the generated values were moved: the property was not exercised", moved)
	}
}

func TestRuleWriterOpenAndSaveOfADocument(t *testing.T) {
	t.Parallel()

	src := "# head\r\n" + strings.ReplaceAll(docRule("      X-T: "+docToken+" # c\n"), "\n", "\r\n")

	root := testfs.TempDir(t)
	seen := writeConfig(t, root, src)
	if err := os.Chmod(config.ConfigPath(root), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(config.ConfigPath(root))
	if err != nil {
		t.Fatal(err)
	}
	w := ruleWriter(root)
	doc, err := w.Open(seen)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	next, err := doc.MoveHeader(docKey, docName)
	if err != nil {
		t.Fatalf("MoveHeader: %v", err)
	}
	snap, err := w.Save(seen, next)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	want := strings.Replace(src, docToken, `"@secret:ZZZ_NAME"`, 1)
	if got := readConfig(t, root); got != want {
		t.Errorf("config.yml = %q, want %q", got, want)
	}
	if snap != config.SnapshotOf(true, []byte(want)) {
		t.Errorf("snapshot = %+v", snap)
	}
	after, err := os.Stat(config.ConfigPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode() != before.Mode() {
		t.Errorf("why: scenario 1: the mode of the file is kept\nmode %v, was %v", after.Mode(), before.Mode())
	}

	if _, err := w.Save(seen, doc); err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Errorf("why: ADR-0463 D6: the snapshot is checked again at the write\nSave over a newer file = %v", err)
	}
	stale, err := w.Open(seen)
	if err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Errorf("Open of a changed file = %v", err)
	}
	if !bytes.Equal(stale.Source(), []byte(want)) {
		t.Errorf("why: Open returns the document of a changed file along with the error\nsource = %q", stale.Source())
	}
	if got := readConfig(t, root); got != want {
		t.Errorf("config.yml after the refusals = %q", got)
	}
}
