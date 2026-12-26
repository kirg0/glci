package yamlutil

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
)

type TextEntry struct {
	Key    string
	Value  string
	Scalar bool
}

// Bypasses the Psych reading of [Parse]: for settings files, never for a pipeline (tail 113)
func TextMapping(src []byte) ([]TextEntry, bool) {
	f, err := parser.ParseBytes(trimBOM(src), 0, parser.AllowDuplicateMapKey())
	if err != nil {
		return nil, false
	}
	body, err := singleBody("", f)
	if err != nil {
		return nil, false
	}
	if _, found := collectionKeyIn(body); found {
		return nil, false
	}
	var entries []*ast.MappingValueNode
	switch v := unwrap(body).(type) {
	case nil, *ast.NullNode:
		return nil, true
	case *ast.MappingNode:
		entries = v.Values
	case *ast.MappingValueNode:
		entries = []*ast.MappingValueNode{v}
	default:
		return nil, false
	}

	out := make([]TextEntry, 0, len(entries))
	for _, e := range entries {
		value, scalar := scalarText(e.Value)
		out = append(out, TextEntry{Key: keyText(e.Key), Value: value, Scalar: scalar})
	}

	return out, true
}

func scalarText(n ast.Node) (string, bool) {
	switch v := unwrap(n).(type) {
	case nil, *ast.NullNode:
		return "", true
	case *ast.StringNode:
		return v.Value, true
	case *ast.LiteralNode:
		if v.Value == nil {
			return "", true
		}

		return v.Value.Value, true
	case *ast.AliasNode:
		return "", false
	case ast.ScalarNode:
		if tk := v.GetToken(); tk != nil {
			return tk.Value, true
		}

		return v.String(), true
	default:
		return "", false
	}
}
