package yamlutil_test

import (
	"math/big"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestMergeKeepsTheKeyThatIsNotAString(t *testing.T) {
	t.Parallel()

	type outcome struct {
		kind  yamlutil.KeyKind
		value any
		line  int // of the src document, 0 when the merge records nothing under the key
	}
	number := func(v any) outcome { return outcome{kind: yamlutil.KeyNumber, value: v} }
	text := func(v any) outcome { return outcome{kind: yamlutil.KeyString, value: v} }
	from := func(o outcome, line int) outcome {
		o.line = line

		return o
	}

	tests := []struct {
		why      string
		dst, src string
		key      string
		want     outcome
	}{
		{"int in place, text arrives", ".h:\n  1: a\n", ".h:\n  '1': b\n", "1", number("a")},
		{"text in place, int arrives", ".h:\n  '1': a\n", ".h:\n  1: b\n", "1", from(number("b"), 2)},
		{"bool in place, text arrives", ".h:\n  true: a\n", ".h:\n  'true': b\n", "true", outcome{kind: yamlutil.KeyBool, value: "a"}},
		{"text in place, bool arrives", ".h:\n  'true': a\n", ".h:\n  true: b\n", "true", from(outcome{kind: yamlutil.KeyBool, value: "b"}, 2)},
		{"a mapping under an int is not merged with the text's", ".h:\n  1: {a: x}\n", ".h:\n  '1': {b: y}\n", "1", number(map[string]any{"a": "x"})},
		{"a mapping under an int replaces the text's whole", ".h:\n  '1': {a: x}\n", ".h:\n  1: {b: y}\n", "1", from(number(map[string]any{"b": "y"}), 2)},
		{"control: two texts merge deeply", ".h:\n  '1': {a: x}\n", ".h:\n  '1': {b: y}\n", "1", text(map[string]any{"a": "x", "b": "y"})},
	}
	for _, mode := range []yamlutil.MergeMode{yamlutil.MergeOver, yamlutil.MergeUnder} {
		for _, tt := range tests {
			t.Run(mode.String()+"/"+tt.why, func(t *testing.T) {
				t.Parallel()

				tree, rec := treeOf(t, "dst.yml", tt.dst)
				o := model.Origin{Kind: model.OriginRoot, Position: model.At("src.yml", 9, 9)}
				if err := tree.Merge(nil, nodeOf(t, "src.yml", tt.src), o, mode); err != nil {
					t.Fatalf("%s: Merge = %v", tt.why, err)
				}

				node, ok := tree.At(keys(".h"))
				if !ok {
					t.Fatalf("%s: .h is gone", tt.why)
				}
				entries, ok := yamlutil.Mapping("dst.yml", node)
				if !ok || len(entries) != 1 || entries[0].Key != tt.key {
					t.Fatalf("%s: .h = %v, want the one key %q", tt.why, entries, tt.key)
				}
				got := outcome{kind: entries[0].Kind, value: decodedValue(t, entries[0].Value)}
				if recorded, ok := rec.lookup(".h." + tt.key); ok {
					if recorded.Position.File != "src.yml" {
						t.Errorf("%s: origin is at %v, want the winner's node in src.yml", tt.why, recorded.Position)
					}
					got.line = recorded.Position.Line
				}
				if diff := cmp.Diff(tt.want, got, cmp.AllowUnexported(outcome{})); diff != "" {
					t.Errorf("%s (-want +got):\n%s", tt.why, diff)
				}
			})
		}
	}
}

func TestDuplicateKeyNamesTheKeyThatIsNotAStringAsTheWinner(t *testing.T) {
	t.Parallel()

	tests := []struct {
		why   string
		src   string
		read  func(string, []byte) (*yamlutil.ParseResult, errs.List)
		kind  yamlutil.KeyKind
		value string
		want  []string
	}{
		{"int first", ".h:\n  1: x\n  '1': y\n", yamlutil.Parse, yamlutil.KeyNumber, "x",
			[]string{`cfg.dupes@f.yml:3:3: duplicate key "1" is dropped, the one at f.yml:2:3 wins`}},
		{"int last", ".h:\n  '1': x\n  1: y\n", yamlutil.Parse, yamlutil.KeyNumber, "y",
			[]string{`cfg.dupes@f.yml:2:3: duplicate key "1" is dropped, the one at f.yml:3:3 wins`}},
		{"as written, the last one wins", ".h:\n  1: x\n  '1': y\n", yamlutil.ParseAsWritten, yamlutil.KeyString, "y",
			[]string{`cfg.dupes@f.yml:2:3: duplicate key "1" is dropped, the one at f.yml:3:3 wins`}},
	}
	for _, tt := range tests {
		t.Run(tt.why, func(t *testing.T) {
			t.Parallel()

			r, diags := tt.read("f.yml", []byte(tt.src))
			if !diags.IsEmpty() {
				t.Fatalf("%s: %v", tt.why, diags)
			}
			if diff := cmp.Diff(tt.want, warningsOf(r.Warnings)); diff != "" {
				t.Errorf("%s warnings (-want +got):\n%s", tt.why, diff)
			}
			entries, ok := yamlutil.Mapping("f.yml", nodeAt(t, r.Body, ".h"))
			if !ok || len(entries) != 1 {
				t.Fatalf("%s: .h = %v, want one entry", tt.why, entries)
			}
			if got, _ := yamlutil.Scalar(entries[0].Value); got != tt.value || entries[0].Kind != tt.kind {
				t.Errorf("%s: kept %q under kind %d, want %q under kind %d", tt.why, got, entries[0].Kind, tt.value, tt.kind)
			}
		})
	}
}

func TestAnEmptyTaggedValueLeavesItsNeighbour(t *testing.T) {
	t.Parallel()

	for _, tag := range []string{"!foo", "!!str", "!reference"} {
		var empty any
		if tag == "!!str" {
			empty = ""
		}
		for _, tt := range []struct {
			why, src string
			want     any
		}{
			{"block", "a: TAG\nb: n\n", map[string]any{"a": empty, "b": "n"}},
			{"flow", "{a: TAG, b: n}\n", map[string]any{"a": empty, "b": "n"}},
			{"block item", "a:\n  - TAG\n  - x\nb: n\n", map[string]any{"a": []any{empty, "x"}, "b": "n"}},
			{"flow item", "a: [TAG, x]\nb: n\n", map[string]any{"a": []any{empty, "x"}, "b": "n"}},
		} {
			t.Run(tag+"/"+tt.why, func(t *testing.T) {
				t.Parallel()

				r := parseOK(t, "f.yml", strings.ReplaceAll(tt.src, "TAG", tag))
				if tag != "!reference" {
					if diff := cmp.Diff(tt.want, decodedValue(t, r.Body)); diff != "" {
						t.Errorf("(-want +got):\n%s", diff)
					}

					return
				}
				// !reference survives phase 1: only the neighbours are asserted
				if got, _ := yamlutil.Scalar(nodeAt(t, r.Body, "b")); got != "n" {
					t.Errorf("b = %q, want n", got)
				}
				a := nodeAt(t, r.Body, "a")
				if strings.HasSuffix(tt.why, "item") {
					items, ok := yamlutil.Sequence(a)
					if !ok || len(items) != 2 {
						t.Fatalf("a = %v, want two items", a)
					}
					a = items[0]
				}
				if name, _, ok := yamlutil.Tag(a); !ok || name != "!reference" {
					t.Errorf("a = %v, want it still tagged !reference", a)
				}
			})
		}
	}
}

func TestStackedTagsAndAnchorsNeverPanic(t *testing.T) {
	t.Parallel()

	tests := []struct {
		why, src string
		refused  bool
	}{
		{"two tags", "a: !!str !foo x\n", true},
		{"two core tags", "a: !!str !!int 5\n", true},
		{"two core tags and no value", "a: !!str !!str\n", true},
		{"two tags over a value", "a: !foo !bar x\n", true},
		{"three tags", "a: !a !b !c\nb: 1\n", true},
		{"two tags in flow", "[!a !b !c x]\n", true},
		{"two tags on a document", "!a !b\nk: v\n", true},
		{"two anchors", "a: &x &y z\n", true},
		{"two anchors on an item", "- &a &b x\n", true},
		{"two anchors on a document", "&a &b\nk: v\n", true},
		{"anchor, tag, anchor and no value", "a: &x !foo &y\nb: *x\n", true},
		{"two tags and no value", "a: !foo !bar\nb: 1\n", true},
		{"anchor, tag, anchor", "a: &x !foo &y z\n", true},
		{"tag, anchor, tag", "a: !foo &x !bar z\n", true},
		{"tag, anchor, tag on a key", "&x !foo &y k: v\n", true},
		{"two tags across a comment", "a: !foo # c\n  !bar x\n", true},
		{"two anchors on two lines", "a: &x\n  &y z\n", true},
		{"two tags in flow and no value", "a: [!foo !bar, 1]\n", true},
		{"an anchor of a mapping and one of its first key", "a: &x\n  &y k: v\n", false},
		{"a tag of a mapping and one of its first key", "a: !foo\n  !bar k: v\n", false},
		{"properties of neighbours", "a:\n  - !foo &x\n  - !bar &y z\n", false},
		{"%TAG rebinding !!", "%TAG !! tag:x.org,2000:\n---\na: !!str 1\n", true},
		{"%TAG rebinding !! to ! over an empty tag", "%TAG !! !\n---\na: !!int\n", true},
		{"an empty tag in a third document", "a: 1\n---\nb: 2\n---\nc: !foo\n", false},
		{"a lone core tag as a third document", "a: 1\n---\nb: 2\n---\n!!str\n", false},
		{"a lone !reference as a third document", "a: 1\n---\nb: 2\n---\n!reference\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.why, func(t *testing.T) {
			t.Parallel()

			_, diags := yamlutil.Parse("f.yml", []byte(tt.src))
			if !tt.refused {
				if !diags.IsEmpty() {
					t.Errorf("%s: %v, want it read", tt.why, diags)
				}

				return
			}
			if diags.Len() != 1 || diags.Errs[0].Code != "cfg.yaml" {
				t.Errorf("%s: diagnostics %v, want one cfg.yaml", tt.why, diags)
			}
		})
	}
}

func bignum(t *testing.T, digits string) *big.Int {
	t.Helper()

	v, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		t.Fatalf("%q is not an integer", digits)
	}

	return v
}

func TestIntegerText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		why   string
		value any
		want  string
		ok    bool
	}{
		{"int64", int64(-9223372036854775808), "-9223372036854775808", true},
		{"uint64", uint64(18446744073709551615), "18446744073709551615", true},
		{"int", 7, "7", true},
		{"past uint64", bignum(t, "18446744073709551616"), "18446744073709551616", true},
		{"past int64 downwards", bignum(t, "-9223372036854775809"), "-9223372036854775809", true},
		{"a float", float64(5), "", false},
		{"digits in a string", "5", "", false},
		{"a boolean", true, "", false},
		{"nil", nil, "", false},
	}
	for _, tt := range tests {
		if got, ok := yamlutil.IntegerText(tt.value); got != tt.want || ok != tt.ok {
			t.Errorf("%s: IntegerText(%v) = %q, %v, want %q, %v", tt.why, tt.value, got, ok, tt.want, tt.ok)
		}
	}
}

func TestMeasureDocumentWeighsAnIntegerPast64Bits(t *testing.T) {
	t.Parallel()

	// The mapping and its key weigh 40 each
	tests := []struct {
		why, number string
		want        int64
	}{
		{"the largest uint64 is a Fixnum-sized nothing", "18446744073709551615", 80},
		{"one past it takes a slot", "18446744073709551616", 120},
		{"401 bits take 50 bytes", new(big.Int).Lsh(big.NewInt(1), 400).String(), 130},
		{"the sign does not weigh", "-" + new(big.Int).Lsh(big.NewInt(1), 400).String(), 130},
	}
	for _, tt := range tests {
		size, _ := measured(t, "a: "+tt.number+"\n", false)
		if size.Bytes != tt.want {
			t.Errorf("%s: %d bytes, want %d", tt.why, size.Bytes, tt.want)
		}
	}
}

func TestRenderKeepsKeysAndValuesThatPsychWouldReadOtherwise(t *testing.T) {
	t.Parallel()

	const src = `"1,000": "1,000"
".inf": ".inf"
"5": "5"
":a": ":a"
!!str <<: v
18446744073709551616: 18446744073709551617
!!binary /w==: !!binary /w==
nested:
  - {"5": 5, "<<": [v]}
`
	type pair struct {
		Key   string
		Kind  yamlutil.KeyKind
		Value any
	}
	read := func(file, src string) []pair {
		body, diags := yamlutil.ExpandAnchors(file, parseOK(t, file, src).Body, yamlutil.NewAliasBudget())
		if !diags.IsEmpty() {
			t.Fatalf("ExpandAnchors = %v", diags)
		}
		entries, ok := yamlutil.Mapping(file, body)
		if !ok {
			t.Fatalf("the document is not a mapping:\n%s", src)
		}
		out := make([]pair, 0, len(entries))
		for _, e := range entries {
			out = append(out, pair{e.Key, e.Kind, decodedValue(t, e.Value)})
		}

		return out
	}
	want := []pair{
		{"1,000", yamlutil.KeyString, "1,000"},
		{".inf", yamlutil.KeyString, ".inf"},
		{"5", yamlutil.KeyString, "5"},
		{":a", yamlutil.KeyString, ":a"},
		{"<<", yamlutil.KeyString, "v"},
		{"18446744073709551616", yamlutil.KeyNumber, bignum(t, "18446744073709551617")},
		{"\xff", yamlutil.KeyString, "\xff"},
		{"nested", yamlutil.KeyString, []any{map[string]any{"5": uint64(5), "<<": []any{"v"}}}},
	}
	bigs := cmp.Comparer(func(a, b *big.Int) bool { return a.Cmp(b) == 0 })

	if diff := cmp.Diff(want, read("in.yml", src), bigs); diff != "" {
		t.Fatalf("the fixture does not read as stated (-want +got):\n%s", diff)
	}
	out := renderOK(t, parseAndExpand(t, src))
	// Render decides by the text of a key alone, so a numeric key comes back quoted; GitLab makes it a string too
	want[5].Kind = yamlutil.KeyString
	if diff := cmp.Diff(want, read("out.yml", out), bigs); diff != "" {
		t.Errorf("read back from the printed text (-want +got):\n%s\nthe text is\n%s", diff, out)
	}
}

func parseAndExpand(t *testing.T, src string) yamlutil.Node {
	t.Helper()

	body, diags := yamlutil.ExpandAnchors("in.yml", parseOK(t, "in.yml", src).Body, yamlutil.NewAliasBudget())
	if !diags.IsEmpty() {
		t.Fatalf("ExpandAnchors = %v", diags)
	}

	return body
}

func aliasKeys(scalar, aliases int) string {
	var b strings.Builder
	b.WriteString("a: &s " + strings.Repeat("x", scalar) + "\nb:\n")
	for range aliases {
		b.WriteString("  ? *s\n  : 1\n")
	}

	return b.String()
}

func TestAliasKeysAreRefusedPastTheirBudget(t *testing.T) {
	const scalar = 1 << 20

	tests := []struct {
		aliases int
		want    []string
	}{
		{8, []string{}},
		{9, []string{"cfg.yaml@f.yml:19:5: aliases copy too much text into mapping keys"}},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.aliases), func(t *testing.T) {
			r := parseOK(t, "f.yml", aliasKeys(scalar, tt.aliases))
			if diff := cmp.Diff(tt.want, warningsOf(r.Refused)); diff != "" {
				t.Errorf("refusals (-want +got):\n%s", diff)
			}
		})
	}

	allocated := func(src string) uint64 {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		parseOK(t, "f.yml", src)
		runtime.ReadMemStats(&after)

		return after.TotalAlloc - before.TotalAlloc
	}
	// 2000 copies of a mebibyte would be some 2 GB: refused keys must not carry the scalar further
	few, many := allocated(aliasKeys(scalar, 9)), allocated(aliasKeys(scalar, 2000))
	if many > 3*few {
		t.Errorf("2000 aliases allocate %d bytes against %d for 9, want the refusal to cap the growth", many, few)
	}
}

func TestAnAliasKeyWithASiblingInANestedMappingIsRead(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, body string
		keys       []string
	}{
		{"alias first", "  *s : 1\n  c: 2\n", []string{"x", "c"}},
		{"alias in the middle", "  d: 0\n  *s : 1\n  c: 2\n", []string{"d", "x", "c"}},
		{"alias as value and key", "  *s : *s\n  c: 2\n", []string{"x", "c"}},
		{"alias over a nested mapping", "  *s :\n    k: 1\n  c: 2\n", []string{"x", "c"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res := parseOK(t, "f.yml", "a: &s x\nb:\n"+tt.body)
			root, _ := yamlutil.Mapping("f.yml", res.Body)
			if len(root) != 2 {
				t.Fatalf("%d root entries, want 2", len(root))
			}
			entries, _ := yamlutil.Mapping("f.yml", root[1].Value)
			got := make([]string, 0, len(entries))
			for _, e := range entries {
				got = append(got, e.Key)
			}
			if !slices.Equal(got, tt.keys) {
				t.Errorf("keys %q, want %q", got, tt.keys)
			}
		})
	}
}

func TestAKeyWithATagAndAnAnchorKeepsItsName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		why, src string
		want     any
	}{
		{"two variables, tag first", "variables:\n  !!str &x V: a\n  !!str &y W: b\nc: *x\nd: *y\n",
			map[string]any{"variables": map[string]any{"V": "a", "W": "b"}, "c": "V", "d": "W"}},
		{"two variables, anchor first", "variables:\n  &x !!str V: a\n  &y !!str W: b\nc: *x\nd: *y\n",
			map[string]any{"variables": map[string]any{"V": "a", "W": "b"}, "c": "V", "d": "W"}},
		{"a local tag on a number", "!foo &x 5: a\n!foo &y 6: b\n", map[string]any{"5": "a", "6": "b"}},
		{"flow", "{!!str &x V: a, !!str &y W: b, c: *x}\n", map[string]any{"V": "a", "W": "b", "c": "V"}},
		{"the alias is a key", "!!str &x V: a\nb: {*x : z}\n", map[string]any{"V": "a", "b": map[string]any{"V": "z"}}},
		{"the first key of a nested mapping", "v:\n  !foo &x k: v\n  c: *x\n",
			map[string]any{"v": map[string]any{"k": "v", "c": "k"}}},
		{"the first key over a nested mapping", "v:\n  !!str &x k:\n    c: n\n  d: *x\n",
			map[string]any{"v": map[string]any{"k": map[string]any{"c": "n"}, "d": "k"}}},
		{"an anchored << merges", ".a: &a {p: q}\nh:\n  &k <<: *a\n  b: n\n",
			map[string]any{".a": map[string]any{"p": "q"}, "h": map[string]any{"p": "q", "b": "n"}}},
		{"a !!str << with an anchor stays a key", ".a: &a {p: q}\nh:\n  !!str &k <<: *a\n  b: n\n",
			map[string]any{".a": map[string]any{"p": "q"}, "h": map[string]any{"<<": map[string]any{"p": "q"}, "b": "n"}}},
	}
	for _, tt := range tests {
		t.Run(tt.why, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tt.want, decodedValue(t, parseAndExpand(t, tt.src))); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}
