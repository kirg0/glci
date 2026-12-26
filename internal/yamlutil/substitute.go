package yamlutil

import (
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"github.com/kirg0/glci/internal/errs"
)

type ScalarFunc func(text string, pos Pos, key bool) (any, bool)

const (
	inputNodeBudget = 500_000
	inputTextBudget = 64 << 20
	textInputBudget = "interpolation puts more than 500000 values of arrays and mappings into the configuration"
)

// Interpolation::Config::MAX_NODE_SIZE, v18.11.0-ee
const (
	maxNodeSize      = 1024 * 1024
	textNodeTooLarge = "config node too large"
)

// The server counts no node it puts in place of a block, so the bound on them is glci's own
type InputBudget struct {
	Values    int
	TextBytes int
	KeyBytes  int

	keyNodes  int
	exhausted bool
}

func NewInputBudget() *InputBudget {
	return &InputBudget{Values: inputNodeBudget, TextBytes: inputTextBudget, KeyBytes: keyTextBudget}
}

func (b *InputBudget) Exhausted() bool {
	return b.exhausted
}

func (b *InputBudget) TakeText(size int) bool {
	if size > b.TextBytes {
		b.exhausted = true
	}
	if b.exhausted {
		return false
	}
	b.TextBytes -= size

	return true
}

func MapScalars(file string, n Node, budget *InputBudget, fn ScalarFunc) (Node, errs.List) {
	m := &scalarMapper{file: file, fn: fn, budget: budget}
	out := m.node(n)

	return out, m.diags
}

type scalarMapper struct {
	file     string
	fn       ScalarFunc
	budget   *InputBudget
	diags    errs.List
	replaced int
	tooLarge bool
	integers map[*big.Int]Node
}

func (m *scalarMapper) node(n Node) Node {
	switch v := n.(type) {
	case nil:
		return nil
	case *ast.MappingNode:
		for _, entry := range v.Values {
			m.entry(entry)
		}

		return v
	case *ast.MappingValueNode:
		m.entry(v)

		return v
	case *ast.SequenceNode:
		m.sequence(v)

		return v
	case *ast.TagNode:
		if tagOf(v) != referenceTag {
			v.Value = m.node(v.Value)
		}

		return v
	case *ast.AnchorNode:
		v.Value = m.node(v.Value)

		return v
	}
	out, _ := m.scalar(n, false)

	return out
}

// Interpolation::Config#recursive_replace_array: an array put in place of a text joins the sequence around it, one level deep
func (m *scalarMapper) sequence(seq *ast.SequenceNode) {
	out := make([]Node, 0, len(seq.Values))
	for _, item := range seq.Values {
		var mapped Node
		isText := false
		switch item.(type) {
		case *ast.StringNode, *ast.LiteralNode:
			mapped, isText = m.scalar(item, false)
		default:
			mapped = m.node(item)
		}
		if list, isList := mapped.(*ast.SequenceNode); isList && isText {
			out = append(out, list.Values...)
		} else {
			out = append(out, mapped)
		}
	}
	seq.Values = out
	// Entries mirrors Values and is not kept in step
	seq.Entries = nil
}

func (m *scalarMapper) entry(entry *ast.MappingValueNode) {
	if collection, isKey := collectionOfKey(entry.Key); isKey {
		before := m.replaced
		mapped := m.node(collection)
		if m.replaced > before {
			m.collectionKey(entry, mapped)
		}
	} else if replaced, ok := m.scalar(entry.Key, true); ok {
		if key, isKey := replaced.(ast.MapKeyNode); isKey {
			entry.Key = key
		}
	}
	entry.Value = m.node(entry.Value)
}

func (m *scalarMapper) collectionKey(entry *ast.MappingValueNode, mapped Node) {
	at := entry.Key.GetToken()
	text, fits := inspectNode(mapped, m.budget.KeyBytes)
	if !fits {
		m.exhaust("cfg.yaml", tokenPos(m.file, at), textKeyBudget)
	}
	m.budget.KeyBytes = max(0, m.budget.KeyBytes-len(text))
	entry.Key = newCollectionKey(mapped, text, fits, at)
}

func (m *scalarMapper) exhaust(code string, at Pos, text string) {
	if !m.budget.exhausted {
		m.budget.exhausted = true
		m.diags.Add(errs.New(code, position(at), text))
	}
}

func (m *scalarMapper) scalar(n Node, key bool) (Node, bool) {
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
		return n, false
	}

	at := NodePos(m.file, n)
	if len(text) > maxNodeSize && !symbolWithin(n) {
		if !m.tooLarge {
			m.tooLarge = true
			m.diags.Add(errs.New("cfg.interp", position(at), textNodeTooLarge))
		}

		return n, false
	}
	value, replace := m.fn(text, at, key)
	if !replace {
		return n, false
	}
	m.replaced++
	if key {
		return m.nodeOf(keyOf(value), at), true
	}
	values := countValues(value, 0, m.budget.Values)
	if values > m.budget.Values {
		m.exhaust("cfg.interp", at, textInputBudget)
	}
	if m.budget.exhausted {
		return n, false
	}
	m.budget.Values -= values

	return m.nodeOf(value, at), true
}

func symbolWithin(n Node) bool {
	s, isString := n.(*ast.StringNode)
	if !isString {
		return false
	}
	name, isSymbol := symbolName(s)

	return isSymbol && len(name) <= maxNodeSize
}

func countValues(value any, seen, limit int) int {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if seen > limit {
				break
			}
			seen = countValues(item, seen+1, limit)
		}
	case map[string]any:
		for _, item := range v {
			if seen > limit {
				break
			}
			seen = countValues(item, seen+1, limit)
		}
	}

	return seen
}

func keyOf(value any) string {
	if text, isString := value.(string); isString {
		return text
	}

	return fmt.Sprint(value)
}

func (m *scalarMapper) nodeOf(value any, at Pos) Node {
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
		return m.bigNode(v, at)
	case float64:
		return numberNode(formatFloat(v), pos)
	case []any:
		seq := ast.Sequence(token.SequenceEntry("-", pos), false)
		for _, item := range v {
			seq.Values = append(seq.Values, m.memberNode(item, at))
		}

		return seq
	case map[string]any:
		entries := make([]Entry, 0, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			entries = append(entries, Entry{Key: key, Pos: at, Value: m.memberNode(v[key], at)})
		}

		return MappingNode(entries, at)
	default:
		return stringNode(fmt.Sprint(v), pos)
	}
}

func (m *scalarMapper) memberNode(value any, at Pos) Node {
	if value == nil {
		return ValueNode(nil, at)
	}

	return m.nodeOf(value, at)
}

// token.New reads a text as a number to the end, and one long text may stand in many places
const longestSpelled = 64

func stringNode(text string, pos *token.Position) Node {
	switch {
	case len(text) > longestSpelled && text[0] != ':':
		return ast.String(token.DoubleQuote(text, text, pos))
	case text == "", len(text) <= longestSpelled && token.New(text, text, pos).Type != token.StringType:
		return ast.String(token.SingleQuote(text, text, pos))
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

// The value is one for every place it stands in, and its digits are printed once
func (m *scalarMapper) bigNode(v *big.Int, at Pos) Node {
	first, printed := m.integers[v]
	if !printed {
		if m.integers == nil {
			m.integers = map[*big.Int]Node{}
		}
		first = bigNode(v, at)
		m.integers[v] = first
	}

	return scalarAt(first, syntheticToken("", at.origin()))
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
