package yamlutil

import (
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"github.com/kirg0/glci/internal/model"
)

type OriginSink interface {
	Record(path string, o model.Origin)
}

type Step struct {
	key   string
	index int
	isKey bool
}

func Key(name string) Step {
	return Step{key: name, isKey: true}
}

func Index(i int) Step {
	return Step{index: i}
}

type Path []Step

func (p Path) Child(s Step) Path {
	out := make(Path, len(p)+1)
	copy(out, p)
	out[len(p)] = s

	return out
}

func (p Path) String() string {
	var b strings.Builder
	for _, s := range p {
		if !s.isKey {
			b.WriteByte('[')
			b.WriteString(strconv.Itoa(s.index))
			b.WriteByte(']')

			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(s.key)
	}

	return b.String()
}

type MergeMode int

const (
	MergeOver MergeMode = iota
	MergeUnder
)

func (m MergeMode) String() string {
	switch m {
	case MergeOver:
		return "over"
	case MergeUnder:
		return "under"
	default:
		return "unknown"
	}
}

type PathError struct {
	Path string
	At   string
	Pos  Pos
	Msg  string
}

func (e *PathError) Error() string {
	var b strings.Builder
	b.WriteString(e.Path)
	b.WriteString(": ")
	b.WriteString(e.Msg)
	if e.At != "" {
		b.WriteString(" at ")
		b.WriteString(e.At)
	}
	if pos := e.Pos.String(); pos != "" {
		b.WriteString(" (")
		b.WriteString(pos)
		b.WriteByte(')')
	}

	return b.String()
}

type Tree struct {
	file string
	root Node
	sink OriginSink
}

func NewTree(file string, root Node, sink OriginSink) *Tree {
	return &Tree{file: file, root: wrapMappings(root), sink: sink}
}

func (t *Tree) File() string {
	return t.file
}

func (t *Tree) Root() Node {
	return t.root
}

func (t *Tree) At(path Path) (Node, bool) {
	s, _, err := t.slotAt(path, model.Origin{}, false, Pos{})
	if err != nil {
		return nil, false
	}
	n := s.get()

	return n, n != nil
}

func (t *Tree) Set(path Path, n Node, o model.Origin) error {
	return t.SetAt(path, n, o, Pos{})
}

func (t *Tree) SetAt(path Path, n Node, o model.Origin, key Pos) error {
	planted, err := t.plant(path, n, o, key)
	if err != nil {
		return err
	}
	t.record(path, planted, o)

	return nil
}

func (t *Tree) SetSequence(path Path, n Node, o model.Origin, origins []model.Origin) error {
	seq, isSequence := asSequence(n)
	if !isSequence {
		return &PathError{Path: path.String(), Pos: NodePos(t.file, n), Msg: "not a sequence"}
	}
	if len(seq.Values) != len(origins) {
		return &PathError{
			Path: path.String(),
			Pos:  NodePos(t.file, n),
			Msg:  "sequence of " + strconv.Itoa(len(seq.Values)) + " items given " + strconv.Itoa(len(origins)) + " origins",
		}
	}

	planted, err := t.plant(path, n, o, Pos{})
	if err != nil {
		return err
	}

	if items, ok := asSequence(planted); ok && t.sink != nil {
		t.sink.Record(path.String(), originAt(o, planted))
		for i, item := range items.Values {
			t.record(path.Child(Index(i)), item, origins[i])
		}
	}

	return nil
}

func (t *Tree) plant(path Path, n Node, o model.Origin, key Pos) (Node, error) {
	s, created, err := t.slotAt(path, o, true, key)
	if err != nil {
		return nil, err
	}

	planted := prepare(n)
	s.set(planted)
	t.recordAll(created, o)

	return planted, nil
}

func (t *Tree) Merge(path Path, src Node, o model.Origin, mode MergeMode) error {
	if src == nil {
		return nil
	}

	s, created, err := t.slotAt(path, o, true, Pos{})
	if err != nil {
		return err
	}

	merged, replaced := t.mergeInto(path, s.get(), src, o, mode)
	s.set(merged)
	if replaced {
		t.record(path, merged, o)
	}
	t.recordAll(created, o)

	return nil
}

func (t *Tree) mergeInto(path Path, dst, src Node, o model.Origin, mode MergeMode) (Node, bool) {
	if src == nil {
		return dst, false
	}

	dstMap, intoMapping := asMapping(dst)
	srcMap, fromMapping := asMapping(src)
	if intoMapping && fromMapping {
		t.mergeMapping(path, dstMap, srcMap, o, mode)

		return dst, false
	}

	if dst == nil || mode == MergeOver {
		return prepare(src), true
	}

	return dst, false
}

func (t *Tree) mergeMapping(path Path, dst, src *ast.MappingNode, o model.Origin, mode MergeMode) {
	index := make(keySlots, len(dst.Values))
	for i, entry := range dst.Values {
		if entry != nil && entry.Key != nil {
			index.put(entry.Key, i)
		}
	}

	for _, entry := range src.Values {
		if entry == nil || entry.Key == nil {
			continue
		}
		if at, found := index.find(entry.Key); found {
			existing := dst.Values[at]
			child := path.Child(Key(keyText(existing.Key)))
			if keepsKey(existing.Key, entry.Key) {
				continue
			}
			if keepsKey(entry.Key, existing.Key) {
				planted := prepareEntry(entry)
				existing.Key, existing.Value = planted.Key, planted.Value
				t.recordEntry(child, planted.Key, planted.Value, o)

				continue
			}
			merged, replaced := t.mergeInto(child, existing.Value, entry.Value, o, mode)
			existing.Value = merged
			if replaced {
				t.recordEntry(child, entry.Key, merged, o)
			}

			continue
		}

		planted := prepareEntry(entry)
		index.put(entry.Key, len(dst.Values))
		dst.Values = append(dst.Values, planted)
		t.recordEntry(path.Child(Key(keyText(entry.Key))), planted.Key, planted.Value, o)
	}
}

type slot struct {
	get func() Node
	set func(Node)
}

func (t *Tree) slotAt(path Path, o model.Origin, create bool, key Pos) (slot, []Path, error) {
	cur := slot{
		get: func() Node { return t.root },
		set: func(n Node) { t.root = n },
	}

	var created []Path
	for i, step := range path {
		here := path[:i]
		container := cur.get()

		if isEmpty(container) {
			if !create {
				return slot{}, nil, &PathError{
					Path: path.String(),
					At:   here.String(),
					Pos:  NodePos(t.file, container),
					Msg:  "nothing is there",
				}
			}
			if !step.isKey {
				return slot{}, nil, &PathError{
					Path: path.String(),
					At:   here.String(),
					Pos:  NodePos(t.file, container),
					Msg:  "no sequence to index",
				}
			}
			container = ast.Mapping(syntheticToken(step.key, o.Position), false)
			cur.set(container)
			created = append(created, here)
		}

		at := NodePos(t.file, container)
		if i == len(path)-1 && key.Line != 0 {
			at = key
		}
		next, err := t.step(path, here, container, step, at)
		if err != nil {
			return slot{}, nil, err
		}
		cur = next
	}

	return cur, created, nil
}

func (t *Tree) step(path, here Path, container Node, s Step, keyAt Pos) (slot, error) {
	fail := func(msg string) (slot, error) {
		return slot{}, &PathError{
			Path: path.String(),
			At:   here.String(),
			Pos:  NodePos(t.file, container),
			Msg:  msg,
		}
	}

	if !s.isKey {
		seq, ok := asSequence(container)
		if !ok {
			return fail("not a sequence")
		}
		if s.index < 0 || s.index >= len(seq.Values) {
			return fail("index " + strconv.Itoa(s.index) + " is outside a sequence of " +
				strconv.Itoa(len(seq.Values)))
		}

		return slot{
			get: func() Node { return seq.Values[s.index] },
			set: func(n Node) {
				seq.Values[s.index] = n
				// Entries mirrors Values and is not kept in step
				seq.Entries = nil
			},
		}, nil
	}

	mapping, ok := asMapping(container)
	if !ok {
		return fail("not a mapping")
	}
	for _, entry := range mapping.Values {
		if entry == nil || entry.Key == nil || keyText(entry.Key) != s.key {
			continue
		}

		return slot{
			get: func() Node { return entry.Value },
			set: func(n Node) { entry.Value = n },
		}, nil
	}

	return slot{
		get: func() Node { return nil },
		set: func(n Node) {
			tk := syntheticToken(s.key, keyAt.origin())
			mapping.Values = append(mapping.Values, ast.MappingValue(tk, ast.String(tk), n))
		},
	}, nil
}

func (t *Tree) record(path Path, n Node, o model.Origin) {
	if t.sink == nil {
		return
	}

	t.sink.Record(path.String(), originAt(o, n))
	t.recordChildren(path, n, o)
}

func (t *Tree) recordEntry(path Path, key, value Node, o model.Origin) {
	if t.sink == nil {
		return
	}

	t.sink.Record(path.String(), originAt(o, key))
	t.recordChildren(path, value, o)
}

func (t *Tree) recordChildren(path Path, n Node, o model.Origin) {
	switch v := unwrap(n).(type) {
	case *ast.MappingNode:
		for _, entry := range v.Values {
			if entry == nil || entry.Key == nil {
				continue
			}
			child := path.Child(Key(keyText(entry.Key)))
			t.sink.Record(child.String(), originAt(o, entry.Key))
			t.recordChildren(child, entry.Value, o)
		}
	case *ast.SequenceNode:
		for i, item := range v.Values {
			child := path.Child(Index(i))
			t.sink.Record(child.String(), originAt(o, item))
			t.recordChildren(child, item, o)
		}
	}
}

func (t *Tree) recordAll(paths []Path, o model.Origin) {
	if t.sink == nil {
		return
	}
	for _, p := range paths {
		t.sink.Record(p.String(), o)
	}
}

func originAt(o model.Origin, n Node) model.Origin {
	p := NodePos(o.Position.File, n)
	if p.Line == 0 {
		return o
	}

	return model.Origin{Kind: o.Kind, Position: model.Position{File: p.File, Line: p.Line, Col: p.Col}}
}

func (p Pos) origin() model.Position {
	return model.Position{File: p.File, Line: p.Line, Col: p.Col}
}

func WithoutKey(n Node, key string) Node {
	m, isMapping := asMapping(n)
	if !isMapping {
		return n
	}

	kept := make([]*ast.MappingValueNode, 0, len(m.Values))
	changed := false
	for _, entry := range m.Values {
		if entry == nil || entry.Key == nil {
			changed = true

			continue
		}
		if keyText(entry.Key) == key {
			changed = true

			continue
		}
		kept = append(kept, prepareEntry(entry))
	}
	if !changed {
		return n
	}

	return ast.Mapping(m.GetToken(), m.IsFlowStyle, kept...)
}

func DeepCopy(n Node) Node {
	return copyNode(n, nil)
}

func prepare(n Node) Node {
	return wrapMappings(DeepCopy(n))
}

func prepareEntry(e *ast.MappingValueNode) *ast.MappingValueNode {
	cp, ok := DeepCopy(e).(*ast.MappingValueNode)
	if !ok {
		return e
	}
	cp.Value = wrapMappings(cp.Value)

	return cp
}

func wrapMappings(n Node) Node {
	switch v := n.(type) {
	case *ast.MappingValueNode:
		v.Value = wrapMappings(v.Value)

		return ast.Mapping(v.GetToken(), false, v)
	case *ast.MappingNode:
		for _, entry := range v.Values {
			if entry != nil {
				entry.Value = wrapMappings(entry.Value)
			}
		}
	case *ast.SequenceNode:
		for i, item := range v.Values {
			v.Values[i] = wrapMappings(item)
		}
		// Entries mirrors Values and is not kept in step
		v.Entries = nil
	case *ast.AnchorNode:
		v.Value = wrapMappings(v.Value)
	case *ast.TagNode:
		v.Value = wrapMappings(v.Value)
	}

	return n
}

func asMapping(n Node) (*ast.MappingNode, bool) {
	switch v := unwrap(n).(type) {
	case *ast.MappingNode:
		return v, true
	case *ast.MappingValueNode:
		return ast.Mapping(v.GetToken(), false, v), true
	default:
		return nil, false
	}
}

func asSequence(n Node) (*ast.SequenceNode, bool) {
	v, ok := unwrap(n).(*ast.SequenceNode)

	return v, ok
}

func unwrap(n Node) Node {
	for {
		switch v := n.(type) {
		case *ast.AnchorNode:
			n = v.Value
		case *ast.TagNode:
			n = v.Value
		default:
			return n
		}
	}
}

func isEmpty(n Node) bool {
	if n == nil {
		return true
	}
	_, null := unwrap(n).(*ast.NullNode)

	return null
}

func syntheticToken(text string, at model.Position) *token.Token {
	return token.String(text, text, &token.Position{Line: at.Line, Column: at.Col})
}
