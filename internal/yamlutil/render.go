package yamlutil

import (
	"fmt"
	"strconv"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
)

const renderIndent = 2

func Render(n Node) ([]byte, error) {
	value, err := renderNode("", n)
	if err != nil {
		return nil, err
	}

	out, err := yaml.MarshalWithOptions(value,
		yaml.Indent(renderIndent),
		yaml.UseLiteralStyleIfMultiline(true),
	)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the tree: %w", err)
	}

	return out, nil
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

		return v.Value.Value, nil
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
		return v.GetValue(), nil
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

// Keys skip this: the encoder takes a MapItem key as a plain string only (tail 218)
func psychText(text string) any {
	if psychReadsAsText(text) {
		return text
	}

	return psychQuoted(text)
}

type psychQuoted string

func (q psychQuoted) MarshalYAML() ([]byte, error) {
	return []byte(strconv.Quote(string(q))), nil
}
