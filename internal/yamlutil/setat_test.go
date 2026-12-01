package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/yamlutil"
)

const setAtSource = "variables:\n" +
	"  G: global\n" +
	"build:\n" +
	"  variables:\n" +
	"    OWN: own\n" +
	"  script: [make]\n" +
	"bare:\n" +
	"  script: [make]\n"

type setAtRun struct {
	err     error
	value   string
	entries map[string]yamlutil.Pos
	calls   []call
}

func runSetAt(t *testing.T, path yamlutil.Path, key *yamlutil.Pos) setAtRun {
	t.Helper()

	tree, rec := treeOf(t, ".gitlab-ci.yml", setAtSource)
	g, ok := tree.At(keys("variables", "G"))
	if !ok {
		t.Fatalf("the fixture has no variables.G")
	}
	o := model.Origin{Kind: model.OriginGlobal, Position: model.Position{File: ".gitlab-ci.yml"}}
	var out setAtRun
	if key == nil {
		out.err = tree.Set(path, g, o)
	} else {
		out.err = tree.SetAt(path, g, o, *key)
	}
	out.value, _ = yamlutil.Scalar(func() yamlutil.Node { n, _ := tree.At(path); return n }())
	out.entries = map[string]yamlutil.Pos{}
	for i := 1; i < len(path); i++ {
		parent, _ := tree.At(path[:i])
		entries, _ := yamlutil.Mapping(".gitlab-ci.yml", parent)
		for _, e := range entries {
			out.entries[path[:i].String()+"."+e.Key] = e.Pos
		}
	}
	out.calls = rec.calls

	return out
}

func pointsInSetAt(pos yamlutil.Pos) string {
	lines := strings.Split(setAtSource, "\n")
	if pos.Line < 1 || pos.Line > len(lines) || pos.Col < 1 || pos.Col > len(lines[pos.Line-1])+1 {
		return ""
	}

	return lines[pos.Line-1][pos.Col-1:]
}

func TestSetAtPlacesTheLastKey(t *testing.T) {
	t.Parallel()

	globalKey := yamlutil.Pos{File: ".gitlab-ci.yml", Line: 2, Col: 3}
	if got := pointsInSetAt(globalKey); got != "G: global" {
		t.Fatalf("the key position of the rows points at %q, want the key G of the global", got)
	}

	tests := []struct {
		name string
		path yamlutil.Path
		key  yamlutil.Pos
		why  string
	}{
		{
			name: "into a mapping that is there",
			path: keys("build", "variables", "G"),
			key:  globalKey,
			why:  "phase 7 sets an inherited global into the variables a job wrote; the key stands where the global was written",
		},
		{
			name: "into a mapping created on the way",
			path: keys("bare", "variables", "G"),
			key:  globalKey,
			why:  "a job with no variables gets the mapping created; the last key stands at the given position",
		},
		{
			name: "no line into a mapping that is there",
			path: keys("build", "variables", "G"),
			why:  "a key position with line 0 is no position; SetAt is Set",
		},
		{
			name: "no line into a mapping created on the way",
			path: keys("bare", "variables", "G"),
			why:  "a key position with line 0 is no position; SetAt is Set",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runSetAt(t, tc.path, &tc.key)
			set := runSetAt(t, tc.path, nil)
			if got.err != nil || set.err != nil {
				t.Fatalf("SetAt = %v, Set = %v; want both planted", got.err, set.err)
			}
			if got.value != "global" {
				t.Errorf("At(%s) = %q, want the planted value global", tc.path, got.value)
			}

			last := tc.path.String()
			if tc.key.Line != 0 {
				if pos := got.entries[last]; pos != tc.key {
					t.Errorf("the key %s stands at %s (%q), want %s", last, pos, pointsInSetAt(pos), tc.key)
				}
				delete(got.entries, last)
				delete(set.entries, last)
			}
			if diff := cmp.Diff(set.entries, got.entries); diff != "" {
				t.Errorf("keys along the path, SetAt against Set (-Set +SetAt); SetAt places the last key only:\n%s", diff)
			}

			if diff := cmp.Diff(set.calls, got.calls, cmp.AllowUnexported(call{})); diff != "" {
				t.Errorf("recorded origins, SetAt against Set (-Set +SetAt); the origin comes from the value, not from the key:\n%s", diff)
			}
			var origin model.Origin
			for _, c := range got.calls {
				if c.path == last {
					origin = c.origin
				}
			}
			p := origin.Position
			if at := pointsInSetAt(yamlutil.Pos{File: p.File, Line: p.Line, Col: p.Col}); origin.Kind != model.OriginGlobal || at != "global" {
				t.Errorf("origin of %s = %s at %d:%d (%q), want %s at the value global", last, origin.Kind, p.Line, p.Col, at, model.OriginGlobal)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}
