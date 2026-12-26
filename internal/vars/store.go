package vars

import (
	"cmp"
	"maps"
	"slices"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
)

type Level uint8

const (
	LevelCLI Level = iota + 1
	LevelVarFile
	LevelProfile
	LevelSecret
	LevelSaved
	LevelDotenv
	LevelRule
	LevelJob
	LevelGlobal
	LevelHost
	LevelPredefined
)

const levelCount = int(LevelPredefined)

func Levels() []Level {
	out := make([]Level, 0, levelCount)
	for l := LevelCLI; l <= LevelPredefined; l++ {
		out = append(out, l)
	}
	return out
}

func (l Level) String() string {
	switch l {
	case LevelCLI:
		return "--var"
	case LevelVarFile:
		return "--var-file"
	case LevelProfile:
		return "profile"
	case LevelSecret:
		return "secret"
	case LevelSaved:
		return "config"
	case LevelDotenv:
		return "dotenv"
	case LevelRule:
		return "rules:variables"
	case LevelJob:
		return "job"
	case LevelGlobal:
		return "global"
	case LevelHost:
		return "host environment"
	case LevelPredefined:
		return "predefined"
	default:
		return "unknown"
	}
}

func (l Level) valid() bool {
	return l >= LevelCLI && l <= LevelPredefined
}

// GitLab merges the job's variables, its rules:variables and the global ones into one yaml_variables item per name
func (l Level) slot() Level {
	switch l {
	case LevelRule, LevelJob, LevelGlobal:
		return LevelGlobal
	default:
		return l
	}
}

func stacked(defs []Var) []Var {
	sorted := slices.SortedStableFunc(slices.Values(defs), func(a, b Var) int { return cmp.Compare(a.Level, b.Level) })
	var out []Var
	for _, v := range sorted {
		if !slices.ContainsFunc(out, func(k Var) bool { return k.Level.slot() == v.Level.slot() }) {
			out = append(out, v)
		}
	}
	return out
}

type Var struct {
	Name   string
	Value  string
	Raw    bool
	Masked bool
	File   bool
	// Value is MaskText in place of a secret that is not read here
	Withheld bool
	Level    Level
	Source   Source
	Origin   string
	Pos      errs.Position
}

type layer struct {
	values map[string]Var
	order  []string
	unset  map[string]string
}

type Store struct {
	layers   [levelCount]layer
	maskOnly []Var
}

func NewStore() *Store {
	s := &Store{}
	for i := range s.layers {
		s.layers[i] = layer{values: map[string]Var{}, unset: map[string]string{}}
	}
	return s
}

func (s *Store) at(l Level) *layer {
	return &s.layers[int(l)-1]
}

// MaskOnly gives a collection values to hide in a text and to read nowhere else
func (s *Store) MaskOnly(defs ...Var) {
	s.maskOnly = append(s.maskOnly, defs...)
}

func (s *Store) Set(v Var) {
	if !v.Level.valid() || v.Name == "" {
		return
	}
	ly := s.at(v.Level)
	if _, ok := ly.values[v.Name]; !ok {
		ly.order = append(ly.order, v.Name)
	}
	delete(ly.unset, v.Name)
	ly.values[v.Name] = v
}

func (s *Store) SetDeclared(level Level, block model.Variables, origin string) {
	for _, name := range block.Order {
		decl, ok := block.Values[name]
		if !ok {
			continue
		}
		s.Set(declaredVar(name, decl, level, origin))
	}
}

func declaredVar(name string, decl model.Variable, level Level, origin string) Var {
	return Var{
		Name:   name,
		Value:  decl.Value,
		Raw:    decl.Expand != nil && !*decl.Expand,
		Level:  level,
		Source: SourceDeclared,
		Origin: origin,
		Pos:    errs.At(decl.Pos.File, decl.Pos.Line, decl.Pos.Col),
	}
}

func (s *Store) Unset(level Level, name, reason string) {
	if !level.valid() || name == "" {
		return
	}
	ly := s.at(level)
	if _, ok := ly.values[name]; ok {
		delete(ly.values, name)
		ly.order = slices.DeleteFunc(ly.order, func(n string) bool { return n == name })
	}
	ly.unset[name] = reason
}

func (s *Store) Lookup(name string) (Var, bool) {
	for i := range s.layers {
		ly := &s.layers[i]
		if v, ok := ly.values[name]; ok {
			v.Masked = v.Masked || maskedName(name)
			return v, true
		}
		if _, gone := ly.unset[name]; gone {
			return Var{}, false
		}
	}
	return Var{}, false
}

func (s *Store) Removed(name string) (Level, string, bool) {
	for i := range s.layers {
		ly := &s.layers[i]
		if _, ok := ly.values[name]; ok {
			return 0, "", false
		}
		if why, gone := ly.unset[name]; gone {
			return Level(i + 1), why, true
		}
	}
	return 0, "", false
}

func (s *Store) Definitions(name string) []Var {
	var out []Var
	for i := range s.layers {
		ly := &s.layers[i]
		if v, ok := ly.values[name]; ok {
			out = append(out, v)
		}
		if _, gone := ly.unset[name]; gone {
			break
		}
	}
	return out
}

func (s *Store) Names() []string {
	seen := map[string]struct{}{}
	for i := range s.layers {
		for _, n := range s.layers[i].order {
			seen[n] = struct{}{}
		}
	}
	var out []string
	for _, n := range slices.Sorted(maps.Keys(seen)) {
		if _, ok := s.Lookup(n); ok {
			out = append(out, n)
		}
	}
	return out
}

func (s *Store) Raw() Collection {
	c := Collection{vars: map[string]Var{}, below: map[string][]Var{}, maskOnly: slices.Clone(s.maskOnly)}
	for i := len(s.layers) - 1; i >= 0; i-- {
		for _, n := range s.layers[i].order {
			v, ok := s.Lookup(n)
			if !ok || v.Level != Level(i+1) {
				continue
			}
			if _, dup := c.vars[n]; !dup {
				c.order = append(c.order, n)
			}
			c.vars[n] = v
			if below := stacked(s.Definitions(n))[1:]; len(below) > 0 {
				c.below[n] = below
			}
		}
		for _, n := range slices.Sorted(maps.Keys(s.layers[i].unset)) {
			if level, why, gone := s.Removed(n); gone && level == Level(i+1) {
				c.removed = append(c.removed, removal{name: n, level: level, reason: why})
			}
		}
	}
	return c
}

func (s *Store) SetCollection(c Collection) {
	c = c.settled()
	s.MaskOnly(c.maskOnly...)
	for _, r := range c.removed {
		s.Unset(r.level, r.name, r.reason)
	}
	for _, n := range c.order {
		s.Set(c.vars[n])
		for _, v := range c.below[n] {
			s.Set(v)
		}
	}
}

type removal struct {
	name   string
	level  Level
	reason string
}

type Collection struct {
	vars  map[string]Var
	order []string
	// Definitions under the winner, from the strongest, one per slot: a self-reference expands the next one down
	below map[string][]Var
	// Unsets carried to a store built on the collection: a lower level of that store must stay hidden
	removed  []removal
	maskOnly []Var
	under    *underlay
}

func NewCollection(defs []Var) Collection {
	c := Collection{vars: map[string]Var{}}
	for _, v := range defs {
		if _, dup := c.vars[v.Name]; !dup {
			c.order = append(c.order, v.Name)
		}
		c.vars[v.Name] = v
	}
	return c
}

func (c Collection) Lookup(name string) (Var, bool) {
	if v, ok := c.vars[name]; ok {
		return v, true
	}
	return c.under.lookup(name)
}

func (c Collection) Value(name string) (string, bool) {
	v, ok := c.Lookup(name)
	return v.Value, ok
}

type Definedness uint8

const (
	NotDefined Definedness = iota
	DefinedEmpty
	DefinedNonEmpty
)

func (d Definedness) String() string {
	switch d {
	case NotDefined:
		return "not defined"
	case DefinedEmpty:
		return "defined empty"
	case DefinedNonEmpty:
		return "defined non-empty"
	default:
		return "unknown"
	}
}

func (c Collection) Definedness(name string) Definedness {
	v, ok := c.Lookup(name)
	switch {
	case !ok:
		return NotDefined
	case v.Value == "":
		return DefinedEmpty
	default:
		return DefinedNonEmpty
	}
}

func (c Collection) Vars() []Var {
	c = c.settled()
	out := make([]Var, 0, len(c.order))
	for _, n := range c.order {
		out = append(out, c.vars[n])
	}
	return out
}

func (c Collection) Len() int {
	return len(c.settled().order)
}
