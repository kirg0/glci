package yamlutil_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/yamlutil"
)

const buildFile = "built.yml"

func TestStringNodeIsReadBackAsTheTextItWasGiven(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		text string
	}{
		{name: "an ordinary stage name", text: "build"},
		{name: "the edge stage this constructor exists for", text: ".pre"},
		{name: "text that spells a boolean", text: "true"},
		{name: "text that spells a YAML 1.1 boolean", text: "on"},
		{name: "the other YAML 1.1 boolean", text: "yes"},
		{name: "text that spells a number", text: "1"},
		{name: "text that spells nothing", text: "null"},
		{name: "the empty text", text: ""},
		{name: "text holding a colon", text: "a: b"},
		{name: "text that looks like an alias", text: "*ref"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			built := yamlutil.StringNode(tt.text, builtAt(3, 5))

			if got, isScalar := yamlutil.Scalar(built); !isScalar || got != tt.text {
				t.Errorf("Scalar(StringNode(%q)) = %q, %v; want %q, true", tt.text, got, isScalar, tt.text)
			}
			if got, ok := yamlutil.Value(built); !ok || got != any(tt.text) {
				t.Errorf("Value(StringNode(%q)) = %#v, %v; want the string %q", tt.text, got, ok, tt.text)
			}

			tree, _ := treeOf(t, buildFile, "job:\n  script: PLACE\n")
			if err := tree.Set(keys("job", "script"), built, model.Origin{}); err != nil {
				t.Fatalf("Set(job.script, StringNode(%q)) = %v, want it planted", tt.text, err)
			}
			text := renderOK(t, tree.Root())

			back := parseOK(t, buildFile, text)
			if diff := cmp.Diff(any(tt.text), decodedValue(t, nodeAt(t, back.Body, "job", "script"))); diff != "" {
				t.Errorf("job.script after a round trip (-want +got):\n%s\nthe text printed was\n%s", diff, text)
			}
		})
	}
}

func TestSequenceNodeHoldsTheItemsItWasGiven(t *testing.T) {
	t.Parallel()

	declared := nodeAt(t, parseOK(t, buildFile, "stages:\n  - build\n").Body, "stages")
	carried, isSequence := yamlutil.Sequence(declared)
	if !isSequence || len(carried) != 1 {
		t.Fatalf("the declared stages are %#v, want one item to carry over", carried)
	}

	built := yamlutil.SequenceNode([]yamlutil.Node{
		yamlutil.StringNode(".pre", builtAt(1, 1)),
		carried[0],
		yamlutil.StringNode(".post", builtAt(1, 1)),
	}, builtAt(1, 1))

	items, isSequence := yamlutil.Sequence(built)
	if !isSequence {
		t.Fatalf("SequenceNode did not build a sequence; it is of type %T", built)
	}
	if len(items) != 3 {
		t.Fatalf("the built sequence holds %d items, want the three it was given", len(items))
	}
	if items[1] != carried[0] {
		t.Errorf("the carried item is a different node now (%T at %v); items go in as they are, keeping their type, their spelling and their position",
			items[1], yamlutil.NodePos(buildFile, items[1]))
	}
	if diff := cmp.Diff(any([]any{".pre", "build", ".post"}), decodedValue(t, built)); diff != "" {
		t.Errorf("the built sequence (-want +got):\n%s", diff)
	}
}

func TestBuiltNodesSurviveBeingPlantedAndPrinted(t *testing.T) {
	t.Parallel()

	tree, _ := treeOf(t, buildFile, "stages:\n  - build\njob:\n  stage: build\n")
	declared, found := tree.At(keys("stages"))
	if !found {
		t.Fatalf("stages is not in the tree; the case cannot rebuild it")
	}
	items, _ := yamlutil.Sequence(declared)

	wrapped := make([]yamlutil.Node, 0, len(items)+2)
	wrapped = append(wrapped, yamlutil.StringNode(".pre", builtAt(1, 1)))
	wrapped = append(wrapped, items...)
	wrapped = append(wrapped, yamlutil.StringNode(".post", builtAt(1, 1)))

	if err := tree.Set(keys("stages"), yamlutil.SequenceNode(wrapped, builtAt(1, 1)), model.Origin{}); err != nil {
		t.Fatalf("Set(stages, ...) = %v, want the list planted", err)
	}
	text := renderOK(t, tree.Root())

	back := parseOK(t, buildFile, text)
	if diff := cmp.Diff(any([]any{".pre", "build", ".post"}), decodedValue(t, nodeAt(t, back.Body, "stages"))); diff != "" {
		t.Errorf("stages after a round trip (-want +got):\n%s\nthe text printed was\n%s", diff, text)
	}
}

func TestBuiltNodesCarryThePositionTheyWereBuiltFor(t *testing.T) {
	t.Parallel()

	at := builtAt(7, 3)

	cases := []struct {
		name string
		node yamlutil.Node
	}{
		{name: "a built string", node: yamlutil.StringNode(".pre", at)},
		{name: "a built sequence", node: yamlutil.SequenceNode([]yamlutil.Node{yamlutil.StringNode(".pre", at)}, at)},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := yamlutil.NodePos(buildFile, tt.node)

			if got.Line != at.Line || got.Col != at.Col {
				t.Errorf("NodePos = %s, want %s:%d:%d - the position of the value the node was built for",
					got, buildFile, at.Line, at.Col)
			}
			if got.File != buildFile {
				t.Errorf("NodePos names file %q, want %q: a node carries a line and a column, and the file is the reader's",
					got.File, buildFile)
			}
		})
	}
}

func builtAt(line, col int) yamlutil.Pos {
	return yamlutil.Pos{File: buildFile, Line: line, Col: col}
}
