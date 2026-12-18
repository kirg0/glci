package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const depthLimit = 100

func measured(t *testing.T, src string, expand bool) (yamlutil.DocumentSize, *yamlutil.ParseResult) {
	t.Helper()

	res, diags := yamlutil.Parse("f.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v", src, diags)
	}
	body := res.Body
	if expand {
		var d errs.List
		body, d = yamlutil.ExpandAnchors("f.yml", res.Body, yamlutil.NewAliasBudget())
		if !d.IsEmpty() {
			t.Fatalf("ExpandAnchors(%q) = %v", src, d)
		}
	}

	return yamlutil.MeasureDocument("f.yml", body, depthLimit), res
}

func nestedMappings(depth int, leaf string) string {
	var b strings.Builder
	for i := range depth - 1 {
		b.WriteString(strings.Repeat("  ", i) + "a:\n")
	}
	b.WriteString(strings.Repeat("  ", depth-1) + "a: " + leaf + "\n")

	return b.String()
}

func TestMeasureDocumentEstimatesTheParsedSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   string
		want  int64
		depth int
		why   string
	}{
		{"a short key and a short value", "a: b\n", 120, 1, "mapping 40, key max(40, 1), value max(40, 1)"},
		{"a short key", "k: 1\n", 80, 1, "a key of one byte weighs a slot, the integer nothing"},
		{"a key of 1000 bytes", strings.Repeat("k", 1000) + ": 1\n", 1040, 1, "40 + 1000 + 0: keys weigh like values, memsize_of measured 1041 on the oracle runner"},
		{"a value of 1000 bytes", "a: " + strings.Repeat("v", 1000) + "\n", 40 + 40 + 1000, 1, "a long string weighs its bytes"},
		{"an integer key", "1: 1\n", 40, 1, "int weighs 0"},
		{"a null key", "null: 1\n", 40, 1, "null weighs 0"},
		{"scalars that weigh nothing", "- 1\n- 1.5\n- true\n- null\n", 40, 1, "only the sequence is counted"},
		{"a plain symbol", "a: :x\n", 80, 1, "Psych reads plain :x as a Symbol, memsize_of 0"},
		{"an unknown tag is not entered", "a: !custom {b: c}\n", 80, 1, "an unknown tag weighs 0 and its content is not walked"},
		{"a core tag is transparent", "a: !!str foo\n", 120, 1, "!!str foo weighs the string"},
		{"a !reference weighs a slot", "a: !reference [.t, script]\n", 120, 1, "the !reference node is one slot and a leaf"},
		{"a !!binary weighs a slot", "a: !!binary " + strings.Repeat("QUJD", 25) + "\n", 120, 1, "the decoded bytes are fewer than the base64, so the lower bound is one slot"},
		{"a block scalar", "a: |\n  x\n", 120, 1, "a block scalar weighs max(40, bytes)"},
		{"a long block scalar", "a: |\n  " + strings.Repeat("x", 99) + "\n", 40 + 40 + 100, 1, "100 bytes with the final newline"},
		{"a nested mapping and sequence", "a:\n  b:\n    - c\n", 40 + 40 + 40 + 40 + 40 + 40, 3, "two mappings, a sequence, two keys and a string"},
		{"an unexpanded alias weighs nothing", "x: &x [1]\ny: *x\n", 160, 2, "the alias is a leaf before ExpandAnchors"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, _ := measured(t, tt.src, false)
			if got.Bytes != tt.want || got.Depth != tt.depth {
				t.Errorf("why: %s\nMeasureDocument(%q) = %d bytes depth %d, want %d bytes depth %d", tt.why, tt.src, got.Bytes, got.Depth, tt.want, tt.depth)
			}
			if got.Beyond != (yamlutil.Pos{}) {
				t.Errorf("why: %s\nBeyond = %v, want empty within depth %d", tt.why, got.Beyond, depthLimit)
			}
			again, _ := measured(t, tt.src, false)
			if again != got {
				t.Errorf("a second measure differs: %+v vs %+v", again, got)
			}
		})
	}
}

func TestMeasureDocumentCountsWhatAliasesExpandTo(t *testing.T) {
	t.Parallel()

	const src = "x: &x [1]\ny: *x\n"
	before, _ := measured(t, src, false)
	after, _ := measured(t, src, true)
	if before.Bytes != 160 || after.Bytes != 200 {
		t.Errorf("bytes before and after expansion = %d and %d, want 160 and 200: the copy adds one sequence", before.Bytes, after.Bytes)
	}

	const merged = "base: &b {k: v}\nuse:\n  <<: *b\n  k: w\n"
	got, _ := measured(t, merged, true)
	if got.Bytes != 360 {
		t.Errorf("a << merge with an overridden key weighs %d, want 360: the overridden key is not counted twice", got.Bytes)
	}
}

func TestMeasureDocumentStartsAtTheFirstKey(t *testing.T) {
	t.Parallel()

	const src = "# comment\n\nfirst:\n  b: c\nsecond: d\n"
	got, _ := measured(t, src, false)
	line := strings.Split(src, "\n")[got.Start.Line-1]
	if got.Start.File != "f.yml" || got.Start.Col != 1 || !strings.HasPrefix(line, "first:") {
		t.Errorf("Start = %v on %q, want the first key of the document", got.Start, line)
	}
}

func TestMeasureDocumentFindsTheDepth(t *testing.T) {
	t.Parallel()

	t.Run("100 nested mappings are within the limit", func(t *testing.T) {
		t.Parallel()

		got, _ := measured(t, nestedMappings(100, "x"), false)
		if got.Depth != 100 || got.Beyond != (yamlutil.Pos{}) {
			t.Errorf("depth = %d, Beyond = %v, want 100 and none", got.Depth, got.Beyond)
		}
	})
	t.Run("101 nested mappings stand beyond at the first key of the 101st", func(t *testing.T) {
		t.Parallel()

		src := nestedMappings(101, "x")
		got, _ := measured(t, src, false)
		if got.Depth != 101 {
			t.Fatalf("depth = %d, want 101", got.Depth)
		}
		line := strings.Split(src, "\n")[got.Beyond.Line-1]
		if got.Beyond.Line != 101 || got.Beyond.Col != 201 || !strings.HasPrefix(line[got.Beyond.Col-1:], "a: x") {
			t.Errorf("Beyond = %v on %q, want the key of the 101st mapping", got.Beyond, line)
		}
	})
	t.Run("101 nested sequences stand beyond at the start of the 101st", func(t *testing.T) {
		t.Parallel()

		src := strings.Repeat("[", 101) + "x" + strings.Repeat("]", 101) + "\n"
		got, _ := measured(t, src, false)
		if got.Depth != 101 || got.Beyond.Line != 1 || got.Beyond.Col != 101 {
			t.Errorf("depth = %d, Beyond = %v, want 101 and 1:101 where the 101st bracket stands", got.Depth, got.Beyond)
		}
	})
	t.Run("scalars do not deepen", func(t *testing.T) {
		t.Parallel()

		got, _ := measured(t, nestedMappings(100, strings.Repeat("x", 500)), false)
		if got.Depth != 100 {
			t.Errorf("depth = %d, want 100", got.Depth)
		}
	})
	t.Run("a !reference at depth 100 is a leaf", func(t *testing.T) {
		t.Parallel()

		leaf, _ := measured(t, nestedMappings(100, "!reference [a, b]"), false)
		if leaf.Depth != 100 || leaf.Beyond != (yamlutil.Pos{}) {
			t.Errorf("depth = %d, Beyond = %v, want 100 and none for the tag", leaf.Depth, leaf.Beyond)
		}
		control, _ := measured(t, nestedMappings(100, "[a, b]"), false)
		if control.Depth != 101 || control.Beyond == (yamlutil.Pos{}) {
			t.Errorf("control depth = %d, Beyond = %v, want 101 and a position for the plain sequence", control.Depth, control.Beyond)
		}
	})
	t.Run("an alias deepens through its expansion", func(t *testing.T) {
		t.Parallel()

		src := "x: &x " + strings.Repeat("{a: ", 59) + "1" + strings.Repeat("}", 59) + "\n" +
			"y: " + strings.Repeat("{a: ", 50) + "*x" + strings.Repeat("}", 50) + "\n"
		before, _ := measured(t, src, false)
		after, _ := measured(t, src, true)
		if before.Depth > depthLimit || before.Beyond != (yamlutil.Pos{}) {
			t.Errorf("before expansion depth = %d, Beyond = %v, want within %d", before.Depth, before.Beyond, depthLimit)
		}
		if after.Depth <= depthLimit || after.Beyond == (yamlutil.Pos{}) {
			t.Errorf("after expansion depth = %d, Beyond = %v, want beyond %d", after.Depth, after.Beyond, depthLimit)
		}
	})
}

func TestMeasureSpecHeaderWeighsTheHeaderAsADocumentWithASpecKey(t *testing.T) {
	t.Parallel()

	const src = "spec:\n  inputs:\n    a:\n      default: x\n---\njob:\n  script: [x]\n"
	_, res := measured(t, src, false)
	if res.Specs == nil {
		t.Fatal("Parse found no spec header in the fixture")
	}
	got := yamlutil.MeasureSpecHeader("f.yml", res.Specs, depthLimit)
	if got.Bytes != 360 || got.Depth != 4 {
		t.Errorf("header = %d bytes depth %d, want 360 and 4: {spec: {inputs: {a: {default: x}}}} has four mappings, four keys and one string", got.Bytes, got.Depth)
	}
	if got.Start != res.Specs.Position || got.Start.Line != 1 {
		t.Errorf("Start = %v, want the header position %v at the spec key", got.Start, res.Specs.Position)
	}
	body, _ := measured(t, src, false)
	if body.Start.Line != 6 {
		t.Errorf("the body starts at %v, want its first key on line 6: the header is measured apart", body.Start)
	}
}

func TestOversizedDocumentMeasuresEachPieceAfterNormalizing(t *testing.T) {
	t.Parallel()

	doc := func(n int) string { return "a: " + strings.Repeat("v", n-4) + "\n" }
	crlf := "a: b\r\n" + strings.Repeat("#"+strings.Repeat("x", 18)+"\r\n", 198) + "#" + strings.Repeat("x", 15) + "\r\n"
	if len(crlf) != 4182 || len(strings.ReplaceAll(crlf, "\r", "")) != 3982 {
		t.Fatalf("the CRLF fixture is %d bytes raw and %d without CR, want 4182 and 3982", len(crlf), len(strings.ReplaceAll(crlf, "\r", "")))
	}
	bom := "\xEF\xBB\xBF"
	tests := []struct {
		name     string
		src      string
		limit    int64
		wantSize int
		wantLine int
		wantOver bool
		why      string
	}{
		{"exactly the limit", doc(500), 500, 0, 0, false, "the comparison is strict"},
		{"one byte over", doc(501), 500, 501, 1, true, "limit + 1 is refused"},
		{"a BOM and exactly the limit", bom + doc(500), 500, 0, 0, false, "the BOM is not counted"},
		{"a BOM and one byte over", bom + doc(501), 500, 501, 1, true, "the BOM is not counted, the rest is"},
		{"CRLF counted without CR", crlf, 4096, 0, 0, false, "4182 raw, 3982 without CR, under 4096"},
		{"CRLF over once the CR is dropped", crlf, 3981, 3982, 1, true, "3982 without CR is over 3981"},
		{"two documents each under the limit", "spec:\n  inputs:\n    a:\n      default: x\n---\n" + doc(60), 70, 0, 0, false, "pieces are measured apart, the whole is over"},
		{"the second document over", "spec:\n  inputs:\n    a:\n      default: x\n---\n" + doc(80), 70, 80, 6, true, "the position is the first line of the piece"},
		{"an empty source", "", 10, 0, 0, false, "nothing to measure"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			size, pos, over := yamlutil.OversizedDocument("f.yml", []byte(tt.src), tt.limit)
			if over != tt.wantOver || size != tt.wantSize {
				t.Fatalf("why: %s\nOversizedDocument = %d, %v, want %d, %v", tt.why, size, over, tt.wantSize, tt.wantOver)
			}
			if !over {
				if pos != (yamlutil.Pos{}) {
					t.Errorf("why: %s\npos = %v without a refusal", tt.why, pos)
				}

				return
			}
			if pos.File != "f.yml" || pos.Line != tt.wantLine || pos.Col != 1 {
				t.Errorf("why: %s\npos = %v, want f.yml:%d:1", tt.why, pos, tt.wantLine)
			}
			lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(tt.src, bom), "\r", ""), "\n")
			if !strings.HasPrefix(lines[pos.Line-1], "a: ") {
				t.Errorf("why: %s\nline %d is %.30q, want the first key of the oversized document", tt.why, pos.Line, lines[pos.Line-1])
			}
		})
	}
}
