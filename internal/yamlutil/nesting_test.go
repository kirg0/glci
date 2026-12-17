package yamlutil

import (
	"strings"
	"testing"
)

const nestingLimit = 1000

const nestingText = "the YAML nests deeper than 1000 levels"

func nestingForms() []struct {
	name string
	make func(levels int) string
} {
	return []struct {
		name string
		make func(levels int) string
	}{
		{"flow sequence", func(n int) string {
			return strings.Repeat("[", n) + "x" + strings.Repeat("]", n) + "\n"
		}},
		{"flow mapping", func(n int) string {
			return strings.Repeat("{a: ", n) + "x" + strings.Repeat("}", n) + "\n"
		}},
		{"block mapping indented per level", func(n int) string {
			var b strings.Builder
			for i := range n - 1 {
				b.WriteString(strings.Repeat(" ", i) + "a:\n")
			}
			b.WriteString(strings.Repeat(" ", n-1) + "a: x\n")

			return b.String()
		}},
		{"compact sequences on one line", func(n int) string {
			return strings.Repeat("- ", n) + "x\n"
		}},
	}
}

func TestParseNestingLimit(t *testing.T) {
	t.Parallel()

	for _, form := range nestingForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			if _, diags := Parse("t.yml", []byte(form.make(nestingLimit))); !diags.IsEmpty() {
				t.Errorf("Parse at %d levels = %v, want no diagnostics", nestingLimit, fuzzDiags(diags))
			}

			_, diags := Parse("t.yml", []byte(form.make(nestingLimit+1)))
			if diags.Len() != 1 {
				t.Fatalf("Parse at %d levels = %v, want one diagnostic", nestingLimit+1, fuzzDiags(diags))
			}
			if got := diags.Errs[0]; got.Code != "cfg.yaml" || !strings.Contains(got.Msg, nestingText) {
				t.Errorf("Parse at %d levels = %s %q, want cfg.yaml containing %q", nestingLimit+1, got.Code, got.Msg, nestingText)
			}
		})
	}
}

func TestParseNestingCountsRealLevelsOfAMappingWhoseSequenceSharesItsIndent(t *testing.T) {
	t.Parallel()

	build := func(pairs int) string {
		var b strings.Builder
		b.WriteString("a:\n")
		for i := range pairs {
			b.WriteString(strings.Repeat(" ", 2*i) + "- b:\n")
		}
		b.WriteString(strings.Repeat(" ", 2*pairs) + "- leaf\n")

		return b.String()
	}

	r, diags := Parse("t.yml", []byte(build(499)))
	if !diags.IsEmpty() {
		t.Fatalf("Parse at 1000 real levels = %v, want no diagnostics", fuzzDiags(diags))
	}
	if got := fuzzDepth(r.Body); got != nestingLimit {
		t.Fatalf("fixture has %d levels in the tree, want %d: the fixture lost its depth", got, nestingLimit)
	}
}

func TestExpandAnchorsBudgetLeavesATree(t *testing.T) {
	t.Parallel()

	r, diags := Parse("t.yml", []byte(fuzzLaughs(9, 10)))
	if !diags.IsEmpty() {
		t.Fatalf("Parse = %v, want no diagnostics", fuzzDiags(diags))
	}
	input := fuzzCount(r.Body).all

	out, found := ExpandAnchors("t.yml", r.Body, NewAliasBudget())
	if found.Len() == 0 {
		t.Fatal("ExpandAnchors on laughs 9x10 reported nothing, want a budget diagnostic")
	}
	var budget int
	for _, e := range found.Errs {
		if e.Code != "cfg.yaml" {
			t.Errorf("ExpandAnchors reported %s %q, want cfg.yaml", e.Code, e.Msg)
		}
		if strings.Contains(e.Msg, "node budget exhausted") {
			budget++
		}
	}
	if budget != 1 {
		t.Errorf("ExpandAnchors reported the budget %d times in %v, want once", budget, fuzzDiags(found))
	}

	counted := fuzzCount(out)
	for node, times := range counted.seen {
		if times > 1 {
			t.Fatalf("node %T %p is reachable %d times after the budget ran out, want a tree", node, node, times)
		}
	}
	if counted.all > input+anchorNodeBudget {
		t.Errorf("ExpandAnchors left %d nodes, want at most %d + %d", counted.all, input, anchorNodeBudget)
	}
}
