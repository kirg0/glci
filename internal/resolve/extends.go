package resolve

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const checkExtends = "cfg.extends"

const maxExtendsAncestors = 10

// +2, not +1: a node is measured only when it declares extends: itself, so extends: [] can be refused where a plain tail is not (ADR-0119)
const tooDeepPosition = maxExtendsAncestors + 2

type originLookup interface {
	Lookup(path string) (model.Origin, bool)
}

type extendsPhase struct{}

func NewExtendsPhase() Phase { return extendsPhase{} }

func (extendsPhase) ID() PhaseID { return PhaseExtends }

func (extendsPhase) Run(_ context.Context, st *State) errs.List {
	entries, isMapping := st.Files.Mapping(st.File, st.Body())
	if !isMapping {
		return errs.List{}
	}

	x := &extender{
		file:     st.File,
		files:    st.Files,
		tree:     st.Tree,
		nodes:    make(map[string]yamlutil.Node, len(entries)),
		state:    make(map[string]extendState, len(entries)),
		depths:   make(map[string]int, len(entries)),
		via:      make(map[string]string, len(entries)),
		walking:  make(map[string]bool, len(entries)),
		reported: make(map[string]bool),
	}
	if lookup, ok := st.Sink().(originLookup); ok {
		x.origins = lookup
	}

	order := make([]string, 0, len(entries))
	for _, e := range entries {
		if _, seen := x.nodes[e.Key]; !seen {
			order = append(order, e.Key)
		}
		x.nodes[e.Key] = e.Value
	}

	// Every top-level mapping, reserved keys included: extendable.rb walks each_key (ADR-0119)
	for _, name := range order {
		x.extend(name, nil)
	}

	// After the merge: it skips the nodes check reported, and no merge changes an extends: key
	x.reportDepth(order)

	if !x.diags.IsEmpty() {
		st.Halt()
	}

	return x.diags
}

type extendState int

const (
	stateUnknown extendState = iota
	statePending
	stateDone
	stateFailed
)

type extender struct {
	file    string
	files   *yamlutil.Files
	tree    *yamlutil.Tree
	nodes   map[string]yamlutil.Node
	state   map[string]extendState
	depths  map[string]int
	via     map[string]string
	heirs   map[string][]string
	walking map[string]bool
	// Not stateFailed read back: the outer call of a cycle overwrites it with stateDone
	reported map[string]bool
	origins  originLookup
	diags    errs.List
}

func (x *extender) reportDepth(order []string) {
	x.heirs = make(map[string][]string, len(order))
	for _, name := range order {
		bases, _, extensible := x.declaration(name)
		if !extensible {
			continue
		}
		for _, base := range bases {
			if !x.declared(base) {
				continue
			}
			x.heirs[base] = append(x.heirs[base], name)
		}
	}

	for _, name := range order {
		// A node both too deep and in a cycle is reported as the cycle, unlike the server (ADR-0119)
		if x.reported[name] {
			continue
		}
		// == and not >=: only the front of a violation is reported
		if _, at, extensible := x.declaration(name); extensible && x.depth(name) == tooDeepPosition {
			x.diags.Add(errs.Newf(checkExtends, at, "%s: nesting too deep in `extends`", name).
				WithHint("inheritance chain: " + strings.Join(x.chainTo(name), " -> ")))
		}
	}
}

func (x *extender) depth(name string) int {
	if d, done := x.depths[name]; done {
		return d
	}
	if x.walking[name] {
		return 0
	}

	x.walking[name] = true

	deepest, from := 0, ""
	for _, heir := range x.heirs[name] {
		// Strictly deeper: of two equal chains the heir declared first wins
		if d := x.depth(heir); d > deepest {
			deepest, from = d, heir
		}
	}

	delete(x.walking, name)

	x.depths[name] = deepest + 1
	if from != "" {
		x.via[name] = from
	}

	return deepest + 1
}

func (x *extender) chainTo(name string) []string {
	chain := []string{name}
	for at := name; ; {
		up, found := x.via[at]
		if !found {
			break
		}
		chain = append(chain, up)
		at = up
	}
	slices.Reverse(chain)

	return chain
}

func (x *extender) declared(base string) bool {
	node, present := x.nodes[base]
	if !present {
		return false
	}
	_, isMapping := yamlutil.Mapping(x.file, node)

	return isMapping
}

func (x *extender) extend(name string, ancestors []string) bool {
	switch x.state[name] {
	case stateDone:
		return true
	case stateFailed:
		return false
	case stateUnknown, statePending:
		// Pending is a cycle, which check reports
	}

	bases, at, extensible := x.declaration(name)
	if !extensible {
		x.state[name] = stateDone

		return true
	}

	if !x.check(name, bases, at, ancestors) {
		x.state[name] = stateFailed

		return false
	}

	x.state[name] = statePending
	chain := append(slices.Clone(ancestors), name)

	usable := make([]string, 0, len(bases))
	for _, base := range bases {
		if x.extend(base, chain) {
			usable = append(usable, base)
		}
	}

	// Right to left: MergeUnder keeps what is in place, and the last name of extends: wins (SPEC §9.4)
	for i := len(usable) - 1; i >= 0; i-- {
		x.merge(name, usable[i], at)
	}

	x.state[name] = stateDone

	return true
}

func (x *extender) declaration(name string) ([]string, errs.Position, bool) {
	entries, isMapping := x.files.Mapping(x.file, x.nodes[name])
	if !isMapping {
		return nil, errs.Position{}, false
	}

	for _, e := range entries {
		if e.Key != "extends" {
			continue
		}

		return extendsNames(x.file, e.Value), position(e.Pos), true
	}

	return nil, errs.Position{}, false
}

// The messages are the server's to the byte; the chain goes into the hint
func (x *extender) check(name string, bases []string, at errs.Position, ancestors []string) bool {
	var unknown, invalid []string
	for _, base := range bases {
		node, declared := x.nodes[base]
		if !declared {
			unknown = append(unknown, base)

			continue
		}
		if _, isMapping := yamlutil.Mapping(x.file, node); !isMapping {
			invalid = append(invalid, base)
		}
	}

	switch {
	case len(unknown) > 0:
		x.diags.Addf(checkExtends, at, "%s: unknown keys in `extends` (%s)", name, strings.Join(unknown, ", "))
	case len(invalid) > 0:
		x.diags.Addf(checkExtends, at, "%s: invalid base hashes in `extends` (%s)", name, strings.Join(invalid, ", "))
	case slices.Contains(ancestors, name):
		x.diags.Add(errs.Newf(checkExtends, at, "%s: circular dependency detected in `extends`", name).
			WithHint("inheritance chain: " + chainText(ancestors, name)))
	default:
		return true
	}

	x.reported[name] = true

	return false
}

func (x *extender) merge(name, base string, at errs.Position) {
	path := yamlutil.Path{yamlutil.Key(name)}
	o := model.Origin{
		Kind:     model.OriginExtend,
		Position: model.Position{File: x.fileOf(base)},
	}

	// MergeUnder, not MergeOver: MergeOver would stamp OriginExtend over the job's own keys (ADR-0037); report.Canon sorts away the key order it costs
	if err := x.tree.Merge(path, x.nodes[base], o, yamlutil.MergeUnder); err != nil {
		x.diags.Add(errs.Newf(checkExtends, at, "%s: cannot inherit from %s: %s", name, base, err).
			WithHint("this is a glci internal failure, not a GitLab message; please report it with the configuration"))
	}
}

func (x *extender) fileOf(base string) string {
	if x.origins == nil {
		return x.file
	}

	o, found := x.origins.Lookup(yamlutil.Path{yamlutil.Key(base)}.String())
	if !found || o.Position.File == "" {
		return x.file
	}

	return o.Position.File
}

func extendsNames(file string, n yamlutil.Node) []string {
	if items, isSequence := yamlutil.Sequence(n); isSequence {
		names := make([]string, 0, len(items))
		for _, item := range items {
			if fields, isMapping := yamlutil.Mapping(file, item); isMapping {
				names = append(names, "{"+symbolPairs(file, fields, "=>")+"}")
			} else if name, ok := scalarName(item); ok {
				names = append(names, name)
			}
		}

		return names
	}
	if fields, isMapping := yamlutil.Mapping(file, n); isMapping {
		names := make([]string, 0, len(fields))
		for _, field := range fields {
			names = append(names, "["+symbolPairs(file, []yamlutil.Entry{field}, ", ")+"]")
		}

		return names
	}

	if name, ok := scalarName(n); ok {
		return []string{name}
	}

	return nil
}

func symbolPairs(file string, fields []yamlutil.Entry, between string) string {
	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		parts = append(parts, rubySymbol(field.Key)+between+inspectNode(file, field.Value))
	}

	return strings.Join(parts, ", ")
}

func rubySymbol(name string) string {
	plain := regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*[?!=]?$`)
	if plain.MatchString(name) {
		return ":" + name
	}

	return ":" + yamlutil.RubyInspect(name)
}

func scalarName(n yamlutil.Node) (string, bool) {
	if isNull(n) {
		return "", false
	}

	return yamlutil.Scalar(n)
}

func chainText(ancestors []string, name string) string {
	return strings.Join(append(slices.Clone(ancestors), name), " -> ")
}
