package parser

import (
	"slices"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/internal/errors"
	"github.com/goccy/go-yaml/token"
)

type openNode struct {
	start    int
	mark     *Token
	explicit bool
	inFlow   bool
}

func createCollectionKeyTokenGroups(tokens []*Token) ([]*Token, error) {
	ret := make([]*Token, 0, len(tokens))
	var (
		open      []openNode
		closed    int
		hasClosed bool
	)
	for _, tk := range tokens {
		for len(open) != 0 && open[len(open)-1].endsBefore(tk, ret) {
			var err error
			if ret, err = groupExplicitKey(ret, open[len(open)-1]); err != nil {
				return nil, err
			}
			open = open[:len(open)-1]
			hasClosed = false
		}
		inFlow := len(open) != 0 && (!open[len(open)-1].explicit || open[len(open)-1].inFlow)
		wasClosed := hasClosed
		hasClosed = false
		switch tk.Type() {
		case token.MappingKeyType:
			open = append(open, openNode{start: len(ret), mark: tk, explicit: true, inFlow: inFlow})
		case token.MappingStartType, token.SequenceStartType:
			open = append(open, openNode{start: propertiesStart(ret, tk), mark: tk})
		case token.MappingEndType, token.SequenceEndType:
			if len(open) != 0 && !open[len(open)-1].explicit {
				closed, hasClosed = open[len(open)-1].start, true
				open = open[:len(open)-1]
			}
		case token.MappingValueType:
			// an implicit key stands on one line
			if wasClosed && ret[closed].Line() == tk.Line() {
				key, err := collectionKeyToken(ret[closed:])
				if err != nil {
					return nil, err
				}
				ret = append(ret[:closed], key)
			}
		}
		ret = append(ret, tk)
	}
	for len(open) != 0 && open[len(open)-1].explicit {
		var err error
		if ret, err = groupExplicitKey(ret, open[len(open)-1]); err != nil {
			return nil, err
		}
		open = open[:len(open)-1]
	}
	return ret, nil
}

func (o openNode) endsBefore(tk *Token, ret []*Token) bool {
	if !o.explicit {
		return false
	}
	typ := tk.Type()
	if o.inFlow {
		return typ == token.CollectEntryType ||
			typ == token.MappingValueType ||
			typ == token.MappingEndType ||
			typ == token.SequenceEndType
	}
	if tk.Line() == o.mark.Line() || tk.Column() > o.mark.Column() {
		return false
	}
	if tk.Column() < o.mark.Column() || typ != token.SequenceEntryType {
		return true
	}
	// ?
	// - a
	// - b
	// : x
	first := tk
	if len(ret) > o.start+1 {
		first = ret[o.start+1]
	}
	return first.Type() != token.SequenceEntryType || first.Column() != o.mark.Column()
}

func propertiesStart(ret []*Token, tk *Token) int {
	start := len(ret)
	for start > 0 && isOpenProperty(ret[start-1]) && ret[start-1].Line() == tk.Line() {
		start--
	}
	return start
}

func isOpenProperty(tk *Token) bool {
	return tk.GroupType() == TokenGroupAnchorName || tk.GroupType() == TokenGroupNone && tk.Type() == token.TagType
}

func groupExplicitKey(ret []*Token, o openNode) ([]*Token, error) {
	key := ret[o.start+1:]
	if len(key) == 0 {
		return append(ret, createImplicitNullToken(o.mark)), nil
	}
	if len(key) == 1 && key[0].Type() != token.SequenceEntryType {
		return ret, nil
	}
	tk, err := collectionKeyToken(key)
	if err != nil {
		return nil, err
	}
	return append(ret[:o.start+1], tk), nil
}

func collectionKeyToken(key []*Token) (*Token, error) {
	tks, err := createMapKeyTokenGroups(slices.Clone(key))
	if err != nil {
		return nil, err
	}
	return &Token{
		Group: &TokenGroup{
			Type:   TokenGroupCollectionKey,
			Tokens: createMapKeyValueTokenGroups(tks),
		},
	}, nil
}

// parseCollectionKey puts the node under a MappingKeyNode, the one key node that takes a value of any kind.
// A nil tk leaves the node to be read at the cursor.
func (p *parser) parseCollectionKey(ctx *context, mark, tk *Token) (*ast.MappingKeyNode, error) {
	key, err := newMappingKeyNode(ctx, &Token{Token: token.MappingKey(mark.RawToken().Position)})
	if err != nil {
		return nil, err
	}
	keyCtx := ctx
	if tk != nil {
		keyCtx = ctx.withGroup(tk.Group)
	}
	value, err := p.parseToken(keyCtx, keyCtx.currentToken())
	if err != nil {
		return nil, err
	}
	if tk != nil && keyCtx.next() {
		return nil, errors.ErrSyntax("value is not allowed in this context", keyCtx.currentToken().RawToken())
	}
	key.Value = value
	key.SetPath(ctx.withChild(p.mapKeyText(value)).path)
	return key, nil
}

// maxSimpleKeyLength is libyaml's limit from the start of a key without `?` to its colon.
const maxSimpleKeyLength = 1024

func isLongSimpleKey(key, colon *Token) bool {
	return key.Type() != token.MappingKeyType && key.Line() == colon.Line() && colon.Column()-key.Column() > maxSimpleKeyLength
}

// validateFlowScalars refuses `[:a]`: libyaml takes every colon at the start of a flow token for an indicator.
func validateFlowScalars(tokens token.Tokens) error {
	depth := 0
	var prev token.Type
	for _, tk := range tokens {
		switch tk.Type {
		case token.MappingStartType, token.SequenceStartType:
			depth++
		case token.MappingEndType, token.SequenceEndType:
			depth--
		case token.StringType:
			if depth > 0 && strings.HasPrefix(tk.Value, ":") && prev != token.AnchorType && prev != token.AliasType {
				return errors.ErrSyntax("did not find expected node content", tk)
			}
		}
		prev = tk.Type
	}
	return nil
}

func startsFlowCollection(ctx *context) bool {
	for _, tk := range ctx.tokenRef.tokens[ctx.tokenRef.idx:ctx.tokenRef.size] {
		if isOpenProperty(tk) {
			continue
		}
		return tk.Type() == token.MappingStartType || tk.Type() == token.SequenceStartType
	}
	return false
}
