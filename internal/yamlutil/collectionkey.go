package yamlutil

import (
	"crypto/sha256"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// The server never resolves a !reference inside a key and prints the Ruby object with its address, which no two runs share
const referenceObject = "#<Gitlab::Ci::Config::Yaml::Tags::Reference>"

func isCollection(n ast.Node) bool {
	switch n.(type) {
	case *ast.SequenceNode, *ast.MappingNode:
		return true
	default:
		return false
	}
}

func collectionOfKey(k Node) (Node, bool) {
	switch key := k.(type) {
	case *collectionKey:
		return key.Value, true
	case *ast.MappingKeyNode:
		return key.Value, isCollection(unwrap(key.Value))
	}

	return nil, false
}

// The key is text everywhere in the tree, so its token carries what Ruby's inspect prints
type collectionKey struct {
	*ast.MappingKeyNode

	unordered string
}

func newCollectionKey(n ast.Node, text string, fits bool, at *token.Token) *collectionKey {
	key := &collectionKey{MappingKeyNode: &ast.MappingKeyNode{
		BaseNode: &ast.BaseNode{},
		Start:    retoken(at, token.DoubleQuoteType, text, at),
		Value:    n,
	}}
	if fits {
		key.unordered = unorderedID(n, text)
	}

	return key
}

func (k *collectionKey) copied(charge func() bool) *collectionKey {
	inner := *k.MappingKeyNode
	inner.Value = copyNode(k.Value, charge)

	return &collectionKey{MappingKeyNode: &inner, unordered: k.unordered}
}

type keySlots map[string]int

func (s keySlots) find(k ast.MapKeyNode) (int, bool) {
	at, found := s[keyText(k)]
	if key, isCollection := k.(*collectionKey); !found && isCollection && key.unordered != "" {
		at, found = s[key.unordered]
	}

	return at, found
}

func (s keySlots) put(k ast.MapKeyNode, at int) {
	s[keyText(k)] = at
	if key, isCollection := k.(*collectionKey); isCollection && key.unordered != "" {
		s[key.unordered] = at
	}
}

// Hash#eql? reads no order: {a: 1, b: 2} and {b: 2, a: 1} are one key under the text of the first
func unorderedID(n Node, text string) string {
	if !strings.Contains(text, "=>") || !strings.Contains(text, ", ") {
		return ""
	}
	w := inspector{limit: keyTextBudget, unordered: true}
	w.node(n)
	sum := sha256.Sum256([]byte(w.out.String()))

	return "\x00" + string(sum[:])
}

func keptKey(first, last ast.MapKeyNode) ast.MapKeyNode {
	if keyText(first) == keyText(last) {
		return last
	}

	return first
}

func firstToken(n ast.Node) *token.Token {
	if m, isMapping := n.(*ast.MappingNode); isMapping && !m.IsFlowStyle && len(m.Values) > 0 {
		return m.Values[0].Key.GetToken()
	}

	return n.GetToken()
}

func (r *psychReader) collectionKey(n ast.Node, at *token.Token) ast.Node {
	n = r.unfold(n, 0)
	text, fits := inspectNode(n, r.budget.KeyBytes)
	if !fits {
		r.refuse(refusal{at: at, text: textKeyBudget})
	}
	r.budget.KeyBytes -= len(text)

	return newCollectionKey(n, text, fits, at)
}

// The text of a key is asked before phase 2, so the aliases inside it are resolved here and leave no anchor behind
func (r *psychReader) unfold(n ast.Node, depth int) ast.Node {
	switch v := n.(type) {
	case *ast.AnchorNode:
		return r.unfold(v.Value, depth)
	case *ast.AliasNode:
		target, known := r.aliased[v]
		if !known {
			r.refuse(refusal{at: v.GetToken(), text: UndefinedAlias + aliasName(v)})

			return v
		}
		if depth == anchorDepthLimit {
			r.refuse(refusal{at: v.GetToken(), text: textAnchorDepth})

			return v
		}

		return r.unfold(copyNode(target, func() bool { return r.charge(v) }), depth+1)
	case *ast.MappingNode:
		for _, entry := range v.Values {
			entry.Value = r.unfold(entry.Value, depth)
		}
	case *ast.SequenceNode:
		for i, item := range v.Values {
			v.Values[i] = r.unfold(item, depth)
		}
		// Entries mirrors Values and is not kept in step
		v.Entries = nil
	case *ast.TagNode:
		v.Value = r.unfold(v.Value, depth)
	}

	return n
}

func (r *psychReader) charge(alias *ast.AliasNode) bool {
	if r.budget.keyNodes >= anchorNodeBudget {
		r.refuse(refusal{at: alias.GetToken(), text: textAnchorBudget})

		return false
	}
	r.budget.keyNodes++

	return true
}

// Array#join(':'): a nested sequence is flattened, a mapping is printed by inspect
func joinNode(n Node) string {
	switch v := n.(type) {
	case *ast.SequenceNode:
		items := make([]string, 0, len(v.Values))
		for _, item := range v.Values {
			items = append(items, joinNode(item))
		}

		return strings.Join(items, ":")
	case *ast.NullNode:
		return ""
	case *ast.StringNode:
		if name, isSymbol := symbolName(v); isSymbol {
			return name
		}

		return v.Value
	case *ast.LiteralNode:
		return sourceText(v)
	default:
		text, _ := inspectNode(v, keyTextBudget)

		return text
	}
}

func inspectNode(n Node, limit int) (string, bool) {
	w := inspector{limit: limit}
	w.node(n)

	return w.out.String(), !w.over()
}

type inspector struct {
	out       strings.Builder
	limit     int
	unordered bool
}

func (w *inspector) over() bool {
	return w.out.Len() > w.limit
}

func (w *inspector) node(n Node) {
	if w.over() {
		return
	}
	switch v := n.(type) {
	case *ast.TagNode:
		if tagName(v) == referenceTag {
			w.out.WriteString(referenceObject)

			return
		}
		w.node(v.Value)
	case *ast.SequenceNode:
		w.out.WriteByte('[')
		for i, item := range v.Values {
			if w.over() {
				return
			}
			if i > 0 {
				w.out.WriteString(", ")
			}
			w.node(item)
		}
		w.out.WriteByte(']')
	case *ast.MappingNode:
		w.out.WriteByte('{')
		for i, field := range w.fields(v) {
			if w.over() {
				return
			}
			if i > 0 {
				w.out.WriteString(", ")
			}
			w.out.WriteString(field.name)
			w.out.WriteString("=>")
			w.node(field.value)
		}
		w.out.WriteByte('}')
	default:
		w.out.WriteString(inspectScalar(v))
	}
}

type inspected struct {
	name   string
	id     string
	isText bool
	value  Node
}

// Hash#deep_dup puts the keys that are neither String nor Symbol after the others
func (w *inspector) fields(m *ast.MappingNode) []inspected {
	all := w.merged(m)
	if w.unordered {
		slices.SortFunc(all, func(a, b inspected) int { return strings.Compare(a.id, b.id) })
		for i := range all {
			all[i].name = all[i].id
		}

		return all
	}
	texts := make([]inspected, 0, len(all))
	var others []inspected
	for _, field := range all {
		if field.isText {
			texts = append(texts, field)
		} else {
			others = append(others, field)
		}
	}

	return append(texts, others...)
}

func (w *inspector) merged(m *ast.MappingNode) []inspected {
	var out []inspected
	slot := make(map[string]int, len(m.Values))
	size := 0
	put := func(field inspected) {
		if at, seen := slot[field.id]; seen {
			out[at].value = field.value

			return
		}
		slot[field.id] = len(out)
		out = append(out, field)
		size += len(field.name)
	}
	for _, entry := range m.Values {
		if size > w.limit {
			break
		}
		sources, merges := mergedMappings(entry)
		if !merges {
			field := inspected{name: inspectScalar(entry.Key), isText: keyKind(entry.Key) == KeyString, value: entry.Value}
			field.id = field.name
			if key, isCollection := entry.Key.(*collectionKey); isCollection && key.unordered != "" {
				field.id = key.unordered
			}
			put(field)

			continue
		}
		for _, source := range slices.Backward(sources) {
			for _, field := range w.merged(source) {
				put(field)
			}
		}
	}

	return out
}

func mergedMappings(entry *ast.MappingValueNode) ([]*ast.MappingNode, bool) {
	if !isMergeKey(entry.Key) {
		return nil, false
	}
	if m, isMapping := entry.Value.(*ast.MappingNode); isMapping {
		return []*ast.MappingNode{m}, true
	}
	list, isList := entry.Value.(*ast.SequenceNode)
	if !isList {
		return nil, false
	}
	out := make([]*ast.MappingNode, 0, len(list.Values))
	for _, item := range list.Values {
		m, isMapping := item.(*ast.MappingNode)
		if !isMapping {
			return nil, false
		}
		out = append(out, m)
	}

	return out, true
}

func inspectScalar(n Node) string {
	switch v := n.(type) {
	case nil, *ast.NullNode:
		return "nil"
	case *ast.StringNode:
		if name, isSymbol := symbolName(v); isSymbol {
			return inspectSymbol(name)
		}

		return RubyInspect(v.Value)
	case *ast.LiteralNode:
		return RubyInspect(sourceText(v))
	case *ast.MergeKeyNode:
		return RubyInspect(mergeKey)
	case *collectionKey:
		return keyText(v)
	case *ast.MappingKeyNode:
		return keyText(v)
	case *ast.BoolNode:
		return strconv.FormatBool(v.Value)
	case *ast.IntegerNode:
		if text, isInteger := IntegerText(v.Value); isInteger {
			return text
		}
	case *ast.FloatNode:
		return RubyFloat(v.Value)
	case *ast.InfinityNode:
		return RubyFloat(v.Value)
	case *ast.NanNode:
		return "NaN"
	}

	return n.String()
}

var bareSymbol = regexp.MustCompile(`^(?:[\p{L}_][\p{L}\p{N}_]*[?!=]?|(?:@@?|\$)[\p{L}_][\p{L}\p{N}_]*|` +
	`\[\]=?|![=~]?|={2,3}|=~|<=>|[<>]=?|<<|>>|\*\*?|[-+]@?|[/%&|^~` + "`" + `])$`)

func inspectSymbol(name string) string {
	if bareSymbol.MatchString(name) {
		return ":" + name
	}

	return ":" + RubyInspect(name)
}

func collectionKeyIn(n ast.Node) (*token.Token, bool) {
	switch v := n.(type) {
	case *ast.MappingNode:
		for _, entry := range v.Values {
			if at, found := collectionKeyIn(entry); found {
				return at, true
			}
		}
	case *ast.MappingValueNode:
		if _, isKey := collectionOfKey(v.Key); isKey {
			return v.Key.GetToken(), true
		}

		return collectionKeyIn(v.Value)
	case *ast.SequenceNode:
		for _, item := range v.Values {
			if at, found := collectionKeyIn(item); found {
				return at, true
			}
		}
	case *ast.AnchorNode:
		return collectionKeyIn(v.Value)
	case *ast.TagNode:
		return collectionKeyIn(v.Value)
	}

	return nil, false
}
