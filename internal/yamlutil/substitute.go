package yamlutil

import (
	"fmt"
	"math/big"
	"strconv"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

func MapScalars(file string, n Node, fn func(text string, pos Pos, key bool) (any, bool)) Node {
	if n == nil {
		return nil
	}

	switch v := n.(type) {
	case *ast.MappingNode:
		for _, entry := range v.Values {
			mapEntry(file, entry, fn)
		}

		return v

	case *ast.MappingValueNode:
		mapEntry(file, v, fn)

		return v

	case *ast.SequenceNode:
		for i, item := range v.Values {
			v.Values[i] = MapScalars(file, item, fn)
		}
		// Entries mirrors Values and is not kept in step
		v.Entries = nil

		return v

	case *ast.TagNode:
		v.Value = MapScalars(file, v.Value, fn)

		return v

	case *ast.AnchorNode:
		v.Value = MapScalars(file, v.Value, fn)

		return v
	}

	return mapScalar(file, n, fn, false)
}

func mapEntry(file string, entry *ast.MappingValueNode, fn func(text string, pos Pos, key bool) (any, bool)) {
	if replaced, ok := mapScalar(file, entry.Key, fn, true).(ast.MapKeyNode); ok {
		entry.Key = replaced
	}
	entry.Value = MapScalars(file, entry.Value, fn)
}

func mapScalar(file string, n Node, fn func(text string, pos Pos, key bool) (any, bool), key bool) Node {
	var text string
	switch v := n.(type) {
	case *ast.StringNode:
		text = v.Value
	case *ast.LiteralNode:
		// GetValue of a block scalar returns its header too ("|\n  text")
		if v.Value != nil {
			text = v.Value.Value
		}
	default:
		return n
	}

	at := NodePos(file, n)
	value, replace := fn(text, at, key)
	if !replace {
		return n
	}
	if key {
		return nodeOf(keyOf(value), at)
	}

	return nodeOf(value, at)
}

func keyOf(value any) string {
	if text, isString := value.(string); isString {
		return text
	}

	return fmt.Sprint(value)
}

func nodeOf(value any, at Pos) Node {
	pos := &token.Position{Line: at.Line, Column: at.Col}
	switch v := value.(type) {
	case nil:
		return stringNode("", pos)
	case string:
		return stringNode(v, pos)
	case bool:
		return ast.Bool(token.New(strconv.FormatBool(v), strconv.FormatBool(v), pos))
	case int64:
		return numberNode(strconv.FormatInt(v, 10), pos)
	case uint64:
		return numberNode(strconv.FormatUint(v, 10), pos)
	case *big.Int:
		return bigNode(v, at)
	case float64:
		return numberNode(formatFloat(v), pos)
	case []any:
		seq := ast.Sequence(token.SequenceEntry("-", pos), false)
		for _, item := range v {
			seq.Values = append(seq.Values, nodeOf(item, at))
		}

		return seq
	default:
		return stringNode(fmt.Sprint(v), pos)
	}
}

func stringNode(text string, pos *token.Position) Node {
	if text == "" || token.New(text, text, pos).Type != token.StringType {
		return ast.String(token.SingleQuote(text, "'"+text+"'", pos))
	}

	return ast.String(token.String(text, text, pos))
}

func numberNode(text string, pos *token.Position) Node {
	tk := token.New(text, text, pos)
	if tk.Type == token.FloatType {
		return ast.Float(tk)
	}

	return ast.Integer(tk)
}

func bigNode(v *big.Int, at Pos) Node {
	return integerNode(syntheticToken(v.String(), at.origin()), v)
}

func formatFloat(v float64) string {
	if whole := int64(v); float64(whole) == v {
		return strconv.FormatInt(whole, 10)
	}

	return strconv.FormatFloat(v, 'g', -1, 64)
}
