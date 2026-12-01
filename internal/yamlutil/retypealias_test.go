package yamlutil

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
)

type nestedList []nestedList

type nestedHolder struct {
	Any map[string]any `yaml:"any"`
	N   nestedList     `yaml:"n"`
}

func distinctSequences(n ast.Node, seen map[*ast.SequenceNode]bool) {
	switch v := n.(type) {
	case *ast.MappingNode:
		for _, e := range v.Values {
			distinctSequences(e, seen)
		}
	case *ast.MappingValueNode:
		distinctSequences(v.Value, seen)
	case *ast.AnchorNode:
		distinctSequences(v.Value, seen)
	case *ast.SequenceNode:
		if seen[v] {
			return
		}
		seen[v] = true
		for _, item := range v.Values {
			distinctSequences(item, seen)
		}
	}
}

func TestRetypeOfDoublingAliasesUnderAnyTerminates(t *testing.T) {
	t.Parallel()

	const levels = 30
	var src strings.Builder
	src.WriteString("any:\n  l0: &l0 [1.5]\n")
	for i := 1; i < levels; i++ {
		fmt.Fprintf(&src, "  l%d: &l%d [*l%d, *l%d]\n", i, i, i-1, i-1)
	}
	fmt.Fprintf(&src, "n: *l%d\n", levels-1)

	f, err := parser.ParseBytes([]byte(src.String()), 0)
	if err != nil {
		t.Fatal(err)
	}
	body, err := singleBody("doubling.yml", f)
	if err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		body ast.Node
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		d := &Decoded{keys: map[string]Pos{}, values: map[Pos]string{}}
		got, err := d.retype("doubling.yml", body, reflect.TypeOf(nestedHolder{}))
		done <- outcome{got, err}
	}()

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("retype: %v", got.err)
		}
		seen := map[*ast.SequenceNode]bool{}
		distinctSequences(got.body, seen)
		if limit := 2 * levels; len(seen) > limit {
			t.Errorf("the result holds %d distinct sequences, want at most %d: one copy per anchor and type", len(seen), limit)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("retype did not finish in 10s: a copy per alias use doubles with every level")
	}
}
