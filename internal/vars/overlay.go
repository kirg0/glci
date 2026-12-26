package vars

import (
	"maps"
	"slices"

	"github.com/kirg0/glci/internal/model"
)

type Declared struct {
	Block  model.Variables
	Origin string
}

// Overlay gives what a fresh store on the collection, given the declared blocks at its level, answers from Raw and
// from Expanded: the base is laid and expanded once, and only what the blocks reach is expanded again
type Overlay struct {
	source   Collection
	level    Level
	base     Collection
	expanded Collection
	fast     bool
	rawBelow bool
	users    map[string][]string
	removed  map[string]Level
}

func NewOverlay(c Collection, level Level) *Overlay {
	s := NewStore()
	s.SetCollection(c)
	o := &Overlay{source: c, level: level, base: s.Raw()}

	o.fast, o.rawBelow = true, true
	for _, n := range o.base.order {
		for at := range o.base.definitions(n) {
			v := o.base.definition(n, at)
			if v.Level == level {
				o.fast = false
			}
			if at > 0 && !v.Raw {
				o.rawBelow = false
			}
		}
	}
	o.removed = make(map[string]Level, len(o.base.removed))
	for _, r := range o.base.removed {
		if r.level == level {
			o.fast = false
		}
		o.removed[r.name] = r.level
	}
	if !o.fast {
		return o
	}

	expanded, list := o.base.ExpandAll(Options{})
	if !list.IsEmpty() {
		o.fast = false

		return o
	}
	o.expanded = expanded
	o.users = map[string][]string{}
	for _, n := range o.base.order {
		for at := range o.base.definitions(n) {
			v := o.base.definition(n, at)
			if v.Raw {
				continue
			}
			for _, r := range Refs(v.Value, SideGitLab) {
				o.users[r.Name] = append(o.users[r.Name], n)
			}
		}
	}

	return o
}

// The expansion is left to the caller to ask for: a rule without changes: or exists: never reads it
func (o *Overlay) Over(layers ...Declared) (raw Collection, expanded func() Collection) {
	if !o.fast {
		return o.slow(layers)
	}

	effective, sunk, declared := o.effective(layers)
	if len(effective) == 0 && len(sunk) == 0 {
		return o.base, func() Collection { return o.expanded }
	}

	raw = o.laid(effective, sunk, declared)

	return raw, once(func() Collection {
		if out, ok := o.expand(raw, append(slices.Clip(effective), sunk...)); ok {
			return out
		}
		out, _ := raw.ExpandAll(Options{})

		return out
	})
}

// A cycle through the layer passes through a definition the layer adds, and every name on it reaches that
// definition through users. False means unproven, not cyclic: the caller expands the layer whole.
func (o *Overlay) Acyclic(layers ...Declared) bool {
	if !o.fast {
		return false
	}

	effective, sunk, declared := o.effective(layers)
	if !o.belowRefers(effective, sunk) {
		return o.winnersAcyclic(effective, declared)
	}
	changed := append(slices.Clip(effective), sunk...)

	return len(o.laid(effective, sunk, declared).cycles(o.affected(changed))) == 0
}

// False when every definition the layer leaves under a winner is raw: then no edge leaves a lower definition, and
// a cycle runs through winners alone, a self-reference not among its edges
func (o *Overlay) belowRefers(effective, sunk []string) bool {
	if !o.rawBelow || len(sunk) > 0 {
		return true
	}
	for _, n := range effective {
		if w, ok := o.base.vars[n]; ok && !w.Raw && w.Level.slot() != o.level.slot() {
			return true
		}
	}

	return false
}

func (o *Overlay) winnersAcyclic(effective []string, declared map[string]Var) bool {
	affected := o.affected(effective)
	const (
		visiting = iota + 1
		done
	)
	state := make(map[string]int, len(affected))
	var cyclic func(name string) bool
	cyclic = func(name string) bool {
		if !affected[name] {
			return false
		}
		switch state[name] {
		case visiting:
			return true
		case done:
			return false
		}
		v, ok := declared[name]
		if !ok {
			if v, ok = o.base.vars[name]; !ok {
				return false
			}
		}
		state[name] = visiting
		if !v.Raw {
			for _, r := range Refs(v.Value, SideGitLab) {
				if r.Name != name && cyclic(r.Name) {
					return true
				}
			}
		}
		state[name] = done

		return false
	}
	for _, n := range effective {
		if cyclic(n) {
			return false
		}
	}

	return true
}

// declared holds the effective names and the sunk ones, declared under a stronger base definition
func (o *Overlay) effective(layers []Declared) (effective, sunk []string, declared map[string]Var) {
	var names []string
	declared = map[string]Var{}
	for _, d := range layers {
		for _, name := range d.Block.Order {
			decl, ok := d.Block.Values[name]
			if !ok || name == "" {
				continue
			}
			if _, had := declared[name]; !had {
				names = append(names, name)
			}
			declared[name] = declaredVar(name, decl, o.level, d.Origin)
		}
	}

	for _, n := range names {
		if at, gone := o.removed[n]; gone && at < o.level {
			delete(declared, n)

			continue
		}
		if v, ok := o.base.vars[n]; ok && v.Level < o.level {
			sunk = append(sunk, n)

			continue
		}
		effective = append(effective, n)
	}

	return effective, sunk, declared
}

func (o *Overlay) affected(effective []string) map[string]bool {
	affected := make(map[string]bool, len(effective))
	queue := append([]string(nil), effective...)
	for _, n := range effective {
		affected[n] = true
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, u := range o.users[n] {
			if !affected[u] {
				affected[u] = true
				queue = append(queue, u)
			}
		}
	}

	return affected
}

func (o *Overlay) slow(layers []Declared) (Collection, func() Collection) {
	s := NewStore()
	s.SetCollection(o.source)
	for _, d := range layers {
		s.SetDeclared(o.level, d.Block, d.Origin)
	}
	raw := s.Raw()

	return raw, once(func() Collection {
		out, _ := raw.ExpandAll(Options{})

		return out
	})
}

func once(f func() Collection) func() Collection {
	var (
		done bool
		memo Collection
	)

	return func() Collection {
		if !done {
			memo, done = f(), true
		}

		return memo
	}
}

// Raw lists the levels from the lowest: the layer sits after every name of a lower level and before every higher one
func (o *Overlay) laid(effective, sunk []string, declared map[string]Var) Collection {
	shadowed := make(map[string]bool, len(effective))
	for _, n := range effective {
		shadowed[n] = true
	}

	c := Collection{vars: maps.Clone(o.base.vars), order: make([]string, 0, len(o.base.order)+len(effective)), below: maps.Clone(o.base.below), maskOnly: o.base.maskOnly}
	placed := false
	for _, n := range o.base.order {
		if !placed && o.base.vars[n].Level < o.level {
			c.order = append(c.order, effective...)
			placed = true
		}
		if !shadowed[n] {
			c.order = append(c.order, n)
		}
	}
	if !placed {
		c.order = append(c.order, effective...)
	}
	if c.below == nil {
		c.below = map[string][]Var{}
	}
	for _, n := range effective {
		v := declared[n]
		v.Masked = maskedName(n)
		c.vars[n] = v
		c.below[n] = stacked(append(o.base.stack(n), v))[1:]
	}
	for _, n := range sunk {
		c.below[n] = stacked(append(o.base.stack(n), declared[n]))[1:]
	}
	for _, r := range o.base.removed {
		if !shadowed[r.name] {
			c.removed = append(c.removed, r)
		}
	}

	return c
}

// A name that reaches none of the layer keeps its base value: the base has no cycle, so the value does not depend on
// the order of the walk. A cycle through the layer makes the answer order-dependent, and the caller walks it whole
func (o *Overlay) expand(raw Collection, effective []string) (Collection, bool) {
	affected := o.affected(effective)

	const (
		visiting = iota + 1
		done
	)
	state := map[string]int{}
	out := map[string]string{}
	cyclic := false
	var visit func(name string) (string, bool)
	visit = func(name string) (string, bool) {
		v, ok := raw.vars[name]
		if !ok {
			return "", false
		}
		if !affected[name] {
			return o.expanded.vars[name].Value, true
		}
		switch state[name] {
		case done:
			return out[name], true
		case visiting:
			cyclic = true

			return v.Value, true
		}
		if v.Raw {
			state[name], out[name] = done, v.Value

			return v.Value, true
		}
		state[name] = visiting
		val, _, _ := Expand(v.Value, SideGitLab, visit, Options{})
		state[name], out[name] = done, val

		return val, true
	}
	for _, n := range raw.order {
		if affected[n] {
			visit(n)
		}
	}
	if cyclic {
		return Collection{}, false
	}

	res := Collection{vars: maps.Clone(o.expanded.vars), order: append([]string(nil), raw.order...), maskOnly: raw.maskOnly}
	for n := range affected {
		v, ok := raw.vars[n]
		if !ok {
			continue
		}
		v.Value = out[n]
		res.vars[n] = v
	}

	return res, true
}
