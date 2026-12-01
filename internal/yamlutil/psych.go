package yamlutil

import (
	"regexp"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

var (
	trueLiteral  = regexp.MustCompile(`(?i)^(yes|true|on)$`)
	falseLiteral = regexp.MustCompile(`(?i)^(no|false|off)$`)
)

type psychReader struct {
	asWritten bool
	refused   *token.Token
	class     string
}

func resolveScalars(n ast.Node, asWritten bool) (ast.Node, *token.Token, string) {
	r := psychReader{asWritten: asWritten}
	out := r.node(n)

	return out, r.refused, r.class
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

		return v
	case *ast.TagNode:
		if _, isScalar := v.Value.(ast.ScalarNode); !isScalar {
			v.Value = r.node(v.Value)
		}

		return v
	default:
		return r.scalar(n)
	}
}

func (r *psychReader) scalar(n ast.Node) ast.Node {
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
	if class != "" && r.refused == nil {
		r.refused, r.class = n.GetToken(), class
	}

	return out
}

func (r *psychReader) entry(entry *ast.MappingValueNode) {
	if entry == nil {
		return
	}
	if explicit, ok := entry.Key.(*ast.MappingKeyNode); ok {
		if inner, isKey := explicit.Value.(ast.MapKeyNode); isKey {
			entry.Key = inner
		}
	}
	if key, isKey := r.scalar(entry.Key).(ast.MapKeyNode); isKey {
		entry.Key = key
	}
	if null, isNull := entry.Key.(*ast.NullNode); isNull && null.Token != nil && !r.asWritten {
		entry.Key = ast.Null(restate(null.Token, token.NullType, ""))
	}
	entry.Value = r.node(entry.Value)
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
