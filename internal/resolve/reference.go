package resolve

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/yamlutil"
)

const checkReference = "cfg.reference"

const referenceTag = "!reference"

const referenceNodeBudget = 500_000

type referencePhase struct{}

func NewReferencePhase() Phase { return referencePhase{} }

func (referencePhase) ID() PhaseID { return PhaseReference }

func (referencePhase) Run(_ context.Context, st *State) errs.List {
	diags := resolveReferences(st)
	failed := !diags.IsEmpty()
	// Inside phase 5, not a phase of its own: the merged_yaml snapshot is taken after it and holds .pre/.post (ADR-0125)
	diags.Append(injectEdgeStages(st))
	if failed {
		st.Halt()
	}

	return diags
}

// No nesting limit: the 10 levels of GitLab docs belong to the script: family at phase 8 (ADR-0122)
func resolveReferences(st *State) errs.List {
	if st.Tree == nil {
		return errs.List{}
	}

	r := &referencer{
		file:     st.File,
		files:    st.Files,
		tree:     st.Tree,
		state:    make(map[yamlutil.Node]refState),
		tagPaths: make(map[string]bool),
		budget:   referenceNodeBudget,
	}
	if lookup, ok := st.Sink().(originLookup); ok {
		r.origins = lookup
	}

	r.collectTagPaths(nil, st.Tree.Root())
	r.walk(nil, st.Tree.Root())

	return r.diags
}

type refState int

const (
	refUnvisited refState = iota
	refPending
	refFailed
)

type referencer struct {
	file     string
	files    *yamlutil.Files
	tree     *yamlutil.Tree
	state    map[yamlutil.Node]refState
	tagPaths map[string]bool
	chain    []string
	origins  originLookup
	diags    errs.List
	budget   int
	spent    bool
}

func (r *referencer) collectTagPaths(path yamlutil.Path, n yamlutil.Node) {
	if n == nil {
		return
	}

	if name, arg, isTag := yamlutil.Tag(n); isTag {
		if name == referenceTag {
			r.tagPaths[path.String()] = true

			return
		}

		r.collectTagPaths(path, arg)

		return
	}

	if entries, isMapping := yamlutil.Mapping(r.file, n); isMapping {
		for _, e := range entries {
			r.collectTagPaths(path.Child(yamlutil.Key(e.Key)), e.Value)
		}

		return
	}

	if items, isSequence := yamlutil.Sequence(n); isSequence {
		for i, item := range items {
			r.collectTagPaths(path.Child(yamlutil.Index(i)), item)
		}
	}
}

func (r *referencer) walk(path yamlutil.Path, n yamlutil.Node) bool {
	if n == nil {
		return true
	}

	if name, arg, isTag := yamlutil.Tag(n); isTag {
		if name != referenceTag {
			return r.walk(path, arg)
		}

		return r.substitute(path, n, arg)
	}

	if entries, isMapping := yamlutil.Mapping(r.file, n); isMapping {
		resolved := true
		for _, e := range entries {
			resolved = r.walk(path.Child(yamlutil.Key(e.Key)), e.Value) && resolved
		}

		return resolved
	}

	if items, isSequence := yamlutil.Sequence(n); isSequence {
		resolved := true
		for i, item := range items {
			resolved = r.walk(path.Child(yamlutil.Index(i)), item) && resolved
		}

		return resolved
	}

	return true
}

func (r *referencer) substitute(path yamlutil.Path, tag, arg yamlutil.Node) bool {
	if r.spent {
		return false
	}

	switch r.state[tag] {
	case refFailed:
		return false
	case refUnvisited, refPending:
		// Pending is the cycle, but valid? is tested first, as in Tags::Base#resolve
	}

	at := position(r.files.NodePos(r.file, tag))

	location, valid := referenceLocation(arg)
	if !valid {
		r.fail(tag, errs.Newf(checkReference, at, "%s %s is not valid", referenceTag, inspect(r.file, arg)))

		return false
	}

	if r.state[tag] == refPending {
		r.fail(tag, errs.Newf(checkReference, at, "%s %s is part of a circular chain",
			referenceTag, inspectStrings(location)).
			WithHint("reference chain: "+strings.Join(append(slices.Clone(r.chain), inspectStrings(location)), " -> ")))

		return false
	}

	r.state[tag] = refPending
	r.chain = append(r.chain, inspectStrings(location))
	defer func() { r.chain = r.chain[:len(r.chain)-1] }()

	target, targetPath, found := r.at(location)
	if found && !r.walk(targetPath, target) {
		r.state[tag] = refFailed

		return false
	}
	if found {
		// Re-read: the walk may have replaced the target, and Set plants a copy
		target, found = r.tree.At(targetPath)
	}

	if !found || !truthy(r.file, target) {
		r.fail(tag, errs.Newf(checkReference, at, "%s %s could not be found",
			referenceTag, inspectStrings(location)))

		return false
	}

	r.budget -= nodeCount(r.file, target, r.budget)
	if r.budget < 0 {
		r.spent = true
		r.fail(tag, errs.New(checkReference, at,
			"!reference expansion node budget exhausted, the configuration expands to too many nodes"))

		return false
	}

	o := model.Origin{
		Kind:     model.OriginReference,
		Position: model.Position{File: r.fileOf(location[0])},
	}
	// Planted whole: a sequence lands nested, not flattened (ADR-0121)
	if err := r.tree.Set(path, target, o); err != nil {
		r.fail(tag, errs.Newf(checkReference, at, "%s %s cannot be substituted: %s",
			referenceTag, inspectStrings(location), err).
			WithHint("this is a glci internal failure, not a GitLab message; please report it with the configuration"))

		return false
	}

	delete(r.state, tag)

	return true
}

func nodeCount(file string, n yamlutil.Node, limit int) int {
	count := 0

	var visit func(n yamlutil.Node)
	visit = func(n yamlutil.Node) {
		if n == nil || count > limit {
			return
		}
		count++

		if _, arg, isTag := yamlutil.Tag(n); isTag {
			visit(arg)

			return
		}

		if entries, isMapping := yamlutil.Mapping(file, n); isMapping {
			for _, e := range entries {
				count++
				visit(e.Value)
			}

			return
		}

		if items, isSequence := yamlutil.Sequence(n); isSequence {
			for _, item := range items {
				visit(item)
			}
		}
	}
	visit(n)

	return count
}

func (r *referencer) fail(tag yamlutil.Node, e errs.Error) {
	r.state[tag] = refFailed
	r.diags.Add(e)
}

func (r *referencer) at(location []string) (yamlutil.Node, yamlutil.Path, bool) {
	node := r.tree.Root()
	path := make(yamlutil.Path, 0, len(location))

	for _, key := range location {
		// A tag on the way is a miss as the document was written: the server digs a tree it never writes to (SPEC §9.5)
		if _, _, isTag := yamlutil.Tag(node); isTag {
			return nil, nil, false
		}
		if len(path) > 0 && r.tagPaths[path.String()] {
			return nil, nil, false
		}

		entries, isMapping := yamlutil.Mapping(r.file, node)
		if !isMapping {
			return nil, nil, false
		}

		value, found := entryValue(entries, key)
		if !found {
			return nil, nil, false
		}

		node = value
		path = append(path, yamlutil.Key(key))
	}

	return node, path, true
}

func (r *referencer) fileOf(name string) string {
	if r.origins == nil {
		return r.file
	}

	o, found := r.origins.Lookup(yamlutil.Path{yamlutil.Key(name)}.String())
	if !found || o.Position.File == "" {
		return r.file
	}

	return o.Position.File
}

func entryValue(entries []yamlutil.Entry, key string) (yamlutil.Node, bool) {
	for _, e := range entries {
		if e.Key == key {
			return e.Value, true
		}
	}

	return nil, false
}

func referenceLocation(arg yamlutil.Node) ([]string, bool) {
	items, isSequence := yamlutil.Sequence(arg)
	if !isSequence || len(items) == 0 {
		return nil, false
	}

	location := make([]string, 0, len(items))
	for _, item := range items {
		// Value, not Scalar: [1] is not a list of strings to the server
		value, decoded := yamlutil.Value(item)
		if !decoded {
			return nil, false
		}
		key, isString := value.(string)
		if !isString {
			return nil, false
		}
		location = append(location, key)
	}

	return location, true
}

func truthy(file string, n yamlutil.Node) bool {
	if n == nil {
		return false
	}

	if _, isMapping := yamlutil.Mapping(file, n); isMapping {
		return true
	}
	if _, isSequence := yamlutil.Sequence(n); isSequence {
		return true
	}

	value, decoded := yamlutil.Value(n)
	if !decoded {
		return true
	}

	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	default:
		return true
	}
}

// scalar.presence || map.presence || seq, measured: "!reference 1" prints "1", "!reference [1]" prints 1
func inspect(file string, arg yamlutil.Node) string {
	if arg == nil {
		return "nil"
	}

	if entries, isMapping := yamlutil.Mapping(file, arg); isMapping {
		if len(entries) == 0 {
			return "nil"
		}

		return inspectMapping(file, entries)
	}

	if items, isSequence := yamlutil.Sequence(arg); isSequence {
		return inspectSequence(file, items)
	}

	if text, isScalar := yamlutil.Scalar(arg); isScalar && text != "" {
		return inspectString(text)
	}

	return "nil"
}

func inspectNode(file string, n yamlutil.Node) string {
	if entries, isMapping := yamlutil.Mapping(file, n); isMapping {
		return inspectMapping(file, entries)
	}

	if items, isSequence := yamlutil.Sequence(n); isSequence {
		return inspectSequence(file, items)
	}

	value, decoded := yamlutil.Value(n)
	if !decoded {
		return "nil"
	}

	switch v := value.(type) {
	case nil:
		return "nil"
	case string:
		return inspectString(v)
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float64:
		return yamlutil.RubyFloat(v)
	default:
		return "nil"
	}
}

func inspectSequence(file string, items []yamlutil.Node) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, inspectNode(file, item))
	}

	return "[" + strings.Join(parts, ", ") + "]"
}

// No spaces around =>: Ruby up to 3.3, as the measured instance prints it
func inspectMapping(file string, entries []yamlutil.Entry) string {
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, inspectString(e.Key)+"=>"+inspectNode(file, e.Value))
	}

	return "{" + strings.Join(parts, ", ") + "}"
}

func inspectStrings(location []string) string {
	parts := make([]string, 0, len(location))
	for _, key := range location {
		parts = append(parts, inspectString(key))
	}

	return "[" + strings.Join(parts, ", ") + "]"
}

func inspectString(s string) string {
	return strconv.Quote(s)
}
