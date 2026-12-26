package yamlutil

import (
	"github.com/goccy/go-yaml/ast"
)

type Entry struct {
	Key     string
	Pos     Pos
	Value   Node
	Kind    KeyKind
	KeyNode Node
}

type KeyKind uint8

const (
	KeyString KeyKind = iota
	KeyNull
	KeyBool
	KeyNumber
	KeyCollection
)

// How the server addresses an entry under a sequence or a mapping: the key goes into Array#join of the location
func (e Entry) CollectionName() (name string, empty bool) {
	switch v := e.KeyNode.(type) {
	case *ast.SequenceNode:
		empty = len(v.Values) == 0
	case *ast.MappingNode:
		empty = len(v.Values) == 0
	}

	return joinNode(e.KeyNode), empty
}

func keyKind(k Node) KeyKind {
	switch v := k.(type) {
	case *ast.NullNode:
		return KeyNull
	case *ast.BoolNode:
		return KeyBool
	case *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		return KeyNumber
	case *ast.AnchorNode:
		return keyKind(v.Value)
	case *ast.TagNode:
		if tagName(v) == "!!str" {
			return KeyString
		}

		return keyKind(v.Value)
	case *collectionKey:
		return KeyCollection
	case *ast.MappingKeyNode:
		if _, isKey := collectionOfKey(v); isKey {
			return KeyCollection
		}

		return KeyString
	default:
		return KeyString
	}
}

func keyNode(k ast.MapKeyNode) Node {
	switch v := k.(type) {
	case *collectionKey:
		return v.Value
	case *ast.MappingKeyNode:
		return v.Value
	}

	return k
}

func Mapping(file string, n Node) ([]Entry, bool) {
	switch v := n.(type) {
	case *ast.MappingNode:
		out := make([]Entry, 0, len(v.Values))
		for _, entry := range v.Values {
			if entry == nil || entry.Key == nil {
				continue
			}
			out = append(out, Entry{
				Key:     keyText(entry.Key),
				Pos:     tokenPos(file, entry.Key.GetToken()),
				Value:   entry.Value,
				Kind:    keyKind(entry.Key),
				KeyNode: keyNode(entry.Key),
			})
		}

		return out, true
	case *ast.MappingValueNode:
		if v.Key == nil {
			return nil, true
		}

		return []Entry{{
			Key:     keyText(v.Key),
			Pos:     tokenPos(file, v.Key.GetToken()),
			Value:   v.Value,
			Kind:    keyKind(v.Key),
			KeyNode: keyNode(v.Key),
		}}, true
	case *ast.AnchorNode:
		return Mapping(file, v.Value)
	case *ast.TagNode:
		return Mapping(file, v.Value)
	default:
		return nil, false
	}
}

func Sequence(n Node) ([]Node, bool) {
	switch v := n.(type) {
	case *ast.SequenceNode:
		return v.Values, true
	case *ast.AnchorNode:
		return Sequence(v.Value)
	case *ast.TagNode:
		return Sequence(v.Value)
	default:
		return nil, false
	}
}

func Scalar(n Node) (string, bool) {
	switch v := n.(type) {
	case *ast.StringNode:
		return v.Value, true
	case *ast.NullNode:
		return "", true
	case *ast.AnchorNode:
		return Scalar(v.Value)
	case *ast.TagNode:
		return Scalar(v.Value)
	case ast.ScalarNode:
		return n.String(), true
	default:
		return "", false
	}
}

func Tag(n Node) (string, Node, bool) {
	switch v := n.(type) {
	case *ast.TagNode:
		if v.Start == nil {
			return "", v.Value, true
		}

		return v.Start.Value, v.Value, true
	case *ast.AnchorNode:
		return Tag(v.Value)
	default:
		return "", nil, false
	}
}

func NodePos(file string, n Node) Pos {
	if n == nil {
		return Pos{File: file}
	}

	return tokenPos(file, n.GetToken())
}

func Value(n Node) (any, bool) {
	switch v := n.(type) {
	case nil:
		return nil, false
	case *ast.LiteralNode:
		// GetValue of a block scalar returns its header too ("|\n  text")
		if v.Value == nil {
			return "", true
		}

		return v.Value.Value, true
	case *ast.AnchorNode:
		return Value(v.Value)
	case *ast.TagNode:
		return Value(v.Value)
	case *ast.SequenceNode:
		out := make([]any, 0, len(v.Values))
		for _, item := range v.Values {
			value, ok := Value(item)
			if !ok {
				return nil, false
			}
			out = append(out, value)
		}

		return out, true
	case *ast.MappingNode, *ast.MappingValueNode:
		entries, _ := Mapping("", n)
		out := make(map[string]any, len(entries))
		for _, entry := range entries {
			value, ok := Value(entry.Value)
			if !ok {
				return nil, false
			}
			out[entry.Key] = value
		}

		return out, true
	case ast.ScalarNode:
		return v.GetValue(), true
	default:
		return nil, false
	}
}
