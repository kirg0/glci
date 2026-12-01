package resolve

import (
	"context"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const variablesKey = "variables"

type globalsPhase struct{}

func NewGlobalsPhase() Phase { return globalsPhase{} }

func (globalsPhase) ID() PhaseID { return PhaseGlobals }

func (globalsPhase) Run(_ context.Context, st *State) errs.List {
	var diags errs.List

	entries, isMapping := yamlutil.Mapping(st.File, st.Body())
	if !isMapping {
		return diags
	}

	dict := schema.New()
	globals := globalVariables(st.File, entries, jobVariableKeys(dict))
	if len(globals) == 0 {
		return diags
	}
	origins := globalOrigins(st.File, st.Sink(), globals)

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

		fields := make(map[string]yamlutil.Node, len(own))
		for _, key := range own {
			fields[key.Key] = key.Value
		}
		written, writable := jobVariables(st.File, fields[variablesKey])
		if !writable {
			continue
		}

		for _, global := range inheritedVariables(st.File, fields[inheritKey], globals) {
			if written[global.name] {
				continue
			}
			path := yamlutil.Path{
				yamlutil.Key(entry.Key), yamlutil.Key(variablesKey), yamlutil.Key(global.name),
			}
			// Set, not MergeUnder: a name the job wrote keeps the global out whole (ADR-0130); the key stands where the global was written
			if err := st.Tree.SetAt(path, global.value, origins[global.name], global.pos); err != nil {
				diags.Add(errs.Newf(checkDefaults, position(entry.Pos),
					"%s: cannot receive the global variable %s: %s", entry.Key, global.name, err).
					WithHint("this is a glci internal failure, not a GitLab message; please report it with the configuration"))
			}
		}
	}

	return diags
}

type global struct {
	name  string
	value yamlutil.Node
	path  yamlutil.Path
	pos   yamlutil.Pos
}

func globalVariables(file string, entries []yamlutil.Entry, allowed []string) []global {
	var declared yamlutil.Node
	for _, entry := range entries {
		if entry.Key == variablesKey {
			declared = entry.Value
		}
	}

	values, isMapping := yamlutil.Mapping(file, declared)
	if !isMapping {
		return nil
	}

	out := make([]global, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value.Key] {
			continue
		}
		seen[value.Key] = true
		out = append(out, global{
			name:  value.Key,
			value: forJob(file, value.Value, allowed),
			path:  yamlutil.Path{yamlutil.Key(variablesKey), yamlutil.Key(value.Key)},
			pos:   value.Pos,
		})
	}

	return out
}

// GitLab never carries description: or options: into a job (ADR-0132)
func forJob(file string, value yamlutil.Node, allowed []string) yamlutil.Node {
	entries, isMapping := yamlutil.Mapping(file, value)
	if !isMapping {
		return value
	}

	legal := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		legal[name] = true
	}

	out := value
	for _, entry := range entries {
		if legal[entry.Key] {
			continue
		}
		out = yamlutil.WithoutKey(out, entry.Key)
	}

	return out
}

func jobVariableKeys(dict *schema.Dict) []string {
	block, known := dict.Lookup(schema.SectionJob + "." + variablesKey)
	if !known {
		return nil
	}

	out := make([]string, 0, len(block.Children))
	for _, child := range block.Children {
		out = append(out, child.Path[strings.LastIndexByte(child.Path, '.')+1:])
	}

	return out
}

// The name, not specified: A: with nothing after it is a written variable (ADR-0131)
func jobVariables(file string, node yamlutil.Node) (map[string]bool, bool) {
	if entries, isMapping := yamlutil.Mapping(file, node); isMapping {
		names := make(map[string]bool, len(entries))
		for _, entry := range entries {
			names[entry.Key] = true
		}

		return names, true
	}

	return nil, !specified(node)
}

// Not shared with inherited: Inherit::Default and Inherit::Variables are two GitLab classes that agree today
func inheritedVariables(file string, declared yamlutil.Node, globals []global) []global {
	if declared == nil {
		return globals
	}
	entries, isMapping := yamlutil.Mapping(file, declared)
	if !isMapping {
		return globals
	}

	var (
		switched yamlutil.Node
		found    bool
	)
	for _, entry := range entries {
		if entry.Key == variablesKey {
			switched, found = entry.Value, true
		}
	}
	if !found {
		return globals
	}

	if items, isSequence := yamlutil.Sequence(switched); isSequence {
		return listedVariables(items, globals)
	}

	value, _ := yamlutil.Value(switched)
	on, boolean := value.(bool)
	if boolean && !on {
		return nil
	}

	return globals
}

func listedVariables(items []yamlutil.Node, globals []global) []global {
	named := make(map[string]bool, len(items))
	for _, item := range items {
		if name, isScalar := yamlutil.Scalar(item); isScalar {
			named[name] = true
		}
	}

	out := make([]global, 0, len(globals))
	for _, value := range globals {
		if named[value.name] {
			out = append(out, value)
		}
	}

	return out
}

func globalOrigins(file string, sink yamlutil.OriginSink, globals []global) map[string]model.Origin {
	lookup, readable := sink.(originLookup)

	out := make(map[string]model.Origin, len(globals))
	for _, value := range globals {
		in := file
		if readable {
			if o, found := lookup.Lookup(value.path.String()); found && o.Position.File != "" {
				in = o.Position.File
			}
		}
		out[value.name] = model.Origin{Kind: model.OriginGlobal, Position: model.Position{File: in}}
	}

	return out
}
