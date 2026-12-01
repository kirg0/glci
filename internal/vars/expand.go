package vars

import (
	"os"
	"slices"
	"strings"

	"github.com/kiril/glci/internal/errs"
)

const codeUndefined = "var.undefined"

type Side uint8

const (
	SideGitLab Side = iota + 1
	SidePattern
	SideInclude
	SideRunner
	SideShell
)

func (s Side) String() string {
	switch s {
	case SideGitLab:
		return "gitlab"
	case SidePattern:
		return "gitlab pattern"
	case SideInclude:
		return "gitlab include"
	case SideRunner:
		return "runner"
	case SideShell:
		return "shell"
	default:
		return "unknown"
	}
}

type Forms struct {
	Dollar        bool
	Brace         bool
	Percent       bool
	DollarEscape  bool
	PercentEscape bool
	KeepUndefined bool
}

func (s Side) Forms() Forms {
	switch s {
	case SideGitLab:
		return Forms{Dollar: true, Brace: true, Percent: true, DollarEscape: true, PercentEscape: true}
	case SidePattern:
		return Forms{Dollar: true, Brace: true, Percent: true, KeepUndefined: true}
	case SideInclude:
		return Forms{Dollar: true, Brace: true, Percent: true}
	case SideRunner:
		return Forms{Dollar: true, Brace: true, DollarEscape: true}
	case SideShell:
		return Forms{Dollar: true, Brace: true, DollarEscape: true}
	default:
		return Forms{}
	}
}

type Ref struct {
	Name       string
	Text       string
	Start, End int
}

type token struct {
	text string
	ref  bool
	name string
}

func scan(s string, f Forms) []token {
	var out []token
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out = append(out, token{text: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '$' && f.DollarEscape && i+1 < len(s) && s[i+1] == '$':
			lit.WriteString("$$")
			i += 2
			continue
		case c == '%' && f.PercentEscape && i+1 < len(s) && s[i+1] == '%':
			lit.WriteString("%%")
			i += 2
			continue
		case c == '$' && f.Dollar && nameAt(s, i+1) > 0:
			n := nameAt(s, i+1)
			flush()
			out = append(out, token{text: s[i : i+1+n], ref: true, name: s[i+1 : i+1+n]})
			i += 1 + n
			continue
		case c == '$' && f.Brace && i+1 < len(s) && s[i+1] == '{':
			if n := nameAt(s, i+2); n > 0 && i+2+n < len(s) && s[i+2+n] == '}' {
				flush()
				out = append(out, token{text: s[i : i+3+n], ref: true, name: s[i+2 : i+2+n]})
				i += 3 + n
				continue
			}
		case c == '%' && f.Percent:
			if n := nameAt(s, i+1); n > 0 && i+1+n < len(s) && s[i+1+n] == '%' {
				flush()
				out = append(out, token{text: s[i : i+2+n], ref: true, name: s[i+1 : i+1+n]})
				i += 2 + n
				continue
			}
		}
		lit.WriteByte(c)
		i++
	}
	flush()
	return out
}

func nameAt(s string, i int) int {
	n := 0
	for j := i; j < len(s); j++ {
		c := s[j]
		letter := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		digit := c >= '0' && c <= '9'
		if !letter && (!digit || n == 0) {
			break
		}
		n++
	}
	return n
}

func Refs(value string, side Side) []Ref {
	var out []Ref
	if side == SideShell {
		for _, r := range shellRefs(value) {
			out = append(out, r.Ref)
		}
		return out
	}
	at := 0
	for _, t := range scan(value, side.Forms()) {
		if t.ref {
			out = append(out, Ref{Name: t.name, Text: t.text, Start: at, End: at + len(t.text)})
		}
		at += len(t.text)
	}
	return out
}

type Lookup func(name string) (string, bool)

type Options struct {
	Strict bool
	Pos    errs.Position
}

func Expand(value string, side Side, lookup Lookup, opt Options) (string, []string, errs.List) {
	if side == SideRunner || side == SideShell {
		return expandRunner(value, lookup, opt)
	}
	return expandForms(value, side.Forms(), lookup, opt)
}

func expandForms(value string, f Forms, lookup Lookup, opt Options) (string, []string, errs.List) {
	var b strings.Builder
	var missing []string
	var list errs.List
	seen := map[string]bool{}
	for _, t := range scan(value, f) {
		if !t.ref {
			b.WriteString(t.text)
			continue
		}
		if v, ok := lookup(t.name); ok {
			b.WriteString(v)
			continue
		}
		if !seen[t.name] {
			seen[t.name] = true
			missing = append(missing, t.name)
			if opt.Strict && !f.KeepUndefined {
				list.Add(errs.Newf(codeUndefined, opt.Pos, "variable %s is not defined", t.name).
					WithHint("define it, or drop --strict-vars to expand it to the empty string"))
			}
		}
		if f.KeepUndefined {
			b.WriteString(t.text)
		}
	}
	return b.String(), missing, list
}

func expandRunner(value string, lookup Lookup, opt Options) (string, []string, errs.List) {
	var missing []string
	var list errs.List
	seen := map[string]bool{}
	out := os.Expand(value, func(name string) string {
		switch {
		case name == "$":
			return name
		case len(name) == 1 && strings.ContainsAny(name, "*#@!?-0123456789"):
			return ""
		}
		if v, ok := lookup(name); ok {
			return v
		}
		if !seen[name] {
			seen[name] = true
			missing = append(missing, name)
			if opt.Strict {
				list.Add(errs.Newf(codeUndefined, opt.Pos, "variable %s is not defined", name).
					WithHint("define it, or drop --strict-vars to expand it to the empty string"))
			}
		}
		return ""
	})
	return out, missing, list
}

func (c Collection) Expand(value string, side Side, opt Options) (string, []string, errs.List) {
	return Expand(value, side, c.Value, opt)
}

func (s *Store) Expanded(opt Options) (Collection, errs.List) {
	return s.Raw().ExpandAll(opt)
}

func (c Collection) ExpandAll(opt Options) (Collection, errs.List) {
	return c.expandAll(opt, expandMode{})
}

func (c Collection) RunnerVariables() (Collection, errs.List) {
	return c.expandAll(Options{}, expandMode{keepUndefined: true, keepRawRefs: true, keepFileRefs: true, wholeOnCycle: true})
}

type expandMode struct {
	keepUndefined bool
	keepRawRefs   bool
	keepFileRefs  bool
	wholeOnCycle  bool
}

func (c Collection) expandAll(opt Options, m expandMode) (Collection, errs.List) {
	const (
		unvisited = iota
		visiting
		done
	)
	forms := SideGitLab.Forms()
	forms.KeepUndefined = m.keepUndefined
	state := map[string]int{}
	out := map[string]string{}
	var list errs.List
	var cycles [][]string

	var visit func(name string, path []string) (string, bool)
	visit = func(name string, path []string) (string, bool) {
		v, ok := c.vars[name]
		if !ok {
			return "", false
		}
		switch state[name] {
		case done:
			return out[name], true
		case visiting:
			start := 0
			for i, n := range path {
				if n == name {
					start = i
					break
				}
			}
			if cyc := c.declared(path[start:]); !slices.ContainsFunc(cycles, func(seen []string) bool { return slices.Equal(seen, cyc) }) {
				cycles = append(cycles, cyc)
			}
			return v.Value, true
		}
		if v.Raw {
			state[name] = done
			out[name] = v.Value
			return v.Value, true
		}
		state[name] = visiting
		next := append(slices.Clip(path), name)
		lookup := func(ref string) (string, bool) {
			if r, ok := c.vars[ref]; ok && (r.Raw && m.keepRawRefs || r.File && m.keepFileRefs) {
				return "", false
			}
			return visit(ref, next)
		}
		o := opt
		if o.Pos.IsZero() {
			o.Pos = v.Pos
		}
		val, _, errsOf := expandForms(v.Value, forms, lookup, o)
		list.Append(errsOf)
		state[name] = done
		out[name] = val
		return val, true
	}
	for _, n := range c.order {
		visit(n, nil)
	}

	if m.wholeOnCycle && len(cycles) > 0 {
		var one errs.List
		one.Add(c.cycleError(cycles[0]))
		return c.clone(), one
	}
	onCycle := map[string]bool{}
	for _, cyc := range cycles {
		for _, n := range cyc {
			onCycle[n] = true
		}
		list.Add(c.cycleError(cyc))
	}

	res := Collection{vars: make(map[string]Var, len(c.vars)), order: append([]string(nil), c.order...)}
	for _, n := range c.order {
		v := c.vars[n]
		if !onCycle[n] {
			v.Value = out[n]
		}
		res.vars[n] = v
	}
	return res, list
}

func (c Collection) declared(names []string) []string {
	out := slices.Clone(names)
	slices.SortFunc(out, func(a, b string) int {
		return slices.Index(c.order, a) - slices.Index(c.order, b)
	})
	return out
}

func (c Collection) cycleError(cycle []string) errs.Error {
	return errs.New("", c.vars[cycle[0]].Pos, "circular variable reference detected: "+strings.Join(cycle, ", "))
}

func (c Collection) clone() Collection {
	res := Collection{vars: make(map[string]Var, len(c.vars)), order: append([]string(nil), c.order...)}
	for _, n := range c.order {
		res.vars[n] = c.vars[n]
	}
	return res
}

func RunnerPass(defs []Var, fileRef func(name string) string) []Var {
	table := make(map[string]Var, len(defs))
	for _, v := range defs {
		table[v.Name] = v
	}
	lookup := func(n string) (string, bool) {
		v, ok := table[n]
		if ok && v.File && fileRef != nil {
			return fileRef(n), true
		}
		return v.Value, ok
	}
	out := make([]Var, 0, len(defs))
	for _, v := range defs {
		if !v.Raw {
			v.Value, _, _ = Expand(v.Value, SideRunner, lookup, Options{})
		}
		out = append(out, v)
	}
	return out
}
