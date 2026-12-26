package yamlutil

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/kirg0/glci/internal/errs"
)

const fuzzSeedLimit = 64 << 10

type fuzzCounter struct {
	seen map[ast.Node]int
	all  int
}

func (c *fuzzCounter) Visit(n ast.Node) ast.Visitor {
	switch n.(type) {
	case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode, *ast.TagNode, *ast.AnchorNode:
		c.all++
		c.seen[n]++
	}

	return c
}

func fuzzCount(n ast.Node) *fuzzCounter {
	c := &fuzzCounter{seen: map[ast.Node]int{}}
	if n != nil {
		ast.Walk(c, n)
	}

	return c
}

func fuzzDiags(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, e.Code+"@"+e.Pos.String()+": "+e.Msg)
	}

	return out
}

func fuzzRender(n ast.Node) string {
	if n == nil {
		return "<nil>"
	}
	out, err := Render(n)
	if err != nil {
		return "<error: " + err.Error() + ">"
	}

	return string(out)
}

func fuzzDepth(n ast.Node) int {
	switch v := n.(type) {
	case nil:
		return 0
	case *ast.DocumentNode:
		return fuzzDepth(v.Body)
	case *ast.MappingNode:
		deepest := 0
		for _, entry := range v.Values {
			deepest = max(deepest, fuzzDepth(entry.Key), fuzzDepth(entry.Value))
		}

		return deepest + 1
	case *ast.MappingValueNode:
		return max(fuzzDepth(v.Key), fuzzDepth(v.Value)) + 1
	case *ast.SequenceNode:
		deepest := 0
		for _, item := range v.Values {
			deepest = max(deepest, fuzzDepth(item))
		}

		return deepest + 1
	case *ast.TagNode:
		return fuzzDepth(v.Value)
	case *ast.AnchorNode:
		return fuzzDepth(v.Value)
	case *collectionKey:
		return fuzzDepth(v.Value)
	case *ast.MappingKeyNode:
		return fuzzDepth(v.Value)
	}

	return 0
}

func fuzzNestingIsReal(t *testing.T, src []byte) {
	t.Helper()

	for _, p := range splitPieces(normalize(src)) {
		padded := append([]byte(strings.Repeat(newline, p.lines)), p.text...)
		f, err := parser.ParseBytes(padded, 0, parser.AllowDuplicateMapKey())
		if err != nil {
			continue
		}
		for _, doc := range f.Docs {
			if doc != nil && fuzzDepth(doc.Body) > maxNesting {
				return
			}
		}
	}
	t.Fatalf("Parse(%q) refused the nesting, but no piece of it builds a tree deeper than %d in goccy", src, maxNesting)
}

func fuzzLaughs(levels, fan int) string {
	var b strings.Builder
	b.WriteString("a0: &a0 [")
	b.WriteString(strings.TrimSuffix(strings.Repeat("x, ", fan), ", "))
	b.WriteString("]\n")
	for i := 1; i < levels; i++ {
		prev := "*a" + itoa(i-1)
		b.WriteString("a" + itoa(i) + ": &a" + itoa(i) + " [")
		b.WriteString(strings.TrimSuffix(strings.Repeat(prev+", ", fan), ", "))
		b.WriteString("]\n")
	}

	return b.String()
}

func fuzzSeeds(t testing.TB) [][]byte {
	t.Helper()

	var paths []string
	for _, pattern := range []string{
		filepath.Join("..", "..", "testdata", "yamlutil", "*"),
		filepath.Join("..", "..", "testdata", "resolve", "*", "input", ".gitlab-ci.yml"),
	} {
		found, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("Glob(%q): %v", pattern, err)
		}
		paths = append(paths, found...)
	}
	if len(paths) == 0 {
		t.Fatal("no seed files found under testdata")
	}

	var out [][]byte
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", path, err)
		}
		if len(data) <= fuzzSeedLimit {
			out = append(out, data)
		}
	}

	return out
}

func FuzzParseDocument(f *testing.F) {
	for _, seed := range fuzzSeeds(f) {
		f.Add(seed)
	}
	f.Add([]byte(fuzzLaughs(3, 3)))
	f.Add([]byte(strings.Repeat("[", 50) + strings.Repeat("]", 50)))
	f.Add([]byte("a: &x\n  b: *x\n"))
	f.Add([]byte("base: &b {k: v}\nuse:\n  <<: *b\n  z: 1\n"))
	f.Add([]byte("- &a [1]\n- *a\n- &a [2]\n- *a\n"))
	for _, seed := range []string{
		"? [a, b]\n: {x: y}\n? {c: d}\n",
		"? - a\n  - ? b\n    : c\n: d\n  e\n? f: g\n  h: i\n: j\n",
		"{[a, b]: c, {d: e}: f, [g,\nh], ? [i] : j, &k [l], !!seq [m]: n}\n",
		".x: &k [a, *k]\nb: &b {c: d}\n? *k\n: 1\n? [*b, {<<: *b, c: e}]\n: *k\n",
		"? &k [&s a, *s]\n: *k\nx: [*s, {<<: *k}]\n",
		"? [!reference [a], !!str 1, !foo x]\n: x\n",
		"? !!seq &k [a]\n: x\n*k : y\n",
		"? [$[[ inputs.a ]], 1.0, ~, :a, \"\\n\"]\n: x\n",
		"{{{{a: b}: c}: d}: e}: f\n",
		"? ? ? a\n  : b\n? [a\n: x\n",
	} {
		f.Add([]byte(seed))
	}
	f.Add([]byte(fuzzLaughs(3, 3) + "? *a2\n: *a2\n"))

	f.Fuzz(func(t *testing.T, src []byte) {
		first, firstDiags := Parse("f.yml", src)
		second, secondDiags := Parse("f.yml", src)
		if !slices.Equal(fuzzDiags(firstDiags), fuzzDiags(secondDiags)) {
			t.Fatalf("Parse(%q) diagnostics differ between runs:\n%v\n%v", src, fuzzDiags(firstDiags), fuzzDiags(secondDiags))
		}
		if firstDiags.Len() != 0 {
			if strings.Contains(firstDiags.Errs[0].Msg, "the YAML nests deeper than") {
				fuzzNestingIsReal(t, src)
			}

			return
		}
		if first == nil || second == nil {
			t.Fatalf("Parse(%q) = nil result without diagnostics", src)
		}
		if fuzzRender(first.Body) != fuzzRender(second.Body) {
			t.Fatalf("Parse(%q) renders differently between runs", src)
		}

		inputNodes := fuzzCount(first.Body).all

		out, diags := ExpandAnchors("f.yml", first.Body, NewAliasBudget())
		again, againDiags := ExpandAnchors("f.yml", second.Body, NewAliasBudget())
		if !slices.Equal(fuzzDiags(diags), fuzzDiags(againDiags)) || fuzzRender(out) != fuzzRender(again) {
			t.Fatalf("ExpandAnchors(%q) differs between runs", src)
		}

		counted := fuzzCount(out)
		for node, times := range counted.seen {
			if times > 1 {
				t.Fatalf("ExpandAnchors(%q): node %T %p is reachable %d times, want a tree", src, node, node, times)
			}
		}
		if counted.all > inputNodes+anchorNodeBudget {
			t.Fatalf("ExpandAnchors(%q) has %d nodes, want at most %d + %d", src, counted.all, inputNodes, anchorNodeBudget)
		}

		size := MeasureDocument("f.yml", out, 100)
		if size != MeasureDocument("f.yml", again, 100) {
			t.Fatalf("MeasureDocument(%q) differs between runs", src)
		}
		if size.Depth > fuzzDepth(out) || size.Bytes < 0 {
			t.Fatalf("MeasureDocument(%q) = %+v, want a depth of at most %d and no negative size", src, size, fuzzDepth(out))
		}

		if !bytes.ContainsAny(src, "&*") && !bytes.Contains(src, []byte("<<")) {
			if !diags.IsEmpty() {
				t.Errorf("ExpandAnchors(%q) without & and * reported %v", src, fuzzDiags(diags))
			}
			if got, want := fuzzRender(out), fuzzRender(second.Body); got != want {
				t.Errorf("ExpandAnchors(%q) without & and * changed the tree:\n got %q\nwant %q", src, got, want)
			}
		}
	})
}
