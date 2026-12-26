package resolve

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/kirg0/glci/internal/errs"
)

type entryKind int

const (
	entryLeaf entryKind = iota
	entryRoot
	entryJobs
	entryJob
	entryDefault
	entryWorkflow
	entryRules
	entryRule
	entryComposed
	entryProcessor
	entryArtifacts
	entryBeside
	entryEnvironment
	entryTrigger
	entryIncludes
	entryInclude
	entryIncludeRules
	entryIncludeRule
	entryChanges
)

type entryShape struct {
	gates        bool
	splits       bool
	attributes   []string
	children     map[string]entryKind
	items        entryKind
	afterEntries bool
	first        bool
	beside       bool
	order        []string
}

const (
	dependenciesKey       = "dependencies"
	manualConfirmationKey = "manual_confirmation"
	publishKey            = "publish"
	extendsKey            = "extends"
	resourceGroupKey      = "resource_group"
	interruptibleKey      = "interruptible"
	parallelKey           = "parallel"
	artifactsKey          = "artifacts"
	includeKey            = "include"
	artifactKey           = "artifact"
	actionKey             = "action"
)

const (
	ownName        = "name"
	ownRulesMixed  = "rules mixed"
	ownUnknownKeys = "unknown keys"
	ownForm        = "form"
)

// Entry::Processable validates before Entry::Job, each in the order its validators are declared
func jobOwnOrder() []string {
	return []string{
		ownName,
		scriptKey + ", " + triggerKey,
		runKey + ", " + triggerKey,
		ownRulesMixed,
		extendsKey, rulesKey, resourceGroupKey,
		ownUnknownKeys,
		scriptKey + ", " + runKey,
		beforeScriptKey + ", " + runKey,
		afterScriptKey + ", " + runKey,
		scriptKey,
		whenKey, dependenciesKey, allowFailureKey, manualConfirmationKey, runKey,
		startInKey,
		publishKey,
	}
}

// An entry refused by its own validation composes no children; only refusals taken from the server have a row: ADR-0204
func entryShapes() map[entryKind]entryShape {
	return map[entryKind]entryShape{
		entryRoot: {
			splits:   true,
			children: map[string]entryKind{workflowKey: entryWorkflow, defaultKey: entryDefault},
		},
		entryJobs: {gates: true},
		entryJob: {
			gates:  true,
			splits: true,
			order:  jobOwnOrder(),
			attributes: []string{
				whenKey, dependenciesKey, allowFailureKey, manualConfirmationKey, runKey,
				startInKey, publishKey, extendsKey, resourceGroupKey,
			},
			children: map[string]entryKind{
				rulesKey: entryRules, artifactsKey: entryArtifacts,
				environmentKey: entryEnvironment, triggerKey: entryTrigger,
			},
		},
		entryDefault: {
			gates:    true,
			splits:   true,
			children: map[string]entryKind{artifactsKey: entryArtifacts},
		},
		entryArtifacts: {
			gates:  true,
			splits: true,
			attributes: []string{
				nameKey, "untracked", pathsKey, whenKey, expireInKey, "expose_as", "exclude", "public", "access",
			},
		},
		entryWorkflow: {
			gates:      true,
			splits:     true,
			attributes: []string{nameKey},
			children:   map[string]entryKind{rulesKey: entryRules},
		},
		entryRules:        {gates: true, items: entryRule},
		entryEnvironment:  {order: []string{ownForm, ownName, ownUnknownKeys, actionKey}},
		entryChanges:      {order: []string{ownUnknownKeys}},
		entryTrigger:      {splits: true, children: map[string]entryKind{includeKey: entryIncludes}},
		entryIncludes:     {items: entryInclude},
		entryIncludeRules: {gates: true, items: entryIncludeRule},
		entryInclude: {
			gates:    true,
			splits:   true,
			children: map[string]entryKind{rulesKey: entryIncludeRules},
			order:    []string{ownUnknownKeys, artifactKey, rulesKey},
		},
		entryIncludeRule: {
			gates:      true,
			splits:     true,
			attributes: []string{ifKey, whenKey},
			children:   map[string]entryKind{changesKey: entryChanges},
			order:      []string{ownUnknownKeys, ifKey, whenKey},
		},
		entryProcessor: {afterEntries: true, first: true},
		entryBeside:    {beside: true},
		entryRule: {
			gates:      true,
			splits:     true,
			attributes: []string{ifKey, whenKey, allowFailureKey, interruptibleKey, startInKey},
			children:   map[string]entryKind{changesKey: entryChanges},
		},
	}
}

type entryNode struct {
	parent int
	kind   entryKind
}

type entryName struct {
	parent int
	key    string
}

type entryTree struct {
	shapes map[entryKind]entryShape
	nodes  []entryNode
	named  map[entryName]int
}

const rootEntry = 0

func newEntryTree() *entryTree {
	return &entryTree{
		shapes: entryShapes(),
		nodes:  []entryNode{{parent: rootEntry, kind: entryRoot}},
		named:  make(map[entryName]int),
	}
}

func (e *entryTree) add(parent int, kind entryKind) int {
	e.nodes = append(e.nodes, entryNode{parent: parent, kind: kind})

	return len(e.nodes) - 1
}

func (e *entryTree) child(parent int, key string) int {
	shape := e.shapes[e.nodes[parent].kind]
	if !shape.splits || slices.Contains(shape.attributes, key) {
		return parent
	}

	return e.keyed(parent, key, shape.children[key])
}

func (e *entryTree) item(parent, index int) int {
	kind := e.shapes[e.nodes[parent].kind].items
	if kind == entryLeaf {
		return parent
	}

	return e.keyed(parent, strconv.Itoa(index), kind)
}

func (e *entryTree) keyed(parent int, key string, kind entryKind) int {
	name := entryName{parent: parent, key: key}
	if n, found := e.named[name]; found {
		return n
	}
	n := e.add(parent, kind)
	e.named[name] = n

	return n
}

func (e *entryTree) parentOf(n int) int {
	return e.nodes[n].parent
}

type ledger struct {
	list    errs.List
	owners  []int
	labels  []string
	lowered []int
	at      int
	label   string
}

func (l *ledger) Add(e errs.Error) {
	l.addTo(l.at, e)
}

func (l *ledger) Append(other errs.List) {
	for _, e := range other.Errs {
		l.Add(e)
	}
}

func (l *ledger) addTo(node int, e errs.Error) {
	l.list.Add(e)
	l.owners = append(l.owners, node)
	l.labels = append(l.labels, l.label)
}

func (l *ledger) lower() {
	l.lowered = append(l.lowered, l.at)
}

type withheld struct {
	first   []string
	refused []string
}

func (l *ledger) refusals(tree *entryTree) []bool {
	refused := make([]bool, len(tree.nodes))
	for _, n := range slices.Concat(l.owners, l.lowered) {
		if tree.shapes[tree.nodes[n].kind].gates {
			refused[n] = true
		}
	}

	return refused
}

func (l *ledger) failsWithin(tree *entryTree, node int) bool {
	for _, n := range slices.Concat(l.owners, l.lowered) {
		if n == node || descends(tree, n, node) {
			return true
		}
	}

	return false
}

func (l *ledger) settle(tree *entryTree) (errs.List, withheld) {
	refused := l.refusals(tree)
	after := func(n int) bool { return tree.shapes[tree.nodes[n].kind].afterEntries }

	entryFailed := false
	for _, n := range slices.Concat(l.owners, l.lowered) {
		if !after(n) && !silenced(tree, refused, n) {
			entryFailed = true
		}
	}

	var held withheld
	taken := make(map[int]bool)
	var kept []int
	for i := range l.list.Errs {
		n, code := l.owners[i], l.list.Errs[i].Code
		switch {
		case silenced(tree, refused, n):
			continue
		case entryFailed && after(n):
			held.refused = withCode(held.refused, code)

			continue
		case tree.shapes[tree.nodes[n].kind].first && taken[n]:
			held.first = withCode(held.first, code)

			continue
		}
		taken[n] = true
		kept = append(kept, i)
	}
	for _, i := range slices.Clone(kept) {
		if tree.shapes[tree.nodes[l.owners[i]].kind].beside {
			kept = l.placeBeside(tree, slices.DeleteFunc(kept, func(k int) bool { return k == i }), i)
		}
	}
	l.orderOwn(tree, kept)

	var out errs.List
	for _, i := range kept {
		out.Add(l.list.Errs[i])
	}

	return out, held
}

func (l *ledger) orderOwn(tree *entryTree, kept []int) {
	rank := func(i int) int {
		order := tree.shapes[tree.nodes[l.owners[i]].kind].order
		if r := slices.Index(order, l.labels[i]); r >= 0 {
			return r
		}

		return len(order)
	}

	var nodes []int
	slots := make(map[int][]int)
	for at, i := range kept {
		n := l.owners[i]
		if tree.shapes[tree.nodes[n].kind].order == nil {
			continue
		}
		if _, seen := slots[n]; !seen {
			nodes = append(nodes, n)
		}
		slots[n] = append(slots[n], at)
	}
	for _, n := range nodes {
		own := make([]int, len(slots[n]))
		for j, at := range slots[n] {
			own[j] = kept[at]
		}
		slices.SortStableFunc(own, func(a, b int) int { return cmp.Compare(rank(a), rank(b)) })
		for j, at := range slots[n] {
			kept[at] = own[j]
		}
	}
}

func withCode(codes []string, code string) []string {
	if slices.Contains(codes, code) {
		return codes
	}

	return append(codes, code)
}

func (l *ledger) placeBeside(tree *entryTree, kept []int, i int) []int {
	entry := tree.parentOf(l.owners[i])
	at := slices.IndexFunc(kept, func(k int) bool { return k > i })
	if at < 0 {
		at = len(kept)
	}
	if own := lastIndex(kept, func(k int) bool { return l.owners[k] == entry }); own >= 0 {
		at = own + 1
	} else if below := slices.IndexFunc(kept, func(k int) bool { return descends(tree, l.owners[k], entry) }); below >= 0 {
		at = below
	}

	return slices.Insert(kept, at, i)
}

func lastIndex(s []int, f func(int) bool) int {
	for i := len(s) - 1; i >= 0; i-- {
		if f(s[i]) {
			return i
		}
	}

	return -1
}

func descends(tree *entryTree, n, ancestor int) bool {
	for n != rootEntry {
		n = tree.parentOf(n)
		if n == ancestor {
			return true
		}
	}

	return false
}

func silenced(tree *entryTree, refused []bool, n int) bool {
	if tree.shapes[tree.nodes[n].kind].beside {
		n = tree.parentOf(n)
	}
	for n != rootEntry {
		n = tree.parentOf(n)
		if refused[n] {
			return true
		}
	}

	return false
}

func (t *typer) within(node int) func() {
	back := t.diags.at
	t.diags.at = node

	return func() { t.diags.at = back }
}

func (t *typer) labelled(label string) func() {
	back := t.diags.label
	t.diags.label = label

	return func() { t.diags.label = back }
}
