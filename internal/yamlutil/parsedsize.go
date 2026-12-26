package yamlutil

import (
	"math/big"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// One object slot of Ruby 3.3: ObjectSpace.memsize_of reports no String, Array or Hash below it
const RubySlotBytes = 40

func OversizedDocument(file string, src []byte, limit int64) (int, Pos, bool) {
	for _, p := range splitPieces(normalize(src)) {
		if int64(len(p.text)) > limit {
			return len(p.text), Pos{File: file, Line: p.lines + 1, Col: 1}, true
		}
	}

	return 0, Pos{}, false
}

type DocumentSize struct {
	Bytes  int64
	Depth  int
	Start  Pos
	Beyond Pos
}

func MeasureDocument(file string, body Node, depthLimit int) DocumentSize {
	m := measure{file: file, limit: depthLimit}
	m.size.Start = startOf(file, body)
	m.node(body, 0)

	return m.size
}

func MeasureSpecHeader(file string, header *SpecHeader, depthLimit int) DocumentSize {
	m := measure{file: file, limit: depthLimit}
	m.size.Start = header.Position
	m.container(nil, 1)
	m.size.Bytes += keyBytes(specKey)
	m.node(header.Node, 1)

	return m.size
}

func startOf(file string, n Node) Pos {
	if entries, ok := Mapping(file, n); ok && len(entries) > 0 {
		return entries[0].Pos
	}

	return NodePos(file, n)
}

type measure struct {
	file   string
	limit  int
	beyond bool
	size   DocumentSize
}

func (m *measure) container(n Node, depth int) {
	m.size.Bytes += RubySlotBytes
	m.size.Depth = max(m.size.Depth, depth)
	if depth > m.limit && !m.beyond {
		m.beyond = true
		m.size.Beyond = startOf(m.file, n)
	}
}

func (m *measure) node(n Node, depth int) {
	switch v := n.(type) {
	case *ast.MappingNode:
		m.container(v, depth+1)
		for _, entry := range v.Values {
			m.entry(entry, depth+1)
		}
	case *ast.MappingValueNode:
		m.container(v, depth+1)
		m.entry(v, depth+1)
	case *ast.SequenceNode:
		m.container(v, depth+1)
		for _, item := range v.Values {
			m.node(item, depth+1)
		}
	case *ast.AnchorNode:
		m.node(v.Value, depth)
	case *ast.TagNode:
		if tagName(v) == referenceTag {
			m.size.Bytes += RubySlotBytes
		}
	case *ast.IntegerNode:
		if big, isBig := v.Value.(*big.Int); isBig {
			m.size.Bytes += max(RubySlotBytes, int64(big.BitLen()/8))
		}
	case *ast.StringNode:
		if !symbolLike(v) {
			m.size.Bytes += valueBytes(v.Value)
		}
	case *ast.LiteralNode:
		if v.Value != nil {
			m.size.Bytes += valueBytes(v.Value.Value)
		}
	}
}

func (m *measure) entry(entry *ast.MappingValueNode, depth int) {
	if entry == nil {
		return
	}
	m.key(entry.Key, depth)
	m.node(entry.Value, depth)
}

func (m *measure) key(k Node, depth int) {
	switch v := k.(type) {
	case *collectionKey:
		m.key(v.Value, depth)
	case *ast.MappingKeyNode:
		m.key(v.Value, depth)
	case *ast.StringNode:
		if !symbolLike(v) {
			m.size.Bytes += keyBytes(v.Value)
		}
	default:
		m.node(k, depth)
	}
}

func valueBytes(text string) int64 {
	return max(RubySlotBytes, int64(len(text)))
}

func keyBytes(text string) int64 {
	return valueBytes(text)
}

func symbolLike(s *ast.StringNode) bool {
	return s.Token != nil && s.Token.Type == token.StringType &&
		psychSymbol.MatchString(s.Token.Value) && !strings.Contains(s.Token.Value, "\n")
}
