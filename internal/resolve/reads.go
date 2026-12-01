package resolve

import (
	"maps"
	"slices"

	"github.com/kiril/glci/internal/vars"
	"github.com/kiril/glci/internal/yamlutil"
)

// IncludeReads is what phase 3 took from the profile while building the include tree, SPEC §5.9.2
type IncludeReads struct {
	Variables []string
	// An include:rules exists: or changes: asks the commit or the diff of the profile
	Commit bool
}

func (f *fetcher) note(names ...string) {
	if len(names) == 0 {
		return
	}
	if f.reads == nil {
		f.reads = map[string]bool{}
	}
	for _, name := range names {
		f.reads[name] = true
	}
}

// Nil env is the empty set of a remote or template file, the same for every profile
func (f *fetcher) lookup(env ConfigVariables) vars.Lookup {
	c := env.get()
	if env == nil {
		return c.Value
	}

	return func(name string) (string, bool) {
		f.note(name)

		return c.Value(name)
	}
}

func (f *fetcher) includeReads() IncludeReads {
	return IncludeReads{Variables: slices.Sorted(maps.Keys(f.reads)), Commit: f.commit}
}

func (f *fetcher) noteRefs(file string, n yamlutil.Node, side vars.Side) {
	if items, ok := yamlutil.Sequence(n); ok {
		for _, item := range items {
			f.noteRefs(file, item, side)
		}

		return
	}
	if entries, ok := yamlutil.Mapping(file, n); ok {
		for _, e := range entries {
			f.noteRefs(file, e.Value, side)
		}

		return
	}
	text, ok := scalarText(n)
	if !ok {
		return
	}
	for _, ref := range vars.Refs(text, side) {
		f.note(ref.Name)
	}
}
