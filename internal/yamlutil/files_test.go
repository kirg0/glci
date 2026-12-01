package yamlutil_test

import (
	"testing"

	"github.com/kiril/glci/internal/yamlutil"
)

func TestFilesNameTheFileANodeWasParsedFrom(t *testing.T) {
	t.Parallel()

	included := nodeOf(t, "inc.yml", "a:\n  b: [1, 2]\n")
	root := nodeOf(t, "root.yml", "c: 3\n")
	files := yamlutil.NewFiles()
	files.Add("inc.yml", included)

	entries, ok := files.Mapping("root.yml", included)
	if !ok || len(entries) != 1 || entries[0].Pos.File != "inc.yml" {
		t.Fatalf("included entries = %+v, want one entry in inc.yml", entries)
	}
	inner, _ := files.Mapping("root.yml", entries[0].Value)
	items, _ := yamlutil.Sequence(inner[0].Value)
	if got := files.NodePos("root.yml", items[1]); got.File != "inc.yml" || got.Line != 2 {
		t.Errorf("nested item at %+v, want inc.yml line 2", got)
	}

	rootEntries, _ := files.Mapping("root.yml", root)
	if len(rootEntries) != 1 || rootEntries[0].Pos.File != "root.yml" {
		t.Errorf("a node never added = %+v, want the fallback root.yml", rootEntries)
	}

	var none *yamlutil.Files
	if got := none.Of(included, "root.yml"); got != "root.yml" {
		t.Errorf("nil Files names %q, want the fallback", got)
	}
}
