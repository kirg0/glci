package profile

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/errs"
)

type Profile struct {
	Name string
	// The profile itself first, its root ancestor last.
	Chain       []string
	Description string
	Source      string
	Ref         string
	// Nil when no profile of the chain states it: the flags of the run decide then
	Tag       *bool
	Protected *bool
	BaseRef   string
	Changes   []string
	Variables map[string]string
	Unset     []string
	Manual    []string
}

func Resolve(defs map[string]config.Profile, keys config.Keys) (map[string]Profile, errs.List) {
	names := slices.Sorted(maps.Keys(defs))
	cycles := findCycles(defs, names)

	var list errs.List
	broken := make(map[string]bool, len(defs))
	for _, name := range names {
		def := defs[name]
		if def.Extends != "" {
			if _, ok := defs[def.Extends]; !ok {
				list.Add(errs.Newf("", keys.Pos(at(name, "extends")),
					"profile %q extends %q, which is not defined", name, def.Extends))
				broken[name] = true
			}
		}
		if loop, ok := cycles[name]; ok {
			list.Add(errs.Newf("", keys.Pos(at(name, "extends")),
				"profiles extend each other in a cycle: %s", strings.Join(slices.Concat(loop, loop[:1]), " -> ")))
		}
		if checkUnset(name, def, keys, &list) {
			broken[name] = true
		}
	}
	for _, loop := range cycles {
		for _, name := range loop {
			broken[name] = true
		}
	}

	r := resolver{defs: defs, broken: broken, done: make(map[string]Profile, len(defs))}
	for _, name := range names {
		r.resolve(name)
	}

	return r.done, list
}

func at(name, field string) string {
	return "profiles." + name + "." + field
}

func checkUnset(name string, def config.Profile, keys config.Keys, list *errs.List) bool {
	failed := false
	reported := make(map[string]bool)
	for i, v := range def.Unset {
		if _, set := def.Variables[v]; !set || reported[v] {
			continue
		}
		reported[v] = true
		failed = true
		list.Add(errs.Newf("", keys.Pos(fmt.Sprintf("%s[%d]", at(name, "unset"), i)),
			"profile %q both sets and unsets variable %q", name, v))
	}

	return failed
}

const (
	unseen = iota
	walking
	walked
)

func findCycles(defs map[string]config.Profile, names []string) map[string][]string {
	state := make(map[string]int, len(defs))
	cycles := make(map[string][]string)
	for _, start := range names {
		var path []string
		for name := start; name != ""; name = defs[name].Extends {
			if _, ok := defs[name]; !ok || state[name] == walked {
				break
			}
			if state[name] == walking {
				loop := path[slices.Index(path, name):]
				first := slices.Index(loop, slices.Min(loop))
				loop = slices.Concat(loop[first:], loop[:first])
				cycles[loop[0]] = loop

				break
			}
			state[name] = walking
			path = append(path, name)
		}
		for _, name := range path {
			state[name] = walked
		}
	}

	return cycles
}

type resolver struct {
	defs   map[string]config.Profile
	broken map[string]bool
	done   map[string]Profile
}

func (r *resolver) resolve(name string) bool {
	if _, ok := r.done[name]; ok {
		return true
	}
	if r.broken[name] {
		return false
	}
	def := r.defs[name]
	var parent Profile
	if def.Extends != "" {
		if !r.resolve(def.Extends) {
			r.broken[name] = true

			return false
		}
		parent = r.done[def.Extends]
	}
	r.done[name] = inherit(name, def, parent)

	return true
}

func inherit(name string, def config.Profile, parent Profile) Profile {
	return Profile{
		Name:        name,
		Chain:       append([]string{name}, parent.Chain...),
		Description: def.Description,
		Source:      cmp.Or(def.Source, parent.Source),
		Ref:         cmp.Or(def.Ref, parent.Ref),
		BaseRef:     cmp.Or(def.BaseRef, parent.BaseRef),
		Tag:         flag(def.Tag, parent.Tag),
		Protected:   flag(def.Protected, parent.Protected),
		Changes:     list(def.Changes, parent.Changes),
		Manual:      list(def.Manual, parent.Manual),
		Unset:       unset(def, parent.Unset),
		Variables:   variables(def, parent.Variables),
	}
}

func flag(own, inherited *bool) *bool {
	if own != nil {
		return new(*own)
	}
	if inherited != nil {
		return new(*inherited)
	}

	return nil
}

func unset(def config.Profile, inherited []string) []string {
	if inherited == nil && def.Unset == nil {
		return nil
	}
	out := slices.DeleteFunc(slices.Concat(inherited, def.Unset), func(v string) bool {
		_, set := def.Variables[v]

		return set
	})
	slices.Sort(out)

	return slices.Compact(out)
}

func list(own, inherited []string) []string {
	if own != nil {
		return slices.Clone(own)
	}

	return slices.Clone(inherited)
}

func variables(def config.Profile, inherited map[string]string) map[string]string {
	if inherited == nil && def.Variables == nil {
		return nil
	}
	out := maps.Clone(inherited)
	if out == nil {
		out = make(map[string]string, len(def.Variables))
	}
	for _, v := range def.Unset {
		delete(out, v)
	}
	maps.Copy(out, def.Variables)

	return out
}
