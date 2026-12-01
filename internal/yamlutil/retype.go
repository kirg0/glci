package yamlutil

import (
	"encoding"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// The library reads 17.10 as "17.1" into a string field and 1.5 as 1 into an int one
type retyper struct {
	d       *Decoded
	file    string
	aliased map[*ast.AliasNode]ast.Node
	site    map[ast.Node]reflect.Type
	copies  map[copyKey]ast.Node
	via     *ast.AliasNode
}

type copyKey struct {
	target ast.Node
	t      reflect.Type
}

func (d *Decoded) retype(file string, body ast.Node, t reflect.Type) (ast.Node, error) {
	r := retyper{
		d:       d,
		file:    file,
		aliased: make(map[*ast.AliasNode]ast.Node),
		site:    make(map[ast.Node]reflect.Type),
		copies:  make(map[copyKey]ast.Node),
	}
	r.collectAliases(body, make(map[string]ast.Node))
	return r.node("", body, t)
}

// An alias names the latest anchor of its name above it, so the walk keeps document order
func (r *retyper) collectAliases(n ast.Node, anchors map[string]ast.Node) {
	switch v := n.(type) {
	case *ast.MappingNode:
		for _, entry := range v.Values {
			r.collectAliases(entry, anchors)
		}
	case *ast.MappingValueNode:
		r.collectAliases(v.Key, anchors)
		r.collectAliases(v.Value, anchors)
	case *ast.SequenceNode:
		for _, item := range v.Values {
			r.collectAliases(item, anchors)
		}
	case *ast.TagNode:
		r.collectAliases(v.Value, anchors)
	case *ast.AnchorNode:
		r.collectAliases(v.Value, anchors)
		anchors[anchorName(v)] = v.Value
	case *ast.AliasNode:
		if target, ok := anchors[aliasName(v)]; ok {
			r.aliased[v] = target
		}
	}
}

func (r *retyper) node(path string, n ast.Node, t reflect.Type) (ast.Node, error) {
	if n == nil || ownUnmarshaler(t) {
		return n, nil
	}
	switch t.Kind() {
	case reflect.Pointer:
		return r.node(path, n, t.Elem())
	case reflect.Interface:
		return n, nil
	}
	switch v := n.(type) {
	case *ast.AnchorNode:
		r.site[v.Value] = t
		value, err := r.node(path, v.Value, t)
		v.Value = value
		return v, err
	case *ast.AliasNode:
		return r.alias(path, v, t)
	case *ast.TagNode, *ast.NullNode:
		return n, nil
	case *ast.MappingNode:
		return n, r.mapping(path, v, t)
	case *ast.SequenceNode:
		return n, r.sequence(path, v, t)
	}
	return r.leaf(path, n, n, t)
}

func (r *retyper) alias(path string, a *ast.AliasNode, t reflect.Type) (ast.Node, error) {
	switch target := r.aliased[a].(type) {
	case *ast.MappingNode, *ast.SequenceNode:
		return r.collection(path, a, target, t)
	case nil, *ast.TagNode, *ast.NullNode, *ast.AnchorNode, *ast.AliasNode:
		return a, nil
	}
	return r.leaf(path, a, r.aliased[a], t)
}

// The library decodes an alias from its anchored node, which was retyped for the anchor's
// own place or not at all under any; another type gets a retyped copy in place of the alias
func (r *retyper) collection(path string, a *ast.AliasNode, target ast.Node, t reflect.Type) (ast.Node, error) {
	if r.site[target] == t || !walks(target, t) {
		return a, nil
	}
	key := copyKey{target: target, t: t}
	if c, ok := r.copies[key]; ok {
		return c, nil
	}
	c := copyTree(target)
	r.copies[key] = c
	if r.via == nil {
		r.via = a
		defer func() { r.via = nil }()
	}
	return r.node(path, c, t)
}

func walks(n ast.Node, t reflect.Type) bool {
	switch n.(type) {
	case *ast.MappingNode:
		return t.Kind() == reflect.Struct || t.Kind() == reflect.Map && t.Elem().Kind() != reflect.Interface
	case *ast.SequenceNode:
		return t.Kind() == reflect.Slice || t.Kind() == reflect.Array
	}
	return false
}

// Anchors are dropped so that the copy never redefines a name for the library
func copyTree(n ast.Node) ast.Node {
	switch v := n.(type) {
	case *ast.AnchorNode:
		return copyTree(v.Value)
	case *ast.MappingNode:
		c := *v
		c.Values = make([]*ast.MappingValueNode, len(v.Values))
		for i, entry := range v.Values {
			e := *entry
			e.Value = copyTree(entry.Value)
			c.Values[i] = &e
		}
		return &c
	case *ast.SequenceNode:
		c := *v
		c.Values = make([]ast.Node, len(v.Values))
		for i, item := range v.Values {
			c.Values[i] = copyTree(item)
		}
		return &c
	}
	return n
}

func (r *retyper) leaf(path string, at, value ast.Node, t reflect.Type) (ast.Node, error) {
	switch t.Kind() {
	case reflect.String:
		if tk, ok := nonStringScalar(value); ok {
			return stringNode(tk.Value, at.GetToken().Position), nil
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if !integerScalar(value) {
			return at, r.notInteger(path, at, t)
		}
	}
	return at, nil
}

func (r *retyper) mapping(path string, m *ast.MappingNode, t reflect.Type) error {
	var fields map[string]reflect.Type
	switch t.Kind() {
	case reflect.Struct:
		fields = yamlFields(t)
	case reflect.Map:
		if t.Elem().Kind() == reflect.Interface {
			return nil
		}
	default:
		return nil
	}
	for _, entry := range m.Values {
		if entry.Key.IsMergeKey() {
			if err := r.merged(path, entry, t); err != nil {
				return err
			}
			continue
		}
		var field reflect.Type
		if t.Kind() == reflect.Map {
			field = t.Elem()
			if tk, ok := nonStringScalar(entry.Key); ok && t.Key().Kind() == reflect.String {
				if key, isKey := stringNode(tk.Value, tk.Position).(ast.MapKeyNode); isKey {
					entry.Key = key
				}
			}
		} else if field = fields[keyText(entry.Key)]; field == nil {
			continue
		}
		value, err := r.node(join(path, keyText(entry.Key)), entry.Value, field)
		if err != nil {
			return err
		}
		entry.Value = value
	}
	return nil
}

func (r *retyper) merged(path string, entry *ast.MappingValueNode, t reflect.Type) error {
	switch v := entry.Value.(type) {
	case *ast.MappingNode:
		return r.mapping(path, v, t)
	case *ast.AliasNode:
		value, err := r.mergedAlias(path, v, t)
		entry.Value = value
		return err
	case *ast.SequenceNode:
		for i, item := range v.Values {
			switch m := item.(type) {
			case *ast.MappingNode:
				if err := r.mapping(path, m, t); err != nil {
					return err
				}
			case *ast.AliasNode:
				value, err := r.mergedAlias(path, m, t)
				v.Values[i] = value
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *retyper) mergedAlias(path string, a *ast.AliasNode, t reflect.Type) (ast.Node, error) {
	target, ok := r.aliased[a].(*ast.MappingNode)
	if !ok {
		return a, nil
	}
	return r.collection(path, a, target, t)
}

func (r *retyper) sequence(path string, s *ast.SequenceNode, t reflect.Type) error {
	if t.Kind() != reflect.Slice && t.Kind() != reflect.Array {
		return nil
	}
	for i, item := range s.Values {
		value, err := r.node(fmt.Sprintf("%s[%d]", path, i), item, t.Elem())
		if err != nil {
			return err
		}
		s.Values[i] = value
	}
	return nil
}

func (r *retyper) notInteger(path string, n ast.Node, t reflect.Type) *SyntaxError {
	if r.via != nil {
		return &SyntaxError{Pos: tokenPos(r.file, r.via.GetToken()), Msg: path + " must be " + kindName(t)}
	}
	at := tokenPos(r.file, n.GetToken())
	if indexed, ok := r.d.values[at]; ok {
		path = indexed
	}
	return &SyntaxError{Pos: at, Msg: path + " must be " + kindName(t)}
}

func integerScalar(n ast.Node) bool {
	if _, ok := n.(*ast.IntegerNode); ok {
		return true
	}
	tk := n.GetToken()
	if tk == nil || tk.Type == token.SingleQuoteType || tk.Type == token.DoubleQuoteType {
		return false
	}
	_, ok := new(big.Int).SetString(tk.Value, 0)
	return ok
}

func nonStringScalar(n ast.Node) (*token.Token, bool) {
	switch n.(type) {
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
		tk := n.GetToken()
		return tk, tk != nil
	}
	return nil, false
}

// Mirrors the library's field naming: yaml tag, then json tag, then the lowercased name;
// an inline struct sees the whole mapping, a key named by both levels keeps the outer type
func yamlFields(t reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, t.NumField())
	var inline []reflect.Type
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("yaml")
		if tag == "" {
			tag = f.Tag.Get("json")
		}
		if (f.PkgPath != "" && !f.Anonymous) || tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if slices.Contains(strings.Split(opts, ","), "inline") {
			inline = append(inline, f.Type)
			continue
		}
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		fields[name] = f.Type
	}
	for _, it := range inline {
		for it.Kind() == reflect.Pointer {
			it = it.Elem()
		}
		if it.Kind() != reflect.Struct || ownUnmarshaler(it) {
			continue
		}
		for name, ft := range yamlFields(it) {
			if _, taken := fields[name]; !taken {
				fields[name] = ft
			}
		}
	}
	return fields
}

func ownUnmarshaler(t reflect.Type) bool {
	if t == reflect.TypeFor[time.Time]() || t == reflect.TypeFor[time.Duration]() {
		return true
	}
	ptr := reflect.PointerTo(t)
	for _, iface := range []reflect.Type{
		reflect.TypeFor[yaml.BytesUnmarshaler](),
		reflect.TypeFor[yaml.BytesUnmarshalerContext](),
		reflect.TypeFor[yaml.InterfaceUnmarshaler](),
		reflect.TypeFor[yaml.InterfaceUnmarshalerContext](),
		reflect.TypeFor[yaml.NodeUnmarshaler](),
		reflect.TypeFor[yaml.NodeUnmarshalerContext](),
		reflect.TypeFor[encoding.TextUnmarshaler](),
	} {
		if ptr.Implements(iface) {
			return true
		}
	}
	return false
}
