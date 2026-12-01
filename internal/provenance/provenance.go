package provenance

import (
	"maps"
	"slices"

	"github.com/kirg0/glci/internal/model"
)

type EntryWithKey struct {
	Key    string
	Origin model.Origin
}

type Builder struct {
	entries map[string]model.Origin
	order   []string
}

func NewBuilder() *Builder {
	return &Builder{entries: make(map[string]model.Origin)}
}

func (b *Builder) Record(path string, o model.Origin) {
	if _, seen := b.entries[path]; !seen {
		b.order = append(b.order, path)
	}
	b.entries[path] = o
}

func (b *Builder) Lookup(path string) (model.Origin, bool) {
	o, ok := b.entries[path]
	return o, ok
}

func (b *Builder) Has(path string) bool {
	_, ok := b.entries[path]
	return ok
}

func (b *Builder) Len() int {
	return len(b.entries)
}

func (b *Builder) Entries() []EntryWithKey {
	out := make([]EntryWithKey, 0, len(b.order))
	for _, path := range b.order {
		out = append(out, EntryWithKey{Key: path, Origin: b.entries[path]})
	}
	return out
}

func (b *Builder) Clone() *Builder {
	return &Builder{
		entries: maps.Clone(b.entries),
		order:   slices.Clone(b.order),
	}
}
