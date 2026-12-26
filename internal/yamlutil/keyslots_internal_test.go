package yamlutil

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml/ast"
)

//nolint:paralleltest // testing.AllocsPerRun counts the allocations of the whole process
func TestALookupOfALongKeyDoesNotPrintItAgain(t *testing.T) {
	res, diags := Parse("t.yml", []byte("? {a: "+strings.Repeat("x", 100_000)+", b: 1}\n: v\n"))
	if !diags.IsEmpty() {
		t.Fatalf("Parse = %v", diags)
	}
	entry, isEntry := copyNode(res.Body.(*ast.MappingNode).Values[0], nil).(*ast.MappingValueNode)
	if !isEntry {
		t.Fatal("the copy of an entry is not an entry")
	}
	other, _ := Parse("t.yml", []byte("? {b: 1, a: x}\n: v\n"))
	slots := keySlots{}
	slots.put(other.Body.(*ast.MappingNode).Values[0].Key, 0)

	if allocs := testing.AllocsPerRun(10, func() {
		slots.find(entry.Key)
		slots.put(entry.Key, 1)
	}); allocs > 1 {
		t.Errorf("a lookup allocates %.0f times, want the text printed once with the key", allocs)
	}
}
