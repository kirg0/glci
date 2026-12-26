package yamlutil

import (
	"fmt"
	"slices"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

type collapseMode int

const (
	collapseLast collapseMode = iota
	collapseAsLoaded
	// A winner moved to the first slot renders onto its neighbour's line ("A: zB: y") for an unmarshaler
	collapseInOwnSlot
)

func collapseDupes(file string, n ast.Node, mode collapseMode) (ast.Node, []Diag) {
	c := &collapser{file: file, mode: mode}
	out := c.node(n, "")
	slices.SortFunc(c.dupes, byPosition)

	return out, c.dupes
}

type collapser struct {
	file  string
	dupes []Diag
	mode  collapseMode
}

// Hash#deep_dup moves a key that is not a String to the end before the keys become strings, so its value is the last written
func keepsKey(old, late ast.MapKeyNode) bool {
	return keyKind(old) != KeyString && keyKind(late) == KeyString
}

func (c *collapser) node(n ast.Node, path string) ast.Node {
	switch v := n.(type) {
	case *ast.MappingValueNode:
		return c.node(ast.Mapping(v.GetToken(), false, v), path)
	case *ast.MappingNode:
		v.Values = c.entries(v.Values, path)
		for _, entry := range v.Values {
			entry.Value = c.node(entry.Value, join(path, keyText(entry.Key)))
		}

		return v
	case *ast.SequenceNode:
		for i, item := range v.Values {
			v.Values[i] = c.node(item, fmt.Sprintf("%s[%d]", path, i))
		}

		return v
	case *ast.AnchorNode:
		v.Value = c.node(v.Value, path)

		return v
	case *ast.TagNode:
		v.Value = c.node(v.Value, path)

		return v
	default:
		return n
	}
}

func (c *collapser) entries(entries []*ast.MappingValueNode, path string) []*ast.MappingValueNode {
	kept := make([]*ast.MappingValueNode, 0, len(entries))
	slot := make(keySlots, len(entries))
	for _, entry := range entries {
		if isMergeKey(entry.Key) {
			kept = append(kept, entry)

			continue
		}
		name := keyText(entry.Key)
		at, seen := slot.find(entry.Key)
		if !seen {
			slot.put(entry.Key, len(kept))
			kept = append(kept, entry)

			continue
		}
		loser, winner := kept[at].Key, entry.Key
		stays := c.mode == collapseAsLoaded && keepsKey(loser, winner)
		if stays {
			loser, winner = winner, loser
		}
		c.dupes = append(c.dupes, Diag{
			Pos:  tokenPos(c.file, loser.GetToken()),
			Path: join(path, name),
			Msg: fmt.Sprintf("duplicate key %q is dropped, the one at %s wins",
				name, tokenPos(c.file, winner.GetToken())),
		})
		if stays {
			continue
		}
		entry.Key = keptKey(kept[at].Key, entry.Key)
		if c.mode != collapseInOwnSlot {
			kept[at] = entry

			continue
		}
		kept = slices.Delete(kept, at, at+1)
		for key, i := range slot {
			if i > at {
				slot[key] = i - 1
			}
		}
		slot[name] = len(kept)
		kept = append(kept, entry)
	}

	return kept
}

func (d *Decoded) index(file, prefix string, n ast.Node) {
	switch v := n.(type) {
	case *ast.MappingNode:
		for _, entry := range v.Values {
			path := join(prefix, keyText(entry.Key))
			d.keys[path] = tokenPos(file, entry.Key.GetToken())
			d.valueAt(file, path, entry.Value)
			d.index(file, path, entry.Value)
		}
	case *ast.SequenceNode:
		for i, item := range v.Values {
			path := fmt.Sprintf("%s[%d]", prefix, i)
			d.keys[path] = tokenPos(file, item.GetToken())
			d.valueAt(file, path, item)
			d.index(file, path, item)
		}
	case *ast.AnchorNode:
		d.index(file, prefix, v.Value)
	case *ast.TagNode:
		d.index(file, prefix, v.Value)
	}
}

// A block mapping starts at its first key: the outer path is stored first and must win
func (d *Decoded) valueAt(file, path string, n ast.Node) {
	if n == nil {
		return
	}
	at := tokenPos(file, n.GetToken())
	if _, taken := d.values[at]; !taken {
		d.values[at] = path
	}
}

func join(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func removeKey(n ast.Node, tk *token.Token) (string, bool) {
	if tk == nil {
		return "", false
	}
	switch v := n.(type) {
	case *ast.MappingNode:
		for i, entry := range v.Values {
			if sameToken(entry.Key.GetToken(), tk) {
				name := keyText(entry.Key)
				v.Values = append(v.Values[:i], v.Values[i+1:]...)
				return name, true
			}
		}
		for _, entry := range v.Values {
			if name, ok := removeKey(entry.Value, tk); ok {
				return name, ok
			}
		}
	case *ast.SequenceNode:
		for _, item := range v.Values {
			if name, ok := removeKey(item, tk); ok {
				return name, ok
			}
		}
	case *ast.AnchorNode:
		return removeKey(v.Value, tk)
	case *ast.TagNode:
		return removeKey(v.Value, tk)
	}
	return "", false
}

func sameToken(a, b *token.Token) bool {
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	if a.Position == nil || b.Position == nil {
		return false
	}
	return a.Position.Line == b.Position.Line && a.Position.Column == b.Position.Column
}

func keyText(k ast.MapKeyNode) string {
	if s, ok := k.(*ast.StringNode); ok {
		return s.Value
	}
	if tk := k.GetToken(); tk != nil {
		return tk.Value
	}
	return k.String()
}
