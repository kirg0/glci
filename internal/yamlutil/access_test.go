package yamlutil_test

import (
	"testing"

	"github.com/kirg0/glci/internal/yamlutil"
)

func TestTagReadsTheNameAndTheValueUnderIt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		src      string
		wantName string
		wantOK   bool
		check    func(t *testing.T, value yamlutil.Node)
	}{
		{
			name:     "the tag phase 5 exists for, holding a path",
			src:      "a: !reference [.snippets, script]\n",
			wantName: "!reference",
			wantOK:   true,
			check: func(t *testing.T, value yamlutil.Node) {
				t.Helper()

				items, isSeq := yamlutil.Sequence(value)
				if !isSeq {
					t.Fatalf("the value under the tag is %T, want the sequence the path is written as", value)
				}
				want := []string{".snippets", "script"}
				if len(items) != len(want) {
					t.Fatalf("the path has %d components, want %d", len(items), len(want))
				}
				for i, item := range items {
					got, isScalar := yamlutil.Scalar(item)
					if !isScalar || got != want[i] {
						t.Errorf("component %d = %q (scalar=%v), want %q", i, got, isScalar, want[i])
					}
				}
			},
		},
		{
			name:     "a tag over a scalar, which is a shape phase 5 has to refuse",
			src:      "a: !reference \"str\"\n",
			wantName: "!reference",
			wantOK:   true,
			check: func(t *testing.T, value yamlutil.Node) {
				t.Helper()

				got, isScalar := yamlutil.Scalar(value)
				if !isScalar || got != "str" {
					t.Errorf("the value under the tag = %q (scalar=%v), want the scalar str", got, isScalar)
				}
			},
		},
		{
			name:     "a tag over an empty sequence",
			src:      "a: !reference []\n",
			wantName: "!reference",
			wantOK:   true,
			check: func(t *testing.T, value yamlutil.Node) {
				t.Helper()

				items, isSeq := yamlutil.Sequence(value)
				if !isSeq || len(items) != 0 {
					t.Errorf("the value under the tag = %v (sequence=%v), want the empty sequence", items, isSeq)
				}
			},
		},
		{
			name:     "an anchor wrapped around the tag",
			src:      "a: &an !reference [.snippets, script]\n",
			wantName: "!reference",
			wantOK:   true,
			check: func(t *testing.T, value yamlutil.Node) {
				t.Helper()

				if items, isSeq := yamlutil.Sequence(value); !isSeq || len(items) != 2 {
					t.Errorf("the value under the tag = %v (sequence=%v), want the two-component path", items, isSeq)
				}
			},
		},
		{
			name:     "a tag that is not the one phase 5 looks for",
			src:      "a: !flatten [x]\n",
			wantName: "!flatten",
			wantOK:   true,
		},
		{
			name:     "a standard YAML type tag",
			src:      "a: !!str 5\n",
			wantName: "!!str",
			wantOK:   true,
		},
		{name: "an untagged sequence", src: "a: [.snippets, script]\n"},
		{name: "an untagged scalar", src: "a: plain\n"},
		{name: "an untagged mapping", src: "a:\n  b: c\n"},
		{name: "a key with nothing after it", src: "a:\n"},
		{name: "an anchor over an untagged node", src: "a: &an [x]\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			node := valueOfKeyA(t, tt.src)

			name, value, ok := yamlutil.Tag(node)
			if ok != tt.wantOK {
				t.Fatalf("Tag(%q) reported ok=%v, want %v", tt.src, ok, tt.wantOK)
			}
			if name != tt.wantName {
				t.Errorf("Tag(%q) = %q, want %q - the tag is reported as the document spelled it", tt.src, name, tt.wantName)
			}
			if !ok {
				if value != nil {
					t.Errorf("Tag(%q) returned the value %v alongside ok=false, want nil", tt.src, value)
				}

				return
			}
			if value == nil {
				t.Fatalf("Tag(%q) reported a tag with nothing under it", tt.src)
			}
			if tt.check != nil {
				tt.check(t, value)
			}
		})
	}
}

func TestTagStopsAtTheTagItReports(t *testing.T) {
	t.Parallel()

	node := valueOfKeyA(t, "a: !reference [.snippets, !reference [.other, key]]\n")

	name, value, ok := yamlutil.Tag(node)
	if !ok || name != "!reference" {
		t.Fatalf("Tag = %q, ok=%v, want the outer !reference", name, ok)
	}
	if _, _, nested := yamlutil.Tag(value); nested {
		t.Errorf("Tag looked through the tag it reported: what it handed back carries a tag of its own")
	}

	items, isSeq := yamlutil.Sequence(value)
	if !isSeq || len(items) != 2 {
		t.Fatalf("the argument is %v (sequence=%v), want two components", items, isSeq)
	}
	inner, innerValue, ok := yamlutil.Tag(items[1])
	if !ok || inner != "!reference" {
		t.Errorf("Tag(component 1) = %q, ok=%v, want the nested !reference", inner, ok)
	}
	if innerValue == nil {
		t.Errorf("the nested tag came back with nothing under it")
	}
}

func TestTagOnTheNilNode(t *testing.T) {
	t.Parallel()

	name, value, ok := yamlutil.Tag(nil)
	if ok || name != "" || value != nil {
		t.Errorf("Tag(nil) = (%q, %v, %v), want an empty name, no value and false", name, value, ok)
	}
}

func valueOfKeyA(t *testing.T, src string) yamlutil.Node {
	t.Helper()

	entries, isMapping := yamlutil.Mapping("t.yml", nodeOf(t, "t.yml", src))
	if !isMapping || len(entries) != 1 {
		t.Fatalf("the source %q is not a one-key mapping; the case is written wrong", src)
	}

	return entries[0].Value
}
