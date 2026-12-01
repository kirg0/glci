package yamlutil_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/yamlutil"
)

func TestDecodeNamesTheDottedPathOfADuplicate(t *testing.T) {
	t.Parallel()

	src := []byte("top: 1\n" +
		"top: 2\n" +
		"template:\n" +
		"  fixtures:\n" +
		"    - path: a\n" +
		"    - path: b\n" +
		"      variables:\n" +
		"        A: x\n" +
		"        OFF: y\n" +
		"        A: z\n" +
		"        No: w\n")
	var out map[string]any
	d, err := yamlutil.Decode("config.yml", src, &out)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	type dupe struct {
		Path string
		Line int
		Col  int
	}
	var got []dupe
	for _, e := range d.Dupes {
		got = append(got, dupe{e.Path, e.Pos.Line, e.Pos.Col})
	}
	want := []dupe{
		{Path: "top", Line: 1, Col: 1},
		{Path: "template.fixtures[1].variables.A", Line: 8, Col: 9},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("duplicates (-want +got):\n%s", diff)
	}
	if p := d.Pos("template.fixtures[1].variables.A"); p.Line == 0 {
		t.Error("Pos of the path a duplicate names is the zero Pos, want the key: the two must agree on the form")
	}
	for _, e := range d.Unknown {
		if e.Path != "" {
			t.Errorf("unknown key %q carries Path %q, want empty", e.Msg, e.Path)
		}
	}
}
