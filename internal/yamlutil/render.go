package yamlutil

import (
	"encoding/base64"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

const (
	renderIndent = 2
	binaryTag    = "!binary"
)

func Render(n Node) ([]byte, error) {
	value, err := renderNode("", n)
	if err != nil {
		return nil, err
	}

	out, err := yaml.ValueToNode(value,
		yaml.Indent(renderIndent),
		yaml.UseLiteralStyleIfMultiline(true),
	)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the tree: %w", err)
	}
	quoteKeys(out, value)

	return []byte(out.String() + newline), nil
}

// The encoder takes a MapItem key as a plain string only, so a key Psych would not read as text is quoted in the encoded tree
func quoteKeys(encoded ast.Node, value any) {
	switch v := value.(type) {
	case yaml.MapSlice:
		m, isMapping := encoded.(*ast.MappingNode)
		if !isMapping {
			return
		}
		for i, item := range v {
			entry := m.Values[i]
			if key, isString := item.Key.(string); isString {
				entry.Key = printedKey(key, entry.Key)
			}
			quoteKeys(entry.Value, item.Value)
		}
	case []any:
		if list, isSequence := encoded.(*ast.SequenceNode); isSequence {
			for i, item := range v {
				quoteKeys(list.Values[i], item)
			}
		}
	}
}

func printedKey(key string, encoded ast.MapKeyNode) ast.MapKeyNode {
	at := encoded.GetToken()
	tagged := func(tag, text string) ast.MapKeyNode {
		return &ast.TagNode{BaseNode: &ast.BaseNode{}, Start: retoken(at, token.TagType, tag, at), Value: quotedNode(text, at)}
	}
	switch {
	case !utf8.ValidString(key):
		return withinSimpleKey(tagged(binaryTag, base64.StdEncoding.EncodeToString([]byte(key))))
	case key == mergeKey:
		return tagged(strTag, key)
	case !psychReadsAsText(key), strings.Contains(key, newline), utf8.RuneCountInString(strconv.Quote(key)) > simpleKeyLimit:
		return withinSimpleKey(quotedNode(key, at))
	default:
		return encoded
	}
}

// libyaml reads no longer key without the ? indicator
const simpleKeyLimit = 1024

func withinSimpleKey(k ast.MapKeyNode) ast.MapKeyNode {
	if utf8.RuneCountInString(k.String()) > simpleKeyLimit {
		return explicitKey{k}
	}

	return k
}

type explicitKey struct{ ast.MapKeyNode }

func (k explicitKey) String() string {
	return "? " + k.MapKeyNode.String() + newline + strings.Repeat(" ", k.GetToken().Position.Column-1)
}

func renderNode(path string, n Node) (any, error) {
	switch v := n.(type) {
	case nil:
		return nil, nil
	case *ast.NullNode:
		return nil, nil
	case *ast.LiteralNode:
		// GetValue of a block scalar returns its header too ("|\n  text")
		if v.Value == nil {
			return "", nil
		}

		return psychText(v.Value.Value), nil
	case *ast.StringNode:
		return psychText(v.Value), nil
	case *ast.MappingNode, *ast.MappingValueNode:
		return renderMapping(path, n)
	case *ast.SequenceNode:
		return renderSequence(path, v)
	case *ast.AnchorNode:
		return renderNode(path, v.Value)
	case *ast.AliasNode:
		return nil, fmt.Errorf("%s: alias *%s was not expanded by phase 2", where(path), aliasName(v))
	case *ast.TagNode:
		return nil, fmt.Errorf("%s: tag %s survived phase 5", where(path), tagName(v))
	case ast.ScalarNode:
		value := v.GetValue()
		if big, isBig := value.(*big.Int); isBig {
			return rawScalar(big.String()), nil
		}

		return value, nil
	default:
		return nil, fmt.Errorf("%s: cannot render a node of type %T", where(path), n)
	}
}

func renderMapping(path string, n Node) (any, error) {
	entries, _ := Mapping("", n)
	out := make(yaml.MapSlice, 0, len(entries))
	for _, entry := range entries {
		value, err := renderNode(join(path, entry.Key), entry.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, yaml.MapItem{Key: entry.Key, Value: value})
	}

	return out, nil
}

func renderSequence(path string, n *ast.SequenceNode) (any, error) {
	out := make([]any, 0, len(n.Values))
	for i, item := range n.Values {
		value, err := renderNode(fmt.Sprintf("%s[%d]", path, i), item)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}

	return out, nil
}

func where(path string) string {
	if path == "" {
		return "document root"
	}

	return path
}

func tagName(n *ast.TagNode) string {
	if n.Start == nil {
		return "!"
	}

	return n.Start.Value
}

func psychText(text string) any {
	switch {
	case !utf8.ValidString(text):
		return rawScalar(binaryTag + " " + strconv.Quote(base64.StdEncoding.EncodeToString([]byte(text))))
	case psychReadsAsText(text):
		return text
	default:
		return rawScalar(strconv.Quote(text))
	}
}

type rawScalar string

func (s rawScalar) MarshalYAML() ([]byte, error) {
	return []byte(s), nil
}
