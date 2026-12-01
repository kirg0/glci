package secrets

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"math"
	"regexp"
	"slices"
)

type LeakKind string

const (
	LeakAWSAccessKey  LeakKind = "aws-access-key"
	LeakJWT           LeakKind = "jwt"
	LeakPEMPrivateKey LeakKind = "pem-private-key"
	LeakHighEntropy   LeakKind = "high-entropy"
)

type Leak struct {
	Line   int
	Column int
	Kind   LeakKind
}

const (
	minEntropyToken     = 20
	minEntropyBits      = 3.5
	minClassSwitchRatio = 0.5
	maxSSHKeyTypeLen    = 64
	nixPublicKeyLen     = 32
)

type leakPattern struct {
	kind LeakKind
	re   *regexp.Regexp
}

type span struct {
	start, end int
	kind       LeakKind
}

func leakPatterns() []leakPattern {
	return []leakPattern{
		{LeakPEMPrivateKey, regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)},
		{LeakAWSAccessKey, regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA|A3T[A-Z0-9])[A-Z0-9]{16}\b`)},
		{LeakJWT, regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{2,}\.[A-Za-z0-9_-]*`)},
	}
}

func ScanLeaks(src []byte) []Leak {
	src = bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
	patterns := leakPatterns()

	var leaks []Leak
	for i, line := range bytes.Split(src, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		for _, s := range scanLine(line, patterns) {
			leaks = append(leaks, Leak{Line: i + 1, Column: s.start + 1, Kind: s.kind})
		}
	}

	return leaks
}

func scanLine(line []byte, patterns []leakPattern) []span {
	var found []span
	for _, p := range patterns {
		for _, m := range p.re.FindAllIndex(line, -1) {
			if !overlapsAny(found, m[0], m[1]) {
				found = append(found, span{m[0], m[1], p.kind})
			}
		}
	}
	for _, t := range entropyTokens(line) {
		if !overlapsAny(found, t[0], t[1]) && highEntropy(line[t[0]:t[1]]) && !publicKey(line, t[0], t[1]) {
			found = append(found, span{t[0], t[1], LeakHighEntropy})
		}
	}
	slices.SortFunc(found, func(a, b span) int { return a.start - b.start })

	return found
}

func overlapsAny(spans []span, start, end int) bool {
	return slices.ContainsFunc(spans, func(s span) bool { return start < s.end && s.start < end })
}

func entropyTokens(line []byte) [][2]int {
	var tokens [][2]int
	start := -1
	for i := 0; i <= len(line); i++ {
		if i < len(line) && isTokenByte(line[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && i-start >= minEntropyToken {
			tokens = append(tokens, [2]int{start, i})
		}
		start = -1
	}

	return tokens
}

type charClass uint8

const (
	classOther charClass = iota
	classUpper
	classLower
	classDigit
)

func classOf(c byte) charClass {
	switch {
	case c >= 'A' && c <= 'Z':
		return classUpper
	case c >= 'a' && c <= 'z':
		return classLower
	case c >= '0' && c <= '9':
		return classDigit
	default:
		return classOther
	}
}

func isTokenByte(c byte) bool {
	return classOf(c) != classOther || c == '+' || c == '/' || c == '=' || c == '_' || c == '-'
}

func highEntropy(token []byte) bool {
	var seen [classDigit + 1]bool
	var freq [256]int
	prev := classOther
	pairs, switches := 0, 0
	for _, c := range token {
		freq[c]++
		k := classOf(c)
		seen[k] = true
		if k == classOther {
			continue
		}
		if prev != classOther {
			pairs++
			if k != prev {
				switches++
			}
		}
		prev = k
	}
	if !seen[classUpper] || !seen[classLower] || !seen[classDigit] {
		return false
	}
	if float64(switches) < minClassSwitchRatio*float64(pairs) {
		return false
	}

	n := float64(len(token))
	var bits float64
	for _, f := range freq {
		if f > 0 {
			p := float64(f) / n
			bits -= p * math.Log2(p)
		}
	}

	return bits >= minEntropyBits
}

func publicKey(line []byte, start, end int) bool {
	raw, err := base64.StdEncoding.DecodeString(string(line[start:end]))
	if err != nil {
		return false
	}

	return sshPublicKey(raw) || (len(raw) == nixPublicKeyLen && nixKeyName(line[:start]))
}

func sshPublicKey(raw []byte) bool {
	if len(raw) < 4 {
		return false
	}
	n := binary.BigEndian.Uint32(raw)
	if n == 0 || n > maxSSHKeyTypeLen || int(n) > len(raw)-4 {
		return false
	}
	keyType := raw[4 : 4+n]

	return bytes.HasPrefix(keyType, []byte("ssh-")) || bytes.HasPrefix(keyType, []byte("ecdsa-sha2-")) || bytes.HasPrefix(keyType, []byte("sk-"))
}

func nixKeyName(before []byte) bool {
	i := len(before) - 1
	if i < 0 || before[i] != ':' {
		return false
	}
	i--
	digits := i
	for i >= 0 && classOf(before[i]) == classDigit {
		i--
	}
	if i == digits || i < 1 || before[i] != '-' {
		return false
	}
	c := before[i-1]

	return classOf(c) != classOther || c == '.' || c == '-' || c == '_'
}
