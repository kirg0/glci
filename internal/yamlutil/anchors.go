package yamlutil

import (
	"slices"

	"github.com/goccy/go-yaml/ast"

	"github.com/kirg0/glci/internal/errs"
)

const (
	anchorDepthLimit = 100
	anchorNodeBudget = 500_000
)

const (
	textAnchorDepth  = "anchors are nested deeper than 100 levels"
	textAnchorBudget = "anchor expansion node budget exhausted, the configuration expands to too many nodes"
)

const UndefinedAlias = "undefined anchor alias *"

const mergeKey = "<<"

type AliasBudget struct {
	left      int
	exhausted bool
}

func NewAliasBudget() *AliasBudget {
	return &AliasBudget{left: anchorNodeBudget}
}

func (b *AliasBudget) Exhausted() bool {
	return b.exhausted
}

func ExpandAnchors(file string, node Node, budget *AliasBudget) (Node, errs.List) {
	e := &expander{file: file, anchors: map[string]ast.Node{}, budget: budget}
	// The input copy is not charged: the budget bounds what aliases unfold (SPEC §9.2)
	out := e.expand(copyNode(node, nil), 0)
	return out, e.diags
}

type expander struct {
	file    string
	anchors map[string]ast.Node
	diags   errs.List
	budget  *AliasBudget
}

func (e *expander) expand(node Node, depth int) Node {
	if node == nil {
		return nil
	}
	if depth > anchorDepthLimit {
		e.diags.Add(errs.New("cfg.yaml", e.pos(node), textAnchorDepth))
		return node
	}

	switch v := node.(type) {
	case *ast.AnchorNode:
		value := e.expand(v.Value, depth+1)
		if name := anchorName(v); name != "" {
			e.anchors[name] = value
		}
		return value

	case *ast.AliasNode:
		name := aliasName(v)
		target, found := e.anchors[name]
		if !found {
			e.diags.Add(errs.New("cfg.yaml", e.pos(node),
				UndefinedAlias+name))
			return node
		}
		return copyNode(target, func() bool { return e.charge(v) })

	case *ast.MappingNode:
		return e.expandMapping(v, depth)

	case *ast.MappingValueNode:
		if isMergeKey(v.Key) {
			return e.expandMapping(&ast.MappingNode{
				BaseNode: v.BaseNode,
				Start:    v.Start,
				Values:   []*ast.MappingValueNode{v},
			}, depth)
		}
		v.Value = e.expand(v.Value, depth)
		return v

	case *ast.SequenceNode:
		for i, item := range v.Values {
			v.Values[i] = e.expand(item, depth)
		}
		// Entries mirrors Values and is not kept in step
		v.Entries = nil
		return v

	case *ast.TagNode:
		v.Value = e.expand(v.Value, depth)
		return v
	}

	return node
}

func (e *expander) expandMapping(m *ast.MappingNode, depth int) Node {
	out := &merger{}
	for _, entry := range m.Values {
		if entry == nil {
			continue
		}
		if isMergeKey(entry.Key) {
			sources, merges := e.mergeSources(entry, depth)
			if !merges {
				out.put(entry)
				continue
			}
			for _, merged := range sources {
				out.put(merged)
			}
			continue
		}
		entry.Value = e.expand(entry.Value, depth)
		out.put(entry)
	}

	m.Values = out.entries()
	return m
}

type merger struct {
	order []*ast.MappingValueNode
	byKey keySlots
}

func (mg *merger) put(entry *ast.MappingValueNode) {
	if at, seen := mg.byKey.find(entry.Key); seen {
		if !keepsKey(mg.order[at].Key, entry.Key) {
			entry.Key = keptKey(mg.order[at].Key, entry.Key)
			mg.order[at] = entry
		}
		return
	}
	if mg.byKey == nil {
		mg.byKey = keySlots{}
	}
	mg.byKey.put(entry.Key, len(mg.order))
	mg.order = append(mg.order, entry)
}

func (mg *merger) entries() []*ast.MappingValueNode {
	return mg.order
}

// Psych's revive_hash: a value that is not a mapping, an alias to a list included, leaves << an ordinary key
func (e *expander) mergeSources(entry *ast.MappingValueNode, depth int) ([]*ast.MappingValueNode, bool) {
	value := e.expand(entry.Value, depth+1)
	sources := []Node{value}
	if list, isList := unwrap(entry.Value).(*ast.SequenceNode); isList {
		sources = list.Values
	}

	group := &merger{}
	// Right to left: Psych merges a list by reverse_each
	for _, source := range slices.Backward(sources) {
		if _, unresolved := source.(*ast.AliasNode); unresolved {
			continue
		}
		mapping, isMapping := source.(*ast.MappingNode)
		if !isMapping {
			entry.Value = value
			entry.Key = &ast.StringNode{BaseNode: &ast.BaseNode{}, Token: entry.Key.GetToken(), Value: mergeKey}

			return nil, false
		}
		for _, merged := range mapping.Values {
			group.put(merged)
		}
	}

	return group.entries(), true
}

func (e *expander) pos(node Node) errs.Position {
	if node == nil {
		return errs.Position{File: e.file}
	}
	p := tokenPos(e.file, node.GetToken())
	return errs.Position{File: p.File, Line: p.Line, Col: p.Col}
}

func anchorName(n *ast.AnchorNode) string {
	if n.Name == nil {
		return ""
	}
	if s, ok := n.Name.(*ast.StringNode); ok {
		return s.Value
	}
	return n.Name.String()
}

func aliasName(n *ast.AliasNode) string {
	if n.Value == nil {
		return ""
	}
	if s, ok := n.Value.(*ast.StringNode); ok {
		return s.Value
	}
	return n.Value.String()
}

func isMergeKey(key ast.MapKeyNode) bool {
	return key != nil && key.IsMergeKey()
}

func (e *expander) charge(alias *ast.AliasNode) bool {
	if e.budget.left <= 0 {
		if !e.budget.exhausted {
			e.budget.exhausted = true
			e.diags.Add(errs.New("cfg.yaml", e.pos(alias), textAnchorBudget))
		}
		return false
	}
	e.budget.left--
	return true
}

func copyNode(node Node, charge func() bool) Node {
	if node == nil {
		return nil
	}

	switch v := node.(type) {
	case *ast.MappingNode:
		if charge != nil && !charge() {
			return ValueNode(nil, NodePos("", node))
		}
		cp := *v
		cp.Values = make([]*ast.MappingValueNode, 0, len(v.Values))
		for _, entry := range v.Values {
			if c, ok := copyNode(entry, charge).(*ast.MappingValueNode); ok {
				cp.Values = append(cp.Values, c)
			}
		}
		return &cp

	case *ast.MappingValueNode:
		if charge != nil && !charge() {
			return ValueNode(nil, NodePos("", node))
		}
		cp := *v
		switch key := v.Key.(type) {
		case *collectionKey:
			cp.Key = key.copied(charge)
		case *ast.MappingKeyNode:
			keyCopy := *key
			keyCopy.Value = copyNode(key.Value, charge)
			cp.Key = &keyCopy
		}
		cp.Value = copyNode(v.Value, charge)
		return &cp

	case *ast.SequenceNode:
		if charge != nil && !charge() {
			return ValueNode(nil, NodePos("", node))
		}
		cp := *v
		cp.Values = make([]Node, 0, len(v.Values))
		for _, item := range v.Values {
			cp.Values = append(cp.Values, copyNode(item, charge))
		}
		// Entries mirrors Values and is not kept in step
		cp.Entries = nil
		return &cp

	case *ast.AnchorNode:
		if charge != nil && !charge() {
			return ValueNode(nil, NodePos("", node))
		}
		cp := *v
		cp.Value = copyNode(v.Value, charge)
		return &cp

	case *ast.TagNode:
		if charge != nil && !charge() {
			return ValueNode(nil, NodePos("", node))
		}
		cp := *v
		cp.Value = copyNode(v.Value, charge)
		return &cp
	}

	return node
}
