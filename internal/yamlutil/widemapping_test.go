package yamlutil

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/google/go-cmp/cmp"
)

type wideEntry struct {
	Key   string
	Line  int
	Col   int
	Head  string
	Foot  string
	Tail  string
	Inner []wideEntry
}

func commentText(c *ast.CommentGroupNode) string {
	if c == nil {
		return ""
	}

	return c.String()
}

func wideOf(mv *ast.MappingValueNode) wideEntry {
	at := mv.Key.GetToken().Position
	e := wideEntry{
		Key:  mv.Key.String(),
		Line: at.Line,
		Col:  at.Column,
		Head: commentText(mv.GetComment()),
		Foot: commentText(mv.FootComment),
		Tail: commentText(mv.Value.GetComment()),
	}
	if m, ok := mv.Value.(*ast.MappingNode); ok {
		for _, inner := range m.Values {
			e.Inner = append(e.Inner, wideOf(inner))
		}
	}

	return e
}

func wideRead(t *testing.T, src string) []wideEntry {
	t.Helper()

	f, err := parser.ParseBytes([]byte(src), parser.ParseComments, parser.AllowDuplicateMapKey())
	if err != nil {
		t.Fatalf("goccy refused the fixture: %v", err)
	}
	top, ok := f.Docs[0].Body.(*ast.MappingNode)
	if !ok {
		t.Fatalf("the body is %T, want a mapping", f.Docs[0].Body)
	}
	var out []wideEntry
	for _, mv := range top.Values {
		out = append(out, wideOf(mv))
	}

	return out
}

func wideBlock(n int) (string, []wideEntry) {
	var b strings.Builder
	var want []wideEntry
	line := 1
	for i := range n {
		name := "k" + strconv.Itoa(i)
		e := wideEntry{Key: name, Col: 1, Head: "# head " + name}
		fmt.Fprintf(&b, "# head %s\n", name)
		line++
		e.Line = line
		switch {
		case i%5 == 2:
			fmt.Fprintf(&b, "%s:\n  x: 1\n  # foot x%d\n", name, i)
			e.Inner = []wideEntry{{Key: "x", Line: line + 1, Col: 3, Foot: fmt.Sprintf("# foot x%d", i)}}
			line += 3
		case i%3 == 1:
			fmt.Fprintf(&b, "%s: v%d # line %s\n", name, i, name)
			e.Tail = "# line " + name
			line++
		default:
			fmt.Fprintf(&b, "%s: v%d\n", name, i)
			line++
		}
		want = append(want, e)
	}
	b.WriteString("# foot last\n")
	want[n-1].Foot = "# foot last"

	return b.String(), want
}

func wideFlow(n int, closing string) (string, []wideEntry) {
	var b strings.Builder
	m := wideEntry{Key: "m", Line: 1, Col: 1}
	next := wideEntry{Key: "n", Col: 1}
	switch closing {
	case "tail":
		b.WriteString("m: {\n")
		for i := range n {
			sep := ","
			if i == n-1 {
				sep = ""
			}
			fmt.Fprintf(&b, "  k%d: %d%s\n", i, i, sep)
			m.Inner = append(m.Inner, wideEntry{Key: "k" + strconv.Itoa(i), Line: 2 + i, Col: 3})
		}
		b.WriteString("} # tail\nn: 2\n# foot n\n")
		m.Tail = "# tail"
		next.Line = n + 3
		next.Foot = "# foot n"
	case "foot-before-next":
		b.WriteString("m: {\n")
		for i := range n {
			sep := ","
			if i == n-1 {
				sep = ""
			}
			fmt.Fprintf(&b, "  k%d: %d%s\n", i, i, sep)
			m.Inner = append(m.Inner, wideEntry{Key: "k" + strconv.Itoa(i), Line: 2 + i, Col: 3})
		}
		b.WriteString("}\n# foot m\nn: 2\n")
		next.Line = n + 4
		next.Head = "# foot m"
	case "one-line":
		b.WriteString("m: {")
		for i := range n {
			if i > 0 {
				b.WriteString(", ")
			}
			m.Inner = append(m.Inner, wideEntry{Key: "k" + strconv.Itoa(i), Line: 1, Col: len(b.String()) + 1})
			fmt.Fprintf(&b, "k%d: %d", i, i)
		}
		b.WriteString("}\n# foot m\n")
		m.Foot = "# foot m"

		return b.String(), []wideEntry{m}
	}

	return b.String(), []wideEntry{m, next}
}

func TestParseOfAWideMappingKeepsOrderPositionsAndComments(t *testing.T) {
	t.Parallel()

	type shape struct {
		name  string
		build func(n int) (string, []wideEntry)
		sizes []int
	}
	shapes := []shape{
		{"block, last key plain", wideBlock, []int{1, 2, 4, 5, 10000}},
		{"block, last key holds a nested mapping", wideBlock, []int{3, 8, 10003}},
		{"flow closed with a trailing comment", func(n int) (string, []wideEntry) { return wideFlow(n, "tail") }, []int{1, 2, 3, 10000}},
		{"flow closed, comment before the next key", func(n int) (string, []wideEntry) { return wideFlow(n, "foot-before-next") }, []int{1, 2, 3, 10000}},
		{"flow on one line, foot after the closing brace", func(n int) (string, []wideEntry) { return wideFlow(n, "one-line") }, []int{1, 2, 3, 10000}},
	}

	for _, sh := range shapes {
		for _, n := range sh.sizes {
			t.Run(fmt.Sprintf("%s/%d keys", sh.name, n), func(t *testing.T) {
				t.Parallel()

				src, want := sh.build(n)
				got := wideRead(t, src)
				if len(got) != len(want) {
					t.Fatalf("goccy read %d top-level keys, want %d", len(got), len(want))
				}
				for i := range want {
					if diff := cmp.Diff(want[i], got[i]); diff != "" {
						t.Fatalf("top-level key %d (-want +got):\n%s", i, diff)
					}
				}

				res, diags := Parse("t.yml", []byte(src))
				if !diags.IsEmpty() {
					t.Fatalf("Parse = %v, want no diagnostics", fuzzDiags(diags))
				}
				entries, ok := Mapping("t.yml", res.Body)
				if !ok || len(entries) != len(want) {
					t.Fatalf("Mapping read %d entries (mapping %v), want %d", len(entries), ok, len(want))
				}
				for i, e := range entries {
					if e.Key != want[i].Key || e.Pos.Line != want[i].Line || e.Pos.Col != want[i].Col {
						t.Fatalf("entry %d = %q at %d:%d, want %q at %d:%d", i, e.Key, e.Pos.Line, e.Pos.Col, want[i].Key, want[i].Line, want[i].Col)
					}
				}
			})
		}
	}
}

func TestParseTimePerByteOfAWideMappingDoesNotGrowWithItsSize(t *testing.T) {
	small, _ := wideBlock(25_000)
	large, _ := wideBlock(100_000)
	best := func(src string, prev time.Duration) time.Duration {
		start := time.Now()
		if _, diags := Parse("t.yml", []byte(src)); !diags.IsEmpty() {
			t.Fatalf("Parse = %v, want no diagnostics", fuzzDiags(diags))
		}
		d := time.Since(start)
		if prev == 0 || d < prev {
			return d
		}

		return prev
	}

	var tSmall, tLarge time.Duration
	for range 3 {
		tSmall = best(small, tSmall)
		tLarge = best(large, tLarge)
	}
	perByteSmall := float64(tSmall) / float64(len(small))
	perByteLarge := float64(tLarge) / float64(len(large))
	if ratio := perByteLarge / perByteSmall; ratio > 2.5 {
		t.Errorf("time per byte grew %.2f times from %d to %d bytes (%v to %v), want about 1 for a linear parse and 4 for a quadratic one", ratio, len(small), len(large), tSmall, tLarge)
	}
}
