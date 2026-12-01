package schema_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/schema"
)

func newDict(t *testing.T) *schema.Dict {
	t.Helper()

	d := schema.New()
	if d == nil {
		t.Fatal("schema.New() returned nil; the dictionary is the subject of every test in this package")
	}
	if len(d.Keys()) == 0 {
		t.Fatal("schema.New() returned a dictionary with no entries; every test here would pass over nothing")
	}

	return d
}

func mustLookup(t *testing.T, d *schema.Dict, path string) *schema.Key {
	t.Helper()

	k, ok := d.Lookup(path)
	if !ok {
		t.Fatalf("Lookup(%q): the dictionary has no such entry", path)
	}
	if k == nil {
		t.Fatalf("Lookup(%q) reported the entry exists and returned nil", path)
	}

	return k
}

func mustVersion(t *testing.T, s string) gitlabver.Version {
	t.Helper()

	v, err := gitlabver.Parse(s)
	if err != nil {
		t.Fatalf("gitlabver.Parse(%q): %v; the test states this string as a version", s, err)
	}

	return v
}

func targetAt(t *testing.T, version string) gitlabver.Target {
	t.Helper()

	return gitlabver.Target{
		Version: mustVersion(t, version),
		Limits:  gitlabver.DefaultLimits(),
		Source:  gitlabver.SourceFlag,
	}
}

func versionComparer() cmp.Option {
	return cmp.Comparer(func(a, b gitlabver.Version) bool { return a.Equal(b) })
}

func dotted(section, name string) string {
	out := section

	for _, segment := range splitColons(name) {
		out += "." + segment
	}

	return out
}

func splitColons(name string) []string {
	var (
		out     []string
		current string
	)

	for _, r := range name {
		if r == ':' {
			out = append(out, current)
			current = ""

			continue
		}
		current += string(r)
	}

	return append(out, current)
}

// Root and Children, not Keys: comparing the two walks catches an entry missing from either
func walkTree(d *schema.Dict, visit func(parent, k *schema.Key)) {
	var descend func(parent, k *schema.Key)

	descend = func(parent, k *schema.Key) {
		visit(parent, k)
		for _, c := range k.Children {
			descend(k, c)
		}
	}

	for _, root := range d.Root() {
		descend(nil, root)
	}
}
