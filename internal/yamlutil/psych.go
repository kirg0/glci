package yamlutil

import (
	"regexp"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

var (
	trueLiteral  = regexp.MustCompile(`(?i)^(yes|true|on)$`)
	falseLiteral = regexp.MustCompile(`(?i)^(no|false|off)$`)

	psychSymbolDouble = regexp.MustCompile(`^:"(.*)"`)
	psychSymbolSingle = regexp.MustCompile(`^:'(.*)'`)
)

type psychReader struct {
	asWritten bool
	tags      tagRules
	anchors   map[string]anchored
	aliased   map[*ast.AliasNode]ast.Node
	refused   *refusal
	inKey     int
	budget    *InputBudget
}

// One long scalar and many short aliases to it, or a key inside a key inside a key: every copy names itself in paths and messages
const keyTextBudget = 8 << 20

const textKeyBudget = "sequences and mappings used as mapping keys hold too much text"

type anchored struct {
	node  ast.Node
	onKey bool
}

func resolveScalars(n ast.Node, asWritten bool, budget *InputBudget) (ast.Node, *refusal) {
	r := psychReader{asWritten: asWritten, budget: budget, tags: psychTags(), anchors: map[string]anchored{}, aliased: map[*ast.AliasNode]ast.Node{}}
	out := r.node(n)

	return out, r.refused
}

func (r *psychReader) refuse(why refusal) {
	if r.refused == nil {
		r.refused = &why
	}
}

func (r *psychReader) node(n ast.Node) ast.Node {
	switch v := n.(type) {
	case nil:
		return nil
	case *ast.MappingNode:
		for _, entry := range v.Values {
			r.entry(entry)
		}

		return v
	case *ast.MappingValueNode:
		r.entry(v)

		return v
	case *ast.SequenceNode:
		for i, item := range v.Values {
			v.Values[i] = r.node(item)
		}

		return v
	case *ast.AnchorNode:
		v.Value = r.node(v.Value)
		r.anchor(v)

		return v
	case *ast.AliasNode:
		target, known := r.anchors[aliasName(v)]
		if !known {
			return v
		}
		r.aliased[v] = target.node
		// Phase 2 sees no anchor of a key: the key is its text by then
		if target.onKey {
			if collection := unwrap(target.node); isCollection(collection) {
				return r.unfold(v, 0)
			}

			return scalarAt(target.node, v.GetToken())
		}

		return v
	case *ast.TagNode:
		return r.tagged(v)
	default:
		return r.scalar(n, n.GetToken())
	}
}

func (r *psychReader) scalar(n ast.Node, at *token.Token) ast.Node {
	if b, ok := psychBool(n); ok {
		return b
	}
	if r.asWritten {
		return n
	}
	if null, ok := psychNullOf(n); ok {
		return null
	}
	out, class := psychNumber(n)
	if class != "" {
		r.refuse(classRefusal(at, class))
	}

	return out
}

func (r *psychReader) entry(entry *ast.MappingValueNode) {
	if entry == nil {
		return
	}
	r.inKey++
	read, isText := r.key(entry.Key)
	if isCollection(unwrap(read)) {
		read = r.collectionKey(read, firstToken(read))
	}
	r.inKey--
	if key, isKey := r.keyOf(read, isText).(ast.MapKeyNode); isKey {
		entry.Key = key
	}
	entry.Value = r.node(entry.Value)
}

// The scalar as a value would read it, and whether !!str keeps a << from merging
func (r *psychReader) key(n ast.Node) (ast.Node, bool) {
	switch v := n.(type) {
	case *ast.MappingKeyNode:
		return r.key(v.Value)
	case *ast.AnchorNode:
		out, isText := r.key(v.Value)
		v.Value = out
		r.anchor(v)

		return out, isText
	case *ast.AliasNode:
		return r.aliasKey(v), false
	case *ast.TagNode:
		if r.asWritten {
			return v, false
		}

		out, isText := r.tagged(v), tagOf(v) == strTag
		if anchor, isAnchor := out.(*ast.AnchorNode); isAnchor {
			out = anchor.Value
		}

		return out, isText
	case *ast.LiteralNode:
		return quotedNode(sourceText(v), v.GetToken()), false
	case *ast.MergeKeyNode:
		return plainNode(mergeKey, v.GetToken()), false
	case *ast.SequenceNode, *ast.MappingNode:
		return r.node(v), false
	default:
		return r.scalar(n, n.GetToken()), false
	}
}

func (r *psychReader) anchor(n *ast.AnchorNode) {
	r.anchors[anchorName(n)] = anchored{node: n.Value, onKey: r.inKey > 0}
}

func (r *psychReader) aliasKey(alias *ast.AliasNode) ast.Node {
	name := aliasName(alias)
	target, known := r.anchors[name]
	if !known {
		r.refuse(refusal{at: alias.GetToken(), text: UndefinedAlias + name})

		return alias
	}
	r.aliased[alias] = target.node
	out := unwrap(target.node)
	if _, isScalar := out.(ast.ScalarNode); !isScalar {
		return r.collectionKey(alias, alias.GetToken())
	}
	r.budget.KeyBytes -= len(sourceText(out))
	if r.budget.KeyBytes < 0 {
		r.refuse(refusal{at: alias.GetToken(), text: "aliases copy too much text into mapping keys"})

		return alias
	}
	if block, isBlock := out.(*ast.LiteralNode); isBlock {
		return quotedNode(sourceText(block), alias.GetToken())
	}

	return scalarAt(out, alias.GetToken())
}

func (r *psychReader) keyOf(n ast.Node, isText bool) ast.Node {
	switch v := n.(type) {
	case *ast.StringNode:
		if v.Value == mergeKey && !isText {
			return ast.MergeKey(retoken(v.Token, token.MergeKeyType, mergeKey, v.Token))
		}
		if name, isSymbol := symbolName(v); isSymbol && !r.asWritten {
			return &ast.StringNode{BaseNode: &ast.BaseNode{}, Token: v.Token, Value: name}
		}
	case *ast.NullNode:
		if v.Token != nil && !r.asWritten {
			return ast.Null(restate(v.Token, token.NullType, ""))
		}
	}

	return n
}

func symbolName(s *ast.StringNode) (string, bool) {
	if !symbolLike(s) {
		return "", false
	}
	text := s.Token.Value
	for _, quoted := range []*regexp.Regexp{psychSymbolDouble, psychSymbolSingle} {
		if m := quoted.FindStringSubmatch(text); m != nil {
			text = m[1]
			if text == "" || text[0] != ':' {
				return text, true
			}

			break
		}
	}

	return text[1:], true
}

func sourceText(n ast.Node) string {
	switch v := n.(type) {
	case *ast.StringNode:
		return v.Value
	case *ast.LiteralNode:
		if v.Value == nil {
			return ""
		}

		return v.Value.Value
	}
	if tk := n.GetToken(); tk != nil && tk.Type != token.ImplicitNullType {
		return tk.Value
	}

	return ""
}

func plainNode(text string, at *token.Token) *ast.StringNode {
	return &ast.StringNode{BaseNode: &ast.BaseNode{}, Token: retoken(at, token.StringType, text, at), Value: text}
}

func quotedNode(text string, at *token.Token) *ast.StringNode {
	return &ast.StringNode{BaseNode: &ast.BaseNode{}, Token: retoken(at, token.DoubleQuoteType, text, at), Value: text}
}

func scalarAt(n ast.Node, at *token.Token) ast.Node {
	base := &ast.BaseNode{}
	move := func(tk *token.Token) *token.Token { return retoken(tk, tk.Type, tk.Value, at) }
	switch v := n.(type) {
	case *ast.StringNode:
		return &ast.StringNode{BaseNode: base, Token: move(v.Token), Value: v.Value}
	case *ast.BoolNode:
		return &ast.BoolNode{BaseNode: base, Token: move(v.Token), Value: v.Value}
	case *ast.NullNode:
		return &ast.NullNode{BaseNode: base, Token: move(v.Token)}
	case *ast.IntegerNode:
		return &ast.IntegerNode{BaseNode: base, Token: move(v.Token), Value: v.Value}
	case *ast.FloatNode:
		return &ast.FloatNode{BaseNode: base, Token: move(v.Token), Precision: v.Precision, Value: v.Value}
	case *ast.InfinityNode:
		return &ast.InfinityNode{BaseNode: base, Token: move(v.Token), Value: v.Value}
	case *ast.NanNode:
		return &ast.NanNode{BaseNode: base, Token: move(v.Token)}
	default:
		return n
	}
}

// Not token.New: it scans the text again, and one long scalar may have many aliases
func retoken(tk *token.Token, typ token.Type, text string, at *token.Token) *token.Token {
	out := *tk
	out.Type, out.Value = typ, text
	out.Prev, out.Next = nil, nil
	if at.Position != nil {
		pos := *at.Position
		out.Position = &pos
	}

	return &out
}

func psychNullOf(n ast.Node) (*ast.NullNode, bool) {
	s, isString := n.(*ast.StringNode)
	if !isString {
		return nil, false
	}
	tk := s.GetToken()
	if tk == nil || tk.Type != token.StringType || !psychNull.MatchString(s.Value) {
		return nil, false
	}

	return ast.Null(restate(tk, token.NullType, s.Value)), true
}

func psychBool(n ast.Node) (*ast.BoolNode, bool) {
	var text string
	switch v := n.(type) {
	case *ast.StringNode:
		tk := v.GetToken()
		if tk == nil || tk.Type != token.StringType {
			return nil, false
		}
		text = v.Value
	case *ast.BoolNode:
		text = v.String()
	default:
		return nil, false
	}

	tk := n.GetToken()
	if tk == nil {
		return nil, false
	}
	switch {
	case trueLiteral.MatchString(text):
		return boolNode(tk, true), true
	case falseLiteral.MatchString(text):
		return boolNode(tk, false), true
	default:
		return nil, false
	}
}

// The position is copied, not shared: a column shift on one token must not move the other
func boolNode(tk *token.Token, value bool) *ast.BoolNode {
	text := "false"
	if value {
		text = "true"
	}

	var pos *token.Position
	if tk.Position != nil {
		at := *tk.Position
		pos = &at
	}

	return ast.Bool(token.New(text, tk.Origin, pos))
}
