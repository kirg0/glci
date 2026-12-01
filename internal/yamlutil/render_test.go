package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const renderFile = "dump.yml"

func TestRenderPrintsASubtreePlantedDeeperThanItWasWritten(t *testing.T) {
	t.Parallel()

	const src = "" +
		".base:\n" +
		"  a:\n" +
		"    b: 1\n" +
		"    c: 2\n" +
		"job:\n" +
		"  deep:\n" +
		"    here: PLACE\n"

	tree, _ := treeOf(t, renderFile, src)
	planted, found := tree.At(keys(".base", "a"))
	if !found {
		t.Fatalf(".base.a is not in the tree; the case cannot plant it")
	}
	want := decodedValue(t, planted)
	if err := tree.Set(keys("job", "deep", "here"), planted, model.Origin{}); err != nil {
		t.Fatalf("Set(job.deep.here, .base.a) = %v, want it planted", err)
	}

	if diff := cmp.Diff(want, decodedValue(t, nodeAt(t, tree.Root(), "job", "deep", "here"))); diff != "" {
		t.Fatalf("job.deep.here in memory (-want +got):\n%s\nthe case is about the printing, not about Set", diff)
	}

	text := renderOK(t, tree.Root())
	back := parseOK(t, renderFile, text)

	if diff := cmp.Diff(want, decodedValue(t, nodeAt(t, back.Body, "job", "deep", "here"))); diff != "" {
		t.Errorf("job.deep.here after a round trip (-want +got):\n%s\nthe text printed was\n%s", diff, text)
	}
	if diff := cmp.Diff([]string{"here"}, keyNamesOf(t, nodeAt(t, back.Body, "job", "deep"))); diff != "" {
		t.Errorf("keys of job.deep after a round trip (-want +got):\n%s\nthe planted keys escaped one level up; the text printed was\n%s", diff, text)
	}
}

func TestRenderRoundTripsEveryFormOfTheTree(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{
			name: "an empty mapping",
			src:  "job:\n  variables: {}\n",
		},
		{
			name: "an empty sequence",
			src:  "job:\n  script: []\n",
		},
		{
			name: "a key with no value",
			src:  "job:\n  image:\n",
		},
		{
			name: "the string null",
			src:  "job:\n  script: \"null\"\n",
		},
		{
			name: "the string true and the boolean true",
			src:  "job:\n  quoted: \"true\"\n  bare: true\n",
		},
		{
			name: "the strings on and yes",
			src:  "job:\n  a: \"on\"\n  b: \"yes\"\n  c: \"off\"\n  d: \"no\"\n",
		},
		{
			name: "a string that spells a number",
			src:  "job:\n  quoted: \"1\"\n  bare: 1\n",
		},
		{
			name: "a string holding a colon",
			src:  "job:\n  script: \"a: b\"\n",
		},
		{
			name: "a string that looks like an alias",
			src:  "job:\n  script: \"*ref\"\n",
		},
		{
			name: "a block scalar",
			src:  "job:\n  script: |\n    echo one\n    echo two\n",
		},
		{
			name: "a sequence holding a sequence",
			src:  "job:\n  script:\n    - - echo base\n    - echo own\n",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			original := parseOK(t, renderFile, tt.src)
			text := renderOK(t, original.Body)
			back := parseOK(t, renderFile, text)

			if diff := cmp.Diff(decodedValue(t, original.Body), decodedValue(t, back.Body)); diff != "" {
				t.Errorf("value after a round trip (-source +printed):\n%s\nthe text printed was\n%s", diff, text)
			}
		})
	}
}

func TestRenderRefusesWhatAPhaseShouldHaveRemoved(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "a !reference phase 5 did not execute",
			src:  ".base:\n  script:\n    - echo base\njob:\n  after_script: !reference [.base, script]\n",
			want: []string{"!reference", "job.after_script"},
		},
		{
			name: "a !reference inside a sequence",
			src:  ".base:\n  script:\n    - echo base\njob:\n  script:\n    - !reference [.base, script]\n",
			want: []string{"!reference", "job.script[0]"},
		},
		{
			name: "an alias phase 2 did not expand",
			src:  ".base: &base\n  script:\n    - echo base\njob: *base\n",
			want: []string{"*base", "job"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			out, err := yamlutil.Render(parseOK(t, renderFile, tt.src).Body)

			if err == nil {
				t.Fatalf("Render printed\n%s\nwant a refusal: a node no phase removed must not reach the text", out)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err, want)
				}
			}
		})
	}
}

func TestRenderOfTheNilTreeIsTheNullDocument(t *testing.T) {
	t.Parallel()

	if got, want := renderOK(t, nil), "null\n"; got != want {
		t.Errorf("Render(nil) printed %q, want the null document %q", got, want)
	}
}

func TestRenderIsDeterministicAndKeepsTheOrderOfTheDocument(t *testing.T) {
	t.Parallel()

	// Deliberately unsorted at both levels
	const src = "" +
		"stages:\n" +
		"  - build\n" +
		"variables:\n" +
		"  ZONE: eu\n" +
		"  ALPHA: a\n" +
		"build:\n" +
		"  stage: build\n" +
		"  image: alpine\n" +
		"  script:\n" +
		"    - echo build\n"

	body := parseOK(t, renderFile, src).Body

	first := renderOK(t, body)
	second := renderOK(t, body)

	if diff := cmp.Diff(first, second); diff != "" {
		t.Errorf("two prints of one tree differ (-first +second):\n%s", diff)
	}

	back := parseOK(t, renderFile, first)
	if diff := cmp.Diff([]string{"stages", "variables", "build"}, keyNamesOf(t, back.Body)); diff != "" {
		t.Errorf("top-level key order after a round trip (-want +got):\n%s\nthe order is the document's, not a sorted one", diff)
	}
	if diff := cmp.Diff([]string{"ZONE", "ALPHA"}, keyNamesOf(t, nodeAt(t, back.Body, "variables"))); diff != "" {
		t.Errorf("key order inside variables after a round trip (-want +got):\n%s", diff)
	}
}

func renderOK(t *testing.T, n yamlutil.Node) string {
	t.Helper()

	out, err := yamlutil.Render(n)
	if err != nil {
		t.Fatalf("Render = error %v, want the tree printed", err)
	}

	return string(out)
}

func nodeAt(t *testing.T, n yamlutil.Node, path ...string) yamlutil.Node {
	t.Helper()

	for i, key := range path {
		entries, isMapping := yamlutil.Mapping(renderFile, n)
		if !isMapping {
			t.Fatalf("%q is not a mapping, so %q cannot be reached",
				strings.Join(path[:i], "."), strings.Join(path, "."))
		}
		found := false
		for _, e := range entries {
			if e.Key == key {
				n, found = e.Value, true

				break
			}
		}
		if !found {
			t.Fatalf("%q holds no key %q, so %q cannot be reached",
				strings.Join(path[:i], "."), key, strings.Join(path, "."))
		}
	}

	return n
}

func decodedValue(t *testing.T, n yamlutil.Node) any {
	t.Helper()

	value, ok := yamlutil.Value(n)
	if !ok {
		t.Fatalf("the node could not be decoded; it is of type %T", n)
	}

	return value
}

func keyNamesOf(t *testing.T, n yamlutil.Node) []string {
	t.Helper()

	entries, isMapping := yamlutil.Mapping(renderFile, n)
	if !isMapping {
		t.Fatalf("the node is not a mapping; it is of type %T", n)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Key)
	}

	return out
}
