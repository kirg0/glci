package yamlutil_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestCollectionKeyIsItsInspectText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want []string
	}{
		{"flow sequence", "? [a, b]\n: v\n", []string{`["a", "b"]`}},
		{"block sequence, a value over two lines", "? - a\n  - b\n: v\n  w\n", []string{`["a", "b"]`}},
		{"block sequence below the indicator", "?\n- a\n-\n: v\n", []string{`["a", nil]`}},
		{"block mapping", "? a: b\n  c: d\n: v\n", []string{`{"a"=>"b", "c"=>"d"}`}},
		{"one line is a mapping as the key", "? a : b\n", []string{`{"a"=>"b"}`}},
		{"in place of a key", "[a, b]: v\n  w\n{c: d}: v\nz: v\n", []string{`["a", "b"]`, `{"c"=>"d"}`, "z"}},
		{"in a flow mapping", "{[a]: v, {b: c}, ? [d] : v, ? [e], [f,\ng], z: v}\n", []string{`["a"]`, `{"b"=>"c"}`, `["d"]`, `["e"]`, `["f", "g"]`, "z"}},
		{"keys inside keys", "{{{a: b}: c}: d}: v\n", []string{`{{{"a"=>"b"}=>"c"}=>"d"}`}},
		{"explicit keys inside keys", "? ? a\n  : b\n: v\n", []string{`{"a"=>"b"}`}},
		{"scalars of every type", "? [1, 1.0, 1.0e+20, .inf, yes, ~, 0x10, 99999999999999999999, ':a', ':b c', \"\\t#{\"]\n: v\n",
			[]string{`[1, 1.0, 1.0e+20, Infinity, true, nil, 16, 99999999999999999999, ":a", ":b c", "\t\#{"]`}},
		{"text keys first", "? 1: a\n  b: c\n  ~: d\n  :e: f\n  '1': g\n: v\n", []string{`{"b"=>"c", :e=>"f", "1"=>"g", 1=>"a", nil=>"d"}`}},
		{"the last of two equal keys", "? {a: 1, b: 2, a: 3}\n: v\n", []string{`{"a"=>3, "b"=>2}`}},
		{"tags inside and on the key", "? !!seq [!!str 1, !foo '2']\n: v\n", []string{`["1", 2]`}},
		{"aliases inside", "x: &s [a]\ny: &m {k: *s}\n? [*s, *m]\n: v\n", []string{"x", "y", `[["a"], {"k"=>["a"]}]`}},
		{"an alias reads the anchor above it", "x: &s [a]\ny: &m [*s]\nz: &s [b]\n? *m\n: v\n", []string{"x", "y", "z", `[["a"]]`}},
		{"merges inside", "x: &m {a: 1, b: 2}\n? {b: 0, <<: [*m, {a: 3, c: 4}]}\n: v\n", []string{"x", `{"b"=>2, "a"=>1, "c"=>4}`}},
		{"a merge of a list is a key", "? {<<: [1]}\n: v\n", []string{`{"<<"=>[1]}`}},
		{"a reference inside is not resolved", "? [!reference [a, b], c]\n: v\n", []string{`[#<Gitlab::Ci::Config::Yaml::Tags::Reference>, "c"]`}},
		{"a reference as the key", "? !reference [a, b]\n: v\n", []string{"#<Gitlab::Ci::Config::Yaml::Tags::Reference>"}},
		{"symbols", "? - :a\n  - :a b\n: v\n", []string{`[:a, :"a b"]`}},
		{"equal mappings in another order", "? {a: 1, b: {c: 2, d: 3}}\n: w\n? {b: {d: 3, c: 2}, a: 1}\n: v\n", []string{`{"a"=>1, "b"=>{"c"=>2, "d"=>3}}`}},
		{"sequences keep their order", "? [a, b]\n: v\n? [b, a]\n: v\n", []string{`["a", "b"]`, `["b", "a"]`}},
		{"an equal mapping through a merge", "x: &m\n  ? {a: 1, b: 2}\n  : w\n<<: *m\n? {b: 2, a: 1}\n: v\n", []string{"x", `{"a"=>1, "b"=>2}`}},
		{"twice", "? [a]\n: v\n? [a]\n: v\n", []string{`["a"]`}},
		{"the text itself loses", "? [a]\n: v\n'[\"a\"]': w\n", []string{`["a"]`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := yamlutil.Parse("t.yml", []byte(tt.src))
			if !diags.IsEmpty() || !res.Refused.IsEmpty() {
				t.Fatalf("Parse(%q) = %v, refused %v", tt.src, diags, res.Refused)
			}
			body, diags := yamlutil.ExpandAnchors("t.yml", res.Body, yamlutil.NewAliasBudget())
			if !diags.IsEmpty() {
				t.Fatalf("ExpandAnchors(%q) = %v", tt.src, diags)
			}
			entries, _ := yamlutil.Mapping("t.yml", body)
			var got []string
			for _, e := range entries {
				got = append(got, e.Key)
				isText := !strings.ContainsAny(e.Key, "[{#")
				if (e.Kind == yamlutil.KeyCollection) == isText {
					t.Errorf("key %q has kind %v", e.Key, e.Kind)
				}
				if e.Kind == yamlutil.KeyCollection {
					if s, ok := yamlutil.Scalar(e.Value); !ok || s == "w" {
						t.Errorf("value of %q = %q, %v; want a scalar of the collection key", e.Key, s, ok)
					}
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("keys of %q (-want +got):\n%s", tt.src, diff)
			}
		})
	}
}

func TestCollectionKeyNameInALocation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key, want string
		empty     bool
	}{
		{key: "[a, [b, c]]", want: "a:b:c"},
		{key: "[1, ~, 's', {a: b}]", want: `1::s:{"a"=>"b"}`},
		{key: "{a: [b]}", want: `{"a"=>["b"]}`},
		{key: "[]", empty: true},
		{key: "{}", want: "{}", empty: true},
	}
	for _, tt := range tests {
		entries, _ := yamlutil.Mapping("t.yml", nodeOf(t, "t.yml", "? "+tt.key+"\n: v\n"))
		if len(entries) != 1 {
			t.Fatalf("%s: %d entries, want 1", tt.key, len(entries))
		}
		if name, empty := entries[0].CollectionName(); name != tt.want || empty != tt.empty {
			t.Errorf("CollectionName of %s = %q, %v; want %q, %v", tt.key, name, empty, tt.want, tt.empty)
		}
		if p := entries[0].Pos; p.Line != 1 || p.Col != 3 {
			t.Errorf("%s is placed at %s, want 1:3", tt.key, p)
		}
	}
}

func TestAnchorOnACollectionKeyServesTheValuesBelow(t *testing.T) {
	t.Parallel()

	res, diags := yamlutil.Parse("t.yml", []byte("? &k [a, &s b]\n: v\nx: *k\ny: *s\n"))
	if !diags.IsEmpty() || !res.Refused.IsEmpty() {
		t.Fatalf("Parse = %v, refused %v", diags, res.Refused)
	}
	body, diags := yamlutil.ExpandAnchors("t.yml", res.Body, yamlutil.NewAliasBudget())
	if !diags.IsEmpty() {
		t.Fatalf("ExpandAnchors = %v", diags)
	}
	got, _ := yamlutil.Value(body)
	want := map[string]any{`["a", "b"]`: "v", "x": []any{"a", "b"}, "y": "b"}
	if diff := cmp.Diff(any(want), got); diff != "" {
		t.Errorf("tree (-want +got):\n%s", diff)
	}
}

func TestCollectionKeyIsInterpolated(t *testing.T) {
	t.Parallel()

	body := nodeOf(t, "t.yml", "? [IN, {IN: [IN]}]\n: v\n? - kept\n  - :s\n: v\n")
	out, _ := yamlutil.MapScalars("t.yml", body, yamlutil.NewInputBudget(), func(text string, _ yamlutil.Pos, key bool) (any, bool) {
		if text != "IN" {
			return nil, false
		}
		if key {
			return "k", true
		}

		return int64(7), true
	})
	entries, _ := yamlutil.Mapping("t.yml", out)
	var got []string
	for _, e := range entries {
		got = append(got, e.Key)
	}
	if diff := cmp.Diff([]string{`[7, {"k"=>[7]}]`, `["kept", :s]`}, got); diff != "" {
		t.Errorf("keys (-want +got):\n%s", diff)
	}
}

func TestSyntaxErrorsAroundACollectionKeyStay(t *testing.T) {
	t.Parallel()

	for _, src := range []string{
		"{a b: c\n", "[a]: x: y\n", "k: [a]: x\n", "? [a\n: x\n", "? [a]]\n: x\n", "[a,\nb]: x\n", "{[a,\nb]: x}\n",
		"? [:a]\n: x\n", "{:a: x}\n", "[a, b]\n: x\n", "? [a] b\n: x\n", "[a]:x\n", "]: x\n", "a: ? b\n", "a: ?\nb: c\n", "? [a]\nb\n", "{[a] [b]: c}\n", "? {a: b\n: x\n",
	} {
		_, diags := yamlutil.Parse("t.yml", []byte(src))
		if diags.Len() != 1 || !strings.HasPrefix(diags.Errs[0].Msg, "YAML syntax error: ") {
			t.Errorf("Parse(%q) = %v, want one syntax error", src, diags)
		}
	}
}

func TestCollectionKeyRefusals(t *testing.T) {
	t.Parallel()

	const (
		text   = "sequences and mappings used as mapping keys hold too much text"
		nodes  = "anchor expansion node budget exhausted, the configuration expands to too many nodes"
		nested = "the YAML nests deeper than 1000 levels"
	)
	laughs := func(leaf string, levels int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "a0: &a0 [%s]\n", leaf)
		for i := 1; i <= levels; i++ {
			fmt.Fprintf(&b, "a%d: &a%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*a%d, ", i-1), 10), ", "))
		}
		fmt.Fprintf(&b, "? *a%d\n: v\n", levels)

		return b.String()
	}
	chain := func(links int) string {
		var b strings.Builder
		b.WriteString("a0: &a0 [x]\n")
		for i := 1; i <= links; i++ {
			fmt.Fprintf(&b, "a%d: &a%d [*a%d]\n", i, i, i-1)
		}
		fmt.Fprintf(&b, "? *a%d\n: v\n", links)

		return b.String()
	}
	tests := []struct{ name, src, want string }{
		{"laughs of nodes", laughs("", 8), nodes},
		{"laughs of text", laughs(strings.Repeat("x", 1000), 5), text},
		{"a long scalar under every level", strings.Repeat("? ", 900) + strings.Repeat("x", 20_000) + "\n", text},
		{"a chain of aliases", chain(150), "anchors are nested deeper than 100 levels"},
		{"too deep in flow", strings.Repeat("{", 1001) + "a" + strings.Repeat("}: 1", 1001) + "\n", nested},
		{"too deep in indicators", strings.Repeat("? ", 1001) + "a\n", nested},
		{"an unknown alias", "? [*x]\n: v\n", yamlutil.UndefinedAlias + "x"},
		{"an alias to itself", "? &x [*x]\n: v\n", yamlutil.UndefinedAlias + "x"},
		{"a class inside", "? [2020-01-01]\n: v\n", "Tried to load unspecified class: Date"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			start := time.Now()
			res, diags := yamlutil.Parse("t.yml", []byte(tt.src))
			if diags.IsEmpty() {
				diags = res.Refused
			}
			if diags.Len() != 1 || strings.TrimPrefix(diags.Errs[0].Msg, "YAML syntax error: ") != tt.want {
				t.Errorf("diagnostics = %v, want %q", diags, tt.want)
			}
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("took %s", took)
			}
		})
	}
}

func TestSettingsFilesTakeNoCollectionKey(t *testing.T) {
	t.Parallel()

	for _, src := range []string{"? [a]\n: v\n", "k: {{a: b}: c}\n"} {
		var out map[string]any
		if _, err := yamlutil.Decode("t.yml", []byte(src), &out); err == nil || !strings.Contains(err.Error(), "found an invalid key for this map") {
			t.Errorf("Decode(%q) = %v, want the invalid key", src, err)
		}
		if _, ok := yamlutil.TextMapping([]byte(src)); ok {
			t.Errorf("TextMapping(%q) is read", src)
		}
	}
}

func TestAnEqualMappingKeyMergesAcrossFiles(t *testing.T) {
	t.Parallel()

	tree, _ := treeOf(t, "dst.yml", "? {a: 1, b: 2}\n: x\n")
	o := model.Origin{Kind: model.OriginRoot, Position: model.At("src.yml", 9, 9)}
	if err := tree.Merge(nil, nodeOf(t, "src.yml", "? {b: 2, a: 1}\n: y\n"), o, yamlutil.MergeOver); err != nil {
		t.Fatal(err)
	}
	got, _ := yamlutil.Value(tree.Root())
	if diff := cmp.Diff(any(map[string]any{`{"a"=>1, "b"=>2}`: "y"}), got); diff != "" {
		t.Errorf("merged tree (-want +got):\n%s", diff)
	}
}

func TestASimpleKeyEndsWithin1024Characters(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, src string
		read      bool
	}{
		{"plain 1023", strings.Repeat("k", 1023) + ": v\n", true},
		{"plain 1024", strings.Repeat("k", 1024) + ": v\n", true},
		{"plain 1025", strings.Repeat("k", 1025) + ": v\n", false},
		{"plain 1024 of two bytes", strings.Repeat("\u00e9", 1024) + ": v\n", true},
		{"spaces before the colon count", strings.Repeat("k", 1023) + "  : v\n", false},
		{"the indentation does not", "a:\n    " + strings.Repeat("k", 1024) + ": v\n", true},
		{"quoted 1024", `"` + strings.Repeat("k", 1022) + "\": v\n", true},
		{"quoted 1025", `"` + strings.Repeat("k", 1023) + "\": v\n", false},
		{"flow collection 1024", "[" + strings.Repeat("k", 1022) + "]: v\n", true},
		{"flow collection 1025", "[" + strings.Repeat("k", 1023) + "]: v\n", false},
		{"in a flow mapping 1025", "{" + strings.Repeat("k", 1025) + ": v}\n", false},
		{"explicit binary", "? !!binary " + strings.Repeat("/+7/", 400) + "\n: v\n", true},
		{"explicit binary with a mapping", "? !!binary " + strings.Repeat("/+7/", 400) + "\n: {a: [b]}\n", true},
		{"explicit 5000", "? " + strings.Repeat("k", 5000) + "\n: v\n", true},
		{"explicit collection 5000", "? [" + strings.Repeat("k", 5000) + "]\n: v\n", true},
	} {
		res, diags := yamlutil.Parse("t.yml", []byte(tt.src))
		if diags.IsEmpty() != tt.read {
			t.Errorf("%s: %v, want read = %v", tt.name, diags, tt.read)
		}
		if !tt.read || !diags.IsEmpty() {
			continue
		}
		printed, err := yamlutil.Render(res.Body)
		if err != nil {
			t.Fatalf("%s: Render = %v", tt.name, err)
		}
		again, diags := yamlutil.Parse("t.yml", printed)
		if !diags.IsEmpty() {
			t.Errorf("%s: the printed form is not read back: %v", tt.name, diags)

			continue
		}
		want, _ := yamlutil.Value(res.Body)
		got, _ := yamlutil.Value(again.Body)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s: the printed form reads otherwise (-want +got):\n%s", tt.name, diff)
		}
	}
}

func TestALongKeyIsPrintedWithEveryKindOfValue(t *testing.T) {
	t.Parallel()

	key := strings.Repeat("k", 1100)
	src := "- ? " + key + "\n  : {a: b, c: [1, {d: e}]}\n  z: 1\n- m:\n    ? " + key + "\n    : [x, y]\n- ? " + key + "\n  : \"a\\nb\\n\"\n- ? " + key + "\n"
	body := nodeOf(t, "t.yml", src)
	printed, err := yamlutil.Render(body)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := yamlutil.Value(body)
	got, _ := yamlutil.Value(nodeOf(t, "printed.yml", string(printed)))
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("printed form (-want +got):\n%s", diff)
	}
}

func TestAnArrayJoinsTheSequenceAroundIt(t *testing.T) {
	t.Parallel()

	values := map[string]any{
		"LIST": []any{"x", "y"}, "NONE": []any{}, "NESTED": []any{[]any{"x"}, "y"}, "MAPS": []any{map[string]any{"b": []any{int64(1)}, "a": nil}}, "TEXT": "t",
	}
	for _, tt := range []struct{ src, want string }{
		{"[a, LIST, b]", "[a, x, y, b]"},
		{"[LIST, LIST]", "[x, y, x, y]"},
		{"[a, NONE]", "[a]"},
		{"{k: [NONE]}", "{k: []}"},
		{"[NESTED]", "[[x], y]"},
		{"[[z, LIST], TEXT]", "[[z, x, y], t]"},
		{"[MAPS]", "[{a: null, b: [1]}]"},
		{"[{k: LIST}]", "[{k: [x, y]}]"},
		{"{k: LIST}", "{k: [x, y]}"},
		{"{? [LIST, z] : v}", "{'[\"x\", \"y\", \"z\"]': v}"},
	} {
		out, diags := yamlutil.MapScalars("t.yml", nodeOf(t, "t.yml", tt.src), yamlutil.NewInputBudget(), func(text string, _ yamlutil.Pos, _ bool) (any, bool) {
			v, found := values[text]

			return v, found
		})
		if !diags.IsEmpty() {
			t.Fatalf("%s: %v", tt.src, diags)
		}
		want, _ := yamlutil.Value(nodeOf(t, "t.yml", tt.want))
		got, _ := yamlutil.Value(out)
		if diff := cmp.Diff(want, got, cmp.Transformer("integer", func(v uint64) int64 { return int64(v) })); diff != "" {
			t.Errorf("%s (-want +got):\n%s", tt.src, diff)
		}
	}
}

func TestAReferenceIsNotWalked(t *testing.T) {
	t.Parallel()

	src := "a: &x !reference [.a, {k: v}, !reference [b]]\nc: [!reference [d], e]\n"
	var offered []string
	_, _ = yamlutil.MapScalars("t.yml", nodeOf(t, "t.yml", src), yamlutil.NewInputBudget(), func(text string, _ yamlutil.Pos, _ bool) (any, bool) {
		offered = append(offered, text)

		return nil, false
	})
	if diff := cmp.Diff([]string{"a", "c", "e"}, offered); diff != "" {
		t.Errorf("texts offered (-want +got):\n%s", diff)
	}
}

func TestJoinedItemsStandWhereTheBlockStands(t *testing.T) {
	t.Parallel()

	out, _ := yamlutil.MapScalars("t.yml", nodeOf(t, "t.yml", "- a\n- LIST\n"), yamlutil.NewInputBudget(), func(text string, _ yamlutil.Pos, _ bool) (any, bool) {
		return []any{"x", "y"}, text == "LIST"
	})
	items, _ := yamlutil.Sequence(out)
	var got []string
	for _, item := range items {
		got = append(got, yamlutil.NodePos("t.yml", item).String())
	}
	if diff := cmp.Diff([]string{"t.yml:1:3", "t.yml:2:3", "t.yml:2:3"}, got); diff != "" {
		t.Errorf("positions (-want +got):\n%s", diff)
	}
}

func TestInterpolationStaysWithinItsBounds(t *testing.T) {
	t.Parallel()

	many := make([]any, 10_000)
	for i := range many {
		many[i] = "x"
	}
	var blocks, keys strings.Builder
	for i := range 10_000 {
		blocks.WriteString("- IN\n")
		if i < 100 {
			fmt.Fprintf(&keys, "? [IN, k%d]\n: v\n", i)
		}
	}
	for _, tt := range []struct {
		name, src string
		value     any
		want      string
	}{
		{"arrays", blocks.String(), many, "cfg.interp@t.yml:51:3: interpolation puts more than 500000 values of arrays and mappings into the configuration"},
		{"keys", keys.String(), strings.Repeat("x", 100_000), "cfg.yaml@t.yml:167:3: sequences and mappings used as mapping keys hold too much text"},
	} {
		_, diags := yamlutil.MapScalars("t.yml", nodeOf(t, "t.yml", tt.src), yamlutil.NewInputBudget(), func(text string, _ yamlutil.Pos, _ bool) (any, bool) {
			return tt.value, text == "IN"
		})
		if diags.Len() != 1 {
			t.Errorf("%s: %v, want one diagnostic", tt.name, diags)

			continue
		}
		e := diags.Errs[0]
		if got := e.Code + "@" + e.Pos.String() + ": " + e.Msg; got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
