package vars

import (
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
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
	c = c.settled()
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
	mayCycle := c.lowerRefs()

	type lowerKey struct {
		name string
		at   int
	}
	lowerOut := map[lowerKey]string{}
	var hidden []Var
	var visit func(name string) (string, bool)
	var lower func(name string, at int) (string, bool)
	lookupIn := func(name string, at int) Lookup {
		return func(ref string) (string, bool) {
			if ref == name {
				return lower(name, at)
			}
			if r, ok := c.vars[ref]; ok && (r.Raw && m.keepRawRefs || r.File && m.keepFileRefs) {
				mayCycle = mayCycle || !r.Raw
				return "", false
			}
			return visit(ref)
		}
	}
	expandOne := func(v Var, lookup Lookup) string {
		o := opt
		if o.Pos.IsZero() {
			o.Pos = v.Pos
		}
		val, _, errsOf := expandForms(v.Value, forms, lookup, o)
		list.Append(errsOf)
		return val
	}
	lower = func(name string, at int) (string, bool) {
		defs := c.below[name]
		if at >= len(defs) {
			return "", false
		}
		key := lowerKey{name: name, at: at}
		if val, ok := lowerOut[key]; ok {
			return val, true
		}
		v := defs[at]
		if !v.Raw {
			v.Value = expandOne(v, lookupIn(name, at+1))
		}
		lowerOut[key] = v.Value
		// The winner now holds the value of the secret under it, and carries no mark of one
		v.Masked = v.Masked || maskedName(name)
		if v.Masked || v.File {
			hidden = append(hidden, v)
		}
		return v.Value, true
	}
	visit = func(name string) (string, bool) {
		v, ok := c.vars[name]
		if !ok {
			return "", false
		}
		switch state[name] {
		case done:
			return out[name], true
		case visiting:
			mayCycle = true
			return v.Value, true
		}
		if v.Raw {
			state[name] = done
			out[name] = v.Value
			return v.Value, true
		}
		state[name] = visiting
		val := expandOne(v, lookupIn(name, 0))
		state[name] = done
		out[name] = val
		return val, true
	}
	for _, n := range c.order {
		visit(n)
	}

	var cycles [][]string
	if mayCycle {
		cycles = c.cycles(nil)
	}
	if len(cycles) == 0 {
		return c.expanded(out, nil, hidden), list
	}
	if m.wholeOnCycle {
		var one errs.List
		one.Add(c.cycleError(cycles))
		return c.clone(), one
	}
	onCycle := map[string]bool{}
	for _, cyc := range cycles {
		for _, n := range cyc {
			onCycle[n] = true
		}
	}
	list.Add(c.cycleError(cycles))
	return c.expanded(out, onCycle, hidden), list
}

func (c Collection) expanded(out map[string]string, onCycle map[string]bool, hidden []Var) Collection {
	res := Collection{vars: make(map[string]Var, len(c.vars)), order: append([]string(nil), c.order...), maskOnly: slices.Concat(c.maskOnly, hidden)}
	for _, n := range c.order {
		v := c.vars[n]
		if !onCycle[n] {
			v.Value = out[n]
		}
		res.vars[n] = v
	}
	return res
}

// Without a lower definition that refers to a name, every edge is one the walk of expandAll follows, and the walk
// meets each cycle as a name still being expanded
func (c Collection) lowerRefs() bool {
	for _, defs := range c.below {
		for _, v := range defs {
			if !v.Raw && strings.ContainsAny(v.Value, "$%") {
				return true
			}
		}
	}
	return false
}

func (c Collection) definitions(name string) int {
	if _, ok := c.vars[name]; !ok {
		return 0
	}
	return 1 + len(c.below[name])
}

func (c Collection) Stack(name string) []Var {
	v, ok := c.vars[name]
	if !ok {
		return nil
	}
	return append([]Var{v}, c.below[name]...)
}

func (c Collection) definition(name string, at int) Var {
	if at == 0 {
		return c.vars[name]
	}
	return c.below[name][at-1]
}

// A reference is an edge to every definition of the name: a lone self-reference is a component of one, which is
// not a cycle, while two definitions of A that both refer to A form one
func (c Collection) cycles(only map[string]bool) [][]string {
	type node struct {
		name string
		at   int
	}
	index := map[node]int{}
	low := map[node]int{}
	onStack := map[node]bool{}
	var stack []node
	var out [][]string
	next := 0

	var connect func(n node)
	connect = func(n node) {
		index[n], low[n] = next, next
		next++
		stack = append(stack, n)
		onStack[n] = true
		if v := c.definition(n.name, n.at); !v.Raw {
			for _, r := range Refs(v.Value, SideGitLab) {
				if only != nil && !only[r.Name] {
					continue
				}
				for at := range c.definitions(r.Name) {
					child := node{name: r.Name, at: at}
					if _, seen := index[child]; !seen {
						connect(child)
						low[n] = min(low[n], low[child])
					} else if onStack[child] {
						low[n] = min(low[n], index[child])
					}
				}
			}
		}
		if low[n] != index[n] {
			return
		}
		var names []string
		for {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[top] = false
			names = append(names, top.name)
			if top == n {
				break
			}
		}
		if len(names) > 1 {
			slices.Reverse(names)
			out = append(out, names)
		}
	}
	for _, name := range c.order {
		if only != nil && !only[name] {
			continue
		}
		for at := range c.definitions(name) {
			if _, seen := index[node{name: name, at: at}]; !seen {
				connect(node{name: name, at: at})
			}
		}
	}
	return out
}

func (c Collection) cycleError(cycles [][]string) errs.Error {
	parts := make([]string, 0, len(cycles))
	for _, cyc := range cycles {
		quoted := make([]string, 0, len(cyc))
		for _, n := range cyc {
			quoted = append(quoted, strconv.Quote(n))
		}
		parts = append(parts, "["+strings.Join(quoted, ", ")+"]")
	}
	return errs.New("", c.vars[cycles[0][0]].Pos, "circular variable reference detected: "+strings.Join(parts, ", "))
}

func (c Collection) clone() Collection {
	res := Collection{vars: make(map[string]Var, len(c.vars)), order: append([]string(nil), c.order...), below: c.below, maskOnly: c.maskOnly}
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
