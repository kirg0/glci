package resolve

import (
	"context"
	"strings"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/schema"
	"github.com/kiril/glci/internal/yamlutil"
)

const checkDefaults = "cfg.schema"

const checkInherit = "cfg.inherit"

const (
	defaultKey = "default"
	inheritKey = "inherit"
)

type defaultsPhase struct{}

func NewDefaultsPhase() Phase { return defaultsPhase{} }

func (defaultsPhase) ID() PhaseID { return PhaseDefaults }

func (defaultsPhase) Run(_ context.Context, st *State) errs.List {
	var diags errs.List

	entries, isMapping := yamlutil.Mapping(st.File, st.Body())
	if !isMapping {
		return diags
	}

	dict := schema.New()
	inheritable := inheritableKeys(dict)
	offers, conflicts := offered(st.File, entries, inheritable, rootDoubles(dict, inheritable))
	diags.Append(conflicts)
	if len(offers) == 0 {
		return diags
	}
	origins := defaultOrigins(st.File, st.Sink(), offers)

	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if seen[entry.Key] {
			continue
		}
		seen[entry.Key] = true

		if !isJobName(dict, st.File, entry) {
			continue
		}
		own, isMapping := yamlutil.Mapping(st.File, entry.Value)
		if !isMapping {
			continue
		}

		written := make(map[string]yamlutil.Node, len(own))
		for _, key := range own {
			written[key.Key] = key.Value
		}

		for _, name := range inherited(st.File, written, inheritable) {
			// One gate: inherit: default: governs the root five too (ADR-0127)
			value, isOffered := offers[name]
			if !isOffered || wrote(written, name) {
				continue
			}
			path := yamlutil.Path{yamlutil.Key(entry.Key), yamlutil.Key(name)}
			// Set, not Merge: a written key keeps the default out whole, nothing is deep-merged (ADR-0126)
			if err := st.Tree.Set(path, value.node, origins[name]); err != nil {
				diags.Add(errs.Newf(checkDefaults, position(entry.Pos),
					"%s: cannot receive the default for %s: %s", entry.Key, name, err).
					WithHint("this is a glci internal failure, not a GitLab message; please report it with the configuration"))
			}
		}
	}

	return diags
}

func inheritableKeys(dict *schema.Dict) []string {
	block, known := dict.Lookup(schema.SectionTop + "." + defaultKey)
	if !known {
		return nil
	}

	out := make([]string, 0, len(block.Children))
	for _, child := range block.Children {
		out = append(out, child.Path[strings.LastIndexByte(child.Path, '.')+1:])
	}

	return out
}

func rootDoubles(dict *schema.Dict, inheritable []string) []string {
	out := make([]string, 0, len(inheritable))
	for _, name := range inheritable {
		if _, atRoot := dict.Lookup(schema.SectionTop + "." + name); atRoot {
			out = append(out, name)
		}
	}

	return out
}

type offer struct {
	node yamlutil.Node
	path yamlutil.Path
	kind model.OriginKind
}

func offered(file string, entries []yamlutil.Entry, inheritable, doubles []string) (map[string]offer, errs.List) {
	var diags errs.List

	block := defaultBlock(file, entries, inheritable)
	roots := rootValues(entries, doubles)

	out := make(map[string]offer, len(inheritable))
	for _, name := range inheritable {
		inside, inBlock := block[name]
		root, atRoot := roots[name]
		switch {
		case inBlock && atRoot:
			// Neither side wins (ADR-0127); the key is bare, the angle brackets of SPEC §9.6 are a placeholder
			diags.Add(errs.Newf(checkInherit, position(root.Pos),
				"%s is defined in top-level and `default:` entry", name).
				WithHint("the same key is declared inside `default:`; keep one of the two, and `default:` is the current form"))
		case inBlock:
			out[name] = offer{
				node: inside,
				path: yamlutil.Path{yamlutil.Key(defaultKey), yamlutil.Key(name)},
				kind: model.OriginDefault,
			}
		case atRoot:
			out[name] = offer{
				node: root.Value,
				path: yamlutil.Path{yamlutil.Key(name)},
				kind: model.OriginGlobal,
			}
		}
	}

	return out, diags
}

func rootValues(entries []yamlutil.Entry, doubles []string) map[string]yamlutil.Entry {
	wanted := make(map[string]bool, len(doubles))
	for _, name := range doubles {
		wanted[name] = true
	}

	out := make(map[string]yamlutil.Entry, len(doubles))
	for _, entry := range entries {
		if !wanted[entry.Key] || !specified(entry.Value) {
			continue
		}
		out[entry.Key] = entry
	}

	return out
}

func defaultBlock(file string, entries []yamlutil.Entry, inheritable []string) map[string]yamlutil.Node {
	var declared yamlutil.Node
	for _, entry := range entries {
		if entry.Key == defaultKey {
			declared = entry.Value
			// A default: typed as a job is a job, and the root composes an empty default in its place (ADR-0205)
			if jobShapedRootKey(file, entry) {
				declared = nil
			}
		}
	}

	values, isMapping := yamlutil.Mapping(file, declared)
	if !isMapping {
		return nil
	}

	inside := make(map[string]yamlutil.Node, len(values))
	for _, value := range values {
		inside[value.Key] = value.Value
	}

	out := make(map[string]yamlutil.Node, len(inheritable))
	for _, name := range inheritable {
		if node := inside[name]; specified(node) {
			out[name] = node
		}
	}

	return out
}

func defaultOrigins(file string, sink yamlutil.OriginSink, offers map[string]offer) map[string]model.Origin {
	lookup, readable := sink.(originLookup)

	out := make(map[string]model.Origin, len(offers))
	for name, value := range offers {
		in := file
		if readable {
			if o, found := lookup.Lookup(value.path.String()); found && o.Position.File != "" {
				in = o.Position.File
			}
		}
		out[name] = model.Origin{Kind: value.kind, Position: model.Position{File: in}}
	}

	return out
}

func isJobName(dict *schema.Dict, file string, entry yamlutil.Entry) bool {
	if strings.HasPrefix(entry.Key, ".") {
		return false
	}
	if jobShapedRootKey(file, entry) {
		return true
	}
	_, reserved := dict.RootKey(entry.Key)

	return !reserved
}

// Unknown names and odd shapes are phase 8's to report: here they match nothing or mean all
func inherited(file string, written map[string]yamlutil.Node, inheritable []string) []string {
	declared, present := written[inheritKey]
	if !present {
		return inheritable
	}
	entries, isMapping := yamlutil.Mapping(file, declared)
	if !isMapping {
		return inheritable
	}

	var (
		switched yamlutil.Node
		found    bool
	)
	for _, entry := range entries {
		if entry.Key == defaultKey {
			switched, found = entry.Value, true
		}
	}
	if !found {
		return inheritable
	}

	if items, isSequence := yamlutil.Sequence(switched); isSequence {
		return listed(items, inheritable)
	}

	value, _ := yamlutil.Value(switched)
	on, boolean := value.(bool)
	if boolean && !on {
		return nil
	}

	return inheritable
}

func listed(items []yamlutil.Node, inheritable []string) []string {
	named := make(map[string]bool, len(items))
	for _, item := range items {
		if name, isScalar := yamlutil.Scalar(item); isScalar {
			named[name] = true
		}
	}

	out := make([]string, 0, len(inheritable))
	for _, name := range inheritable {
		if named[name] {
			out = append(out, name)
		}
	}

	return out
}

func wrote(written map[string]yamlutil.Node, key string) bool {
	return specified(written[key])
}

// Nil, not empty: cache: {} keeps the default out, a bare cache: does not (ADR-0126)
func specified(node yamlutil.Node) bool {
	if node == nil {
		return false
	}

	text, isScalar := yamlutil.Scalar(node)
	if !isScalar || text != "" {
		return true
	}

	value, decoded := yamlutil.Value(node)

	return !decoded || value != nil
}
