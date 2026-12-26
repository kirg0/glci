package yamlutil

import (
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

func StringNode(text string, at Pos) Node {
	return stringNode(text, &token.Position{Line: at.Line, Column: at.Col})
}

func SequenceNode(items []Node, at Pos) Node {
	seq := ast.Sequence(token.SequenceEntry("-", &token.Position{Line: at.Line, Column: at.Col}), false)
	seq.Values = append(seq.Values, items...)

	return seq
}

func MappingNode(entries []Entry, at Pos) Node {
	m := ast.Mapping(syntheticToken("", at.origin()), false)
	for _, entry := range entries {
		tk := syntheticToken(entry.Key, entry.Pos.origin())
		m.Values = append(m.Values, ast.MappingValue(tk, ast.String(tk), entry.Value))
	}

	return m
}

func BoolNode(b bool, at Pos) Node {
	text := strconv.FormatBool(b)

	return ast.Bool(token.New(text, text, &token.Position{Line: at.Line, Column: at.Col}))
}

func ValueNode(value any, at Pos) Node {
	pos := &token.Position{Line: at.Line, Column: at.Col}
	switch v := value.(type) {
	case nil:
		return ast.Null(token.New("null", "null", pos))
	case string:
		return StringNode(v, at)
	case bool:
		return BoolNode(v, at)
	case int:
		return numberNode(strconv.Itoa(v), pos)
	case int64:
		return numberNode(strconv.FormatInt(v, 10), pos)
	case uint64:
		return numberNode(strconv.FormatUint(v, 10), pos)
	case *big.Int:
		return bigNode(v, at)
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return StringNode(strconv.FormatFloat(v, 'g', -1, 64), at)
		}

		return numberNode(strconv.FormatFloat(v, 'g', -1, 64), pos)
	case []any:
		items := make([]Node, 0, len(v))
		for _, item := range v {
			items = append(items, ValueNode(item, at))
		}

		return SequenceNode(items, at)
	case map[string]any:
		entries := make([]Entry, 0, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			entries = append(entries, Entry{Key: key, Pos: at, Value: ValueNode(v[key], at)})
		}

		return MappingNode(entries, at)
	default:
		return StringNode(fmt.Sprint(v), at)
	}
}
