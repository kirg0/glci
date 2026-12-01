package rules

import "unicode/utf8"

func Fnmatch(pattern, path string) bool {
	return braceExpand(pattern, func(alternative string) bool {
		return fnmatchPathname(alternative, path)
	})
}

func braceExpand(s string, match func(string) bool) bool {
	lbrace, rbrace := -1, -1
	nest := 0
	for p := 0; p < len(s); {
		if s[p] == '{' {
			if nest == 0 {
				lbrace = p
			}
			nest++
		}
		if s[p] == '}' && lbrace >= 0 {
			nest--
			if nest == 0 {
				rbrace = p
				break
			}
		}
		if s[p] == '\\' {
			p++
			if p >= len(s) {
				break
			}
		}
		p += charLen(s, p)
	}
	switch {
	case lbrace < 0 && rbrace < 0:
		return match(s)
	case rbrace < 0:
		return false
	}

	prefix, suffix := s[:lbrace], s[rbrace+1:]
	for p := lbrace; p < rbrace; {
		p++
		t := p
		nest = 0
		for p < rbrace && (s[p] != ',' || nest != 0) {
			if s[p] == '{' {
				nest++
			}
			if s[p] == '}' {
				nest--
			}
			if s[p] == '\\' {
				p++
				if p == rbrace {
					break
				}
			}
			p += charLen(s, p)
		}
		if braceExpand(prefix+s[t:p]+suffix, match) {
			return true
		}
	}
	return false
}

func fnmatchPathname(pat, str string) bool {
	p, s := 0, 0
	ptmp, stmp := -1, -1
	for {
		if doubleStarSlash(pat, p) {
			for doubleStarSlash(pat, p) {
				p += 3
			}
			ptmp, stmp = p, s
		}
		var ok bool
		p, s, ok = fnmatchSegment(pat, p, str, s)
		if ok {
			for s < len(str) && str[s] != '/' {
				s += charLen(str, s)
			}
			if p < len(pat) && s < len(str) {
				p++
				s++
				continue
			}
			if p >= len(pat) && s >= len(str) {
				return true
			}
		}
		if ptmp >= 0 {
			for stmp < len(str) && str[stmp] != '/' {
				stmp += charLen(str, stmp)
			}
			if stmp < len(str) {
				p = ptmp
				stmp++
				s = stmp
				continue
			}
		}
		return false
	}
}

func doubleStarSlash(pat string, p int) bool {
	return byteAt(pat, p) == '*' && byteAt(pat, p+1) == '*' && byteAt(pat, p+2) == '/'
}

func fnmatchSegment(pat string, p int, str string, s int) (int, int, bool) {
	ptmp, stmp := -1, -1
	for {
		matched := false
		switch byteAt(pat, p) {
		case '*':
			for byteAt(pat, p) == '*' {
				p++
			}
			if segmentEnd(pat, unescape(pat, p)) {
				return unescape(pat, p), s, true
			}
			if segmentEnd(str, s) {
				return p, s, false
			}
			ptmp, stmp = p, s
			continue
		case '?':
			if segmentEnd(str, s) {
				return p, s, false
			}
			p++
			s += charLen(str, s)
			continue
		case '[':
			if segmentEnd(str, s) {
				return p, s, false
			}
			if t, ok := bracket(pat, p+1, str, s); ok {
				p = t
				s += charLen(str, s)
				continue
			}
		default:
			p = unescape(pat, p)
			if segmentEnd(str, s) {
				return p, s, segmentEnd(pat, p)
			}
			if !segmentEnd(pat, p) {
				r, size := utf8.DecodeRuneInString(pat[p:])
				valid := r != utf8.RuneError || size > 1
				if valid && size <= len(str)-s && pat[p:p+size] == str[s:s+size] {
					p += size
					s += size
					matched = true
				}
			}
		}
		if matched {
			continue
		}
		if ptmp >= 0 {
			p = ptmp
			stmp += charLen(str, stmp)
			s = stmp
			continue
		}
		return p, s, false
	}
}

func bracket(pat string, p int, str string, s int) (int, bool) {
	if p >= len(pat) {
		return 0, false
	}
	negate, ok := false, false
	if pat[p] == '!' || pat[p] == '^' {
		negate = true
		p++
	}
	for byteAt(pat, p) != ']' {
		t1 := p
		if byteAt(pat, t1) == '\\' {
			t1++
		}
		if t1 >= len(pat) {
			return 0, false
		}
		r1 := charLen(pat, t1)
		p = t1 + r1
		if p >= len(pat) {
			return 0, false
		}
		if pat[p] == '-' && byteAt(pat, p+1) != ']' {
			t2 := p + 1
			if byteAt(pat, t2) == '\\' {
				t2++
			}
			if t2 >= len(pat) {
				return 0, false
			}
			r2 := charLen(pat, t2)
			p = t2 + r2
			if ok {
				continue
			}
			if sameChar(pat, t1, r1, str, s) || sameChar(pat, t2, r2, str, s) {
				ok = true
				continue
			}
			c1 := codepoint(str, s)
			if c1 < codepoint(pat, t1) || c1 > codepoint(pat, t2) {
				continue
			}
			ok = true
			continue
		}
		if !ok && sameChar(pat, t1, r1, str, s) {
			ok = true
		}
	}
	if ok == negate {
		return 0, false
	}
	return p + 1, true
}

func sameChar(pat string, t, r int, str string, s int) bool {
	return r <= len(str)-s && t+r <= len(pat) && pat[t:t+r] == str[s:s+r]
}

func codepoint(s string, i int) rune {
	if i >= len(s) {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return r
}

func unescape(pat string, p int) int {
	if byteAt(pat, p) == '\\' {
		return p + 1
	}
	return p
}

func segmentEnd(s string, i int) bool {
	return i >= len(s) || s[i] == '/'
}

func byteAt(s string, i int) byte {
	if i >= len(s) {
		return 0
	}
	return s[i]
}

func charLen(s string, i int) int {
	if i >= len(s) {
		return 1
	}
	_, n := utf8.DecodeRuneInString(s[i:])
	return n
}
