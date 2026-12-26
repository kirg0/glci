package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/yamlutil"
)

func mapAll(t *testing.T, src string, fn func(text string, key bool) (any, bool)) string {
	t.Helper()

	parsed, diags := yamlutil.Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, diags)
	}

	out, _ := yamlutil.MapScalars("t.yml", parsed.Body, yamlutil.NewInputBudget(), func(text string, _ yamlutil.Pos, key bool) (any, bool) {
		return fn(text, key)
	})

	return out.String()
}

func replace(want string, with any) func(string, bool) (any, bool) {
	return func(text string, _ bool) (any, bool) {
		if text != want {
			return nil, false
		}

		return with, true
	}
}

func TestMapScalarsBuildsTheNodeOfAValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "a string", value: "text", want: "key: text"},
		{name: "a string that spells a number is quoted", value: "5", want: "key: '5'"},
		{name: "a string that spells a boolean is quoted", value: "true", want: "key: 'true'"},
		{name: "the empty string is quoted", value: "", want: "key: ''"},
		{name: "a nil becomes the empty string", value: nil, want: "key: ''"},
		{name: "a boolean", value: true, want: "key: true"},
		{name: "an integer", value: int64(7), want: "key: 7"},
		{name: "an integral float loses the fraction", value: float64(5), want: "key: 5"},
		{name: "a fractional float keeps it", value: 2.5, want: "key: 2.5"},
		{name: "a list becomes a sequence", value: []any{"a", "b"}, want: "- a"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := mapAll(t, "key: mark\n", replace("mark", tt.value))
			if !strings.Contains(got, tt.want) {
				t.Errorf("MapScalars put %q in the tree, want it to contain %q", got, tt.want)
			}
		})
	}
}

func TestMapScalarsOffersKeysAndSaysSo(t *testing.T) {
	t.Parallel()

	var offered []string
	got := mapAll(t, "mark:\n  inner: mark\n", func(text string, key bool) (any, bool) {
		if text != "mark" {
			return nil, false
		}
		if key {
			offered = append(offered, "key")

			return "renamed", true
		}
		offered = append(offered, "value")

		return "substituted", true
	})

	if len(offered) != 2 || offered[0] != "key" || offered[1] != "value" {
		t.Errorf("the walk offered %v, want the key first and the value after it", offered)
	}
	if !strings.Contains(got, "renamed:") || !strings.Contains(got, "inner: substituted") {
		t.Errorf("MapScalars = %q, want both halves of the entry rewritten", got)
	}
}

func TestMapScalarsKeepsAKeyAScalar(t *testing.T) {
	t.Parallel()

	got := mapAll(t, "mark:\n  script: echo\n", func(text string, key bool) (any, bool) {
		if text != "mark" || !key {
			return nil, false
		}

		return []any{"x", "y"}, true
	})

	if strings.Contains(got, "- x") {
		t.Errorf("MapScalars = %q, want no sequence in a key position", got)
	}
	if !strings.Contains(got, "script: echo") {
		t.Errorf("MapScalars = %q, want the entry still readable", got)
	}
}

func TestMapScalarsWalksEveryShapeOfTheTree(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
	}{
		{name: "a mapping of one entry", src: "key: mark\n"},
		{name: "a mapping of several", src: "a: mark\nb: other\n"},
		{name: "a sequence", src: "key:\n  - mark\n  - other\n"},
		{name: "a nested mapping", src: "outer:\n  inner:\n    key: mark\n"},
		{name: "a tagged value", src: "key: !!str mark\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := mapAll(t, tt.src, replace("mark", "done"))
			if strings.Contains(got, "mark") {
				t.Errorf("MapScalars(%q) = %q, want the scalar reached and replaced", tt.src, got)
			}
			if !strings.Contains(got, "done") {
				t.Errorf("MapScalars(%q) = %q, want the replacement in the tree", tt.src, got)
			}
		})
	}
}

func TestMapScalarsLeavesRefusedNodesAlone(t *testing.T) {
	t.Parallel()

	const src = "a: \"quoted text\"\nb: 5\nc: true\n"
	got := mapAll(t, src, func(string, bool) (any, bool) { return nil, false })

	for _, want := range []string{`"quoted text"`, "b: 5", "c: true"} {
		if !strings.Contains(got, want) {
			t.Errorf("MapScalars = %q, want %q untouched", got, want)
		}
	}
}

func TestMapScalarsHandlesTheEmptyTree(t *testing.T) {
	t.Parallel()

	if got, _ := yamlutil.MapScalars("t.yml", nil, yamlutil.NewInputBudget(), func(string, yamlutil.Pos, bool) (any, bool) {
		t.Error("the walk offered a scalar of an empty tree")

		return nil, false
	}); got != nil {
		t.Errorf("MapScalars(nil) = %v, want nil", got)
	}
}
