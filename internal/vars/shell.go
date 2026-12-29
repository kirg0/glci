package vars

import (
	"slices"
	"strings"
)

type shellRef struct {
	Ref
	hasDefault bool
	dead       bool
}

const shellNestingCeiling = 64

const (
	shellOps2 = ":-:=:+:?##%%//^^,,"
	shellOps1 = "-=+?#%/^,:"
)

func shellOpAt(s string) (string, bool) {
	for i := 0; i+2 <= len(shellOps2); i += 2 {
		if op := shellOps2[i : i+2]; strings.HasPrefix(s, op) {
			return op, op[0] == ':' && (op[1] == '-' || op[1] == '=')
		}
	}
	if s != "" && strings.IndexByte(shellOps1, s[0]) >= 0 {
		return s[:1], s[0] == '-' || s[0] == '='
	}
	return "", false
}

const shellSpecials = "@*#?!-"

func shellRefs(s string) []shellRef {
	sc := scanShell(s)
	var out []shellRef
	for _, r := range sc.out {
		if !r.dead {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b shellRef) int { return a.Start - b.Start })
	return out
}

func scanShell(s string) *shellScanner {
	sc := &shellScanner{s: s, index: &shellIndex{s: s}}
	sc.text(0, 0, true, 0)
	return sc
}

type shellScanner struct {
	s             string
	out           []shellRef
	index         *shellIndex
	pending       []heredoc
	bodies        []shellSpan
	arithmeticEnd int
}

type shellSpan struct {
	start, end int
}

type heredoc struct {
	delimiter string
	quoted    bool
	tabs      bool
}

type shellIndex struct {
	s        string
	written  map[string][]shellSpan
	untabbed map[string][]shellSpan
	closing  []int
}

func (x *shellIndex) arithmetic(i int) (end int, ok bool) {
	if !strings.HasPrefix(x.s[i:], "((") {
		return 0, false
	}
	if x.closing == nil {
		x.closing = closingParens(x.s)
	}
	end = x.closing[i]

	return end, end > 0 && x.closing[i+1] == end-1
}

func closingParens(s string) []int {
	out := make([]int, len(s))
	var open []int
	for i := range len(s) {
		switch {
		case s[i] == '(':
			open = append(open, i)
		case s[i] == ')' && len(open) > 0:
			out[open[len(open)-1]] = i
			open = open[:len(open)-1]
		}
	}
	return out
}

func (x *shellIndex) terminator(h heredoc, from int) (shellSpan, bool) {
	index := &x.written
	if h.tabs {
		index = &x.untabbed
	}
	if *index == nil {
		*index = linesOf(x.s, h.tabs)
	}
	lines := (*index)[h.delimiter]
	k, _ := slices.BinarySearchFunc(lines, from, func(line shellSpan, from int) int { return line.start - from })
	if k == len(lines) {
		return shellSpan{}, false
	}
	return lines[k], true
}

func linesOf(s string, untab bool) map[string][]shellSpan {
	out := map[string][]shellSpan{}
	at := 0
	for line := range strings.Lines(s) {
		text := strings.TrimSuffix(line, "\n")
		if untab {
			text = strings.TrimLeft(text, "\t")
		}
		out[text] = append(out[text], shellSpan{start: at, end: at + len(line)})
		at += len(line)
	}
	return out
}

func (sc *shellScanner) heredocOpener(i int) int {
	s := sc.s
	if strings.HasPrefix(s[i:], "<<<") {
		return i + 3
	}
	next := i + 2
	if i < sc.arithmeticEnd {
		return next
	}
	word, tabs := strings.CutPrefix(s[next:], "-")
	if delimiter, quoted, ok := heredocDelimiter(strings.TrimLeft(word, " \t")); ok {
		sc.pending = append(sc.pending, heredoc{delimiter: delimiter, quoted: quoted, tabs: tabs})
	}
	return next
}

func heredocDelimiter(s string) (delimiter string, quoted, ok bool) {
	var b strings.Builder
	i := 0
	for i < len(s) && strings.IndexByte(" \t\r\n;&|()<>`", s[i]) < 0 {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			b.WriteByte(s[i+1])
			quoted = true
			i += 2
		case c == '\'' || c == '"':
			n := strings.IndexByte(s[i+1:], c)
			if n < 0 {
				return "", false, false
			}
			b.WriteString(s[i+1 : i+1+n])
			quoted = true
			i += n + 2
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), quoted, i > 0
}

func (sc *shellScanner) heredocBodies(at, depth int) int {
	pending := sc.pending
	sc.pending = nil
	for _, h := range pending {
		last, ok := sc.index.terminator(h, at)
		if !ok || last.end > len(sc.s) {
			continue
		}
		sc.bodies = append(sc.bodies, shellSpan{start: at, end: last.end})
		if !h.quoted {
			whole := sc.s
			sc.s = whole[:last.start]
			sc.heredocText(at, depth)
			sc.s, sc.pending = whole, nil
		}
		at = last.end
	}
	return at
}

func (sc *shellScanner) heredocText(i, depth int) {
	for i < len(sc.s) {
		switch sc.s[i] {
		case '\\':
			i += 2
		case '$':
			i = sc.dollar(i, depth)
		default:
			i++
		}
	}
}

func (sc *shellScanner) add(name string, start, end int, def bool) {
	sc.out = append(sc.out, shellRef{
		Ref:        Ref{Name: name, Text: sc.s[start:end], Start: start, End: end},
		hasDefault: def,
	})
}

func (sc *shellScanner) text(i int, closer byte, wordStart bool, depth int) (int, bool) {
	s := sc.s
	if depth > shellNestingCeiling {
		return len(s), false
	}
	inDouble := false
	parens := 0
	for i < len(s) {
		c := s[i]
		if c == '(' && !inDouble && closer != '}' {
			sc.enterArithmetic(i)
		}
		switch {
		case c == '\\':
			i += 2
			wordStart = false
			continue
		case c == '\'' && !inDouble:
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return len(s), false
			}
			i += j + 2
			wordStart = false
			continue
		case c == '"':
			inDouble = !inDouble
			i++
			wordStart = false
			continue
		case c == '#' && !inDouble && wordStart && closer != '}':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				return len(s), false
			}
			i += j
			continue
		case c == '<' && !inDouble && closer != '}' && strings.HasPrefix(s[i:], "<<"):
			i = sc.heredocOpener(i)
			wordStart = false
			continue
		case c == '\n' && !inDouble && closer != '}' && len(sc.pending) > 0:
			i = sc.heredocBodies(i+1, depth)
			wordStart = true
			continue
		case c == '$':
			i = sc.dollar(i, depth)
			wordStart = false
			continue
		case closer == '}' && !inDouble && c == '}':
			return i + 1, true
		case closer == ')' && !inDouble && c == '(':
			parens++
		case closer == ')' && !inDouble && c == ')':
			if parens == 0 {
				return i + 1, true
			}
			parens--
		}
		wordStart = strings.IndexByte(" \t\r\n;&|()`", c) >= 0
		i++
	}
	return len(s), false
}

func (sc *shellScanner) enterArithmetic(i int) {
	if end, ok := sc.index.arithmetic(i); ok {
		sc.arithmeticEnd = max(sc.arithmeticEnd, end)
	}
}

func (sc *shellScanner) dollar(i, depth int) int {
	s := sc.s
	if i+1 >= len(s) {
		return i + 1
	}
	c := s[i+1]
	switch {
	case c == '$' || (c >= '0' && c <= '9') || strings.IndexByte(shellSpecials, c) >= 0:
		return i + 2
	case c == '(':
		outer, end := sc.pending, sc.arithmeticEnd
		sc.pending, sc.arithmeticEnd = nil, 0
		sc.enterArithmetic(i + 1)
		next, _ := sc.text(i+2, ')', true, depth+1)
		sc.pending, sc.arithmeticEnd = append(outer, sc.pending...), end
		return next
	case c == '{':
		return sc.brace(i, depth)
	}
	if n := nameAt(s, i+1); n > 0 {
		sc.add(s[i+1:i+1+n], i, i+1+n, false)
		return i + 1 + n
	}
	return i + 1
}

func (sc *shellScanner) brace(i, depth int) int {
	s := sc.s
	j := i + 2
	length := j+1 < len(s) && s[j] == '#' && nameAt(s, j+1) > 0
	if length {
		j++
	}
	n := nameAt(s, j)
	k := j + n
	if n > 0 && k < len(s) && s[k] == '}' {
		sc.add(s[j:k], i, k+1, false)
		return k + 1
	}
	op, def := "", false
	if n > 0 && !length {
		op, def = shellOpAt(s[k:])
	}
	if op == "" {
		mark := len(sc.out)
		next, closed := sc.text(i+2, '}', false, depth+1)
		if closed {
			sc.out = sc.out[:mark]
		}
		return next
	}
	mark := len(sc.out)
	sc.add(s[j:k], i, i, def)
	next, closed := sc.text(k+len(op), '}', false, depth+1)
	if !closed {
		sc.out[mark].dead = true
		return next
	}
	sc.out[mark].End, sc.out[mark].Text = next, s[i:next]
	return next
}

func ShellDeclared(lines []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, line := range lines {
		code, bodies := cutHeredocs(line)
		for _, body := range bodies {
			for text := range strings.Lines(body) {
				for _, cmd := range shellCommands(text) {
					shellDeclare(cmd, add)
				}
			}
		}
		for _, cmd := range shellCommands(code) {
			shellDeclare(cmd, add)
		}
	}
	return out
}

func cutHeredocs(s string) (code string, bodies []string) {
	if !strings.Contains(s, "<<") {
		return s, nil
	}
	var b strings.Builder
	at := 0
	for _, body := range scanShell(s).bodies {
		if body.start < at {
			continue
		}
		b.WriteString(s[at:body.start])
		bodies = append(bodies, s[body.start:body.end])
		at = body.end
	}
	b.WriteString(s[at:])
	return b.String(), bodies
}

func isShellKeyword(w string) bool {
	switch w {
	case "then", "do", "else":
		return true
	}
	return false
}

func shellDeclare(words []string, add func(string)) {
	for len(words) > 0 && isShellKeyword(words[0]) {
		words = words[1:]
	}
	if len(words) == 0 {
		return
	}
	switch words[0] {
	case "export", "local", "declare", "readonly", "typeset":
		for _, w := range words[1:] {
			if name, ok := shellAssigned(w); ok {
				add(name)
			}
		}
		return
	case "for":
		if len(words) > 1 && isName(words[1]) {
			add(words[1])
		}
		return
	case "read":
		readDeclares(words[1:], add)
		return
	}
	for _, w := range words {
		name, ok := shellAssigned(w)
		if !ok {
			return
		}
		add(name)
	}
}

func readDeclares(args []string, add func(string)) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "<" || a == ">" {
			return
		}
		if len(a) > 1 && a[0] == '-' {
			if last := a[len(a)-1]; strings.IndexByte("adinNptu", last) >= 0 && i+1 < len(args) {
				i++
				if last == 'a' && isName(args[i]) {
					add(args[i])
				}
			}
			continue
		}
		if isName(a) {
			add(a)
		}
	}
}

func shellAssigned(w string) (string, bool) {
	n := nameAt(w, 0)
	if n == 0 || n >= len(w) {
		return "", false
	}
	if w[n] == '=' || (w[n] == '+' && n+1 < len(w) && w[n+1] == '=') {
		return w[:n], true
	}
	return "", false
}

func isName(w string) bool {
	return w != "" && nameAt(w, 0) == len(w)
}

func shellCommands(s string) [][]string {
	var cmds [][]string
	var words []string
	var w strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, w.String())
			w.Reset()
			inWord = false
		}
	}
	endCmd := func() {
		endWord()
		if len(words) > 0 {
			cmds = append(cmds, words)
			words = nil
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && s[i+1] == '\n':
			i += 2
		case c == '\\':
			next := min(i+2, len(s))
			w.WriteString(s[i:next])
			inWord = true
			i = next
		case c == '\'' || c == '"' || c == '`' || (c == '$' && i+1 < len(s) && (s[i+1] == '(' || s[i+1] == '{')):
			next := shellSpanEnd(s, i, 0)
			w.WriteString(s[i:next])
			inWord = true
			i = next
		case c == '#' && !inWord:
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				i = len(s)
			} else {
				i += j
			}
		case strings.IndexByte("\n;&|()", c) >= 0:
			endCmd()
			i++
		case c == '<' || c == '>':
			endWord()
			words = append(words, string(c))
			i++
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
			i++
		default:
			w.WriteByte(c)
			inWord = true
			i++
		}
	}
	endCmd()
	return cmds
}

func shellSpanEnd(s string, i, depth int) int {
	if depth > shellNestingCeiling {
		return len(s)
	}
	switch c := s[i]; {
	case c == '\'':
		if j := strings.IndexByte(s[i+1:], '\''); j >= 0 {
			return i + j + 2
		}
		return len(s)
	case c == '"' || c == '`':
		for j := i + 1; j < len(s); j++ {
			switch {
			case s[j] == '\\':
				j++
			case c == '"' && s[j] == '$' && j+1 < len(s) && (s[j+1] == '(' || s[j+1] == '{'):
				j = shellSpanEnd(s, j, depth+1) - 1
			case s[j] == c:
				return j + 1
			}
		}
		return len(s)
	case c == '$' && i+1 < len(s) && (s[i+1] == '(' || s[i+1] == '{'):
		open, closing := s[i+1], byte(')')
		if open == '{' {
			closing = '}'
		}
		depth := 0
		for j := i + 1; j < len(s); {
			switch s[j] {
			case '\\':
				j += 2
				continue
			case '\'', '"', '`':
				j = shellSpanEnd(s, j, depth+1)
				continue
			case open:
				depth++
			case closing:
				depth--
				if depth == 0 {
					return j + 1
				}
			}
			j++
		}
		return len(s)
	}
	return i + 1
}
