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
	sc := shellScanner{s: s}
	sc.text(0, 0, true, 0)
	var out []shellRef
	for _, r := range sc.out {
		if !r.dead {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b shellRef) int { return a.Start - b.Start })
	return out
}

type shellScanner struct {
	s   string
	out []shellRef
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
		next, _ := sc.text(i+2, ')', true, depth+1)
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
		for _, cmd := range shellCommands(line) {
			shellDeclare(cmd, add)
		}
	}
	return out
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
