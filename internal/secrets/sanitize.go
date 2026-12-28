package secrets

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode"
)

const (
	maxTokenPrefixes = 15
	urlKeyCap        = len("?x-amz-security-token") + 1
)

func DefaultTokenPrefixes(maskAllDefaultTokens bool) []string {
	prefixes := []string{"glpat-"}
	if maskAllDefaultTokens {
		prefixes = append(prefixes,
			"gloas-", "gldt-", "glrt-", "glcbt-", "glrtr-",
			"glptt-", "glft-", "glimt-", "glagent-", "glsoat-", "glffct-", "_gitlab_session=", "gltok-",
		)
	}
	return prefixes
}

func NewLogWriter(w io.WriteCloser, values []string, maskAllDefaultTokens bool) io.WriteCloser {
	url := NewURLSanitizer(NewTokenSanitizer(w, DefaultTokenPrefixes(maskAllDefaultTokens)))
	return &logWriter{mask: NewMaskWriter(url, values), url: url}
}

func NewTextMasker(values []string, maskAllDefaultTokens bool) func(text string) string {
	phrases, prefixes := MaskPhrases(values), DefaultTokenPrefixes(maskAllDefaultTokens)
	return func(text string) string {
		if text == "" {
			return ""
		}
		for _, p := range phrases {
			text = strings.ReplaceAll(text, p, MaskText)
		}
		var out textSink
		w := NewURLSanitizer(NewTokenSanitizer(&out, prefixes))
		_, _ = io.WriteString(w, text)
		_ = w.Close()
		return out.String()
	}
}

type textSink struct {
	bytes.Buffer
}

func (*textSink) Close() error { return nil }

type logWriter struct {
	mask   io.WriteCloser
	url    io.WriteCloser
	err    error
	closed bool
}

func (l *logWriter) Write(p []byte) (int, error) {
	return l.mask.Write(p)
}

func (l *logWriter) Close() error {
	if l.closed {
		return l.err
	}
	l.closed = true
	l.err = errors.Join(l.mask.Close(), l.url.Close())
	return l.err
}

// Ported from gitlab.com/gitlab-org/gitlab-runner common/buildlogger/internal/urlsanitizer/urlsanitizer.go@v19.5.2 (MIT, Copyright (c) 2015-2019 GitLab Inc.).
func NewURLSanitizer(w io.WriteCloser) io.WriteCloser {
	return &urlSanitizer{w: w, match: make([]byte, 0, urlKeyCap)}
}

type urlSanitizer struct {
	w       io.WriteCloser
	match   []byte
	masking bool
}

func isTokenParamKey(key string) bool {
	switch strings.ToLower(key) {
	case "private_token", "authenticity_token", "rss_token",
		"x-amz-signature", "x-amz-credential", "x-amz-security-token":
		return true
	}
	return false
}

func isParamEnd(r rune) bool {
	return r == '?' || r == '&' || unicode.IsSpace(r) || unicode.IsControl(r)
}

func (s *urlSanitizer) Write(p []byte) (n int, err error) {
	var last int
	for n < len(p) {
		if s.masking {
			off := bytes.IndexFunc(p[n:], isParamEnd)
			if off == -1 {
				n = len(p)
				last = n
				break
			}
			n += off
			last += off
			s.masking = false
			if _, err = s.w.Write([]byte(MaskText)); err != nil {
				return n, err
			}
		}
		var done bool
		if n, done = s.scanKey(p, n); done {
			break
		}
		if !s.masking {
			continue
		}
		if _, err = s.w.Write(p[last:n]); err != nil {
			return n, err
		}
		last = n
	}
	if last < n {
		_, err = s.w.Write(p[last:n])
	}
	return n, err
}

func (s *urlSanitizer) scanKey(p []byte, n int) (int, bool) {
	if len(s.match) == cap(s.match) {
		s.match = s.match[:0]
	}
	if len(s.match) == 0 {
		off := bytes.IndexAny(p[n:], "?&")
		if off == -1 {
			return len(p), true
		}
		s.match = append(s.match, p[n+off])
		n += off + 1
	}
	if n >= len(p) {
		return n, true
	}
	off := bytes.IndexAny(p[n:], "=?&")
	switch {
	case off == -1:
		s.match = append(s.match, p[n])
		return n + 1, false
	case p[n+off] == '?' || p[n+off] == '&':
		s.match = s.match[:0]
		return n + off, false
	case off+len(s.match) > cap(s.match):
		s.match = s.match[:0]
		return n + 1, false
	}
	s.match = append(s.match, p[n:n+off]...)
	s.masking = isTokenParamKey(string(s.match[1:]))
	s.match = s.match[:0]
	return n + off + 1, false
}

func (s *urlSanitizer) Close() error {
	var werr error
	if s.masking {
		_, werr = s.w.Write([]byte(MaskText))
	}
	if err := s.w.Close(); err != nil {
		return err
	}
	return werr
}

// Ported from gitlab.com/gitlab-org/gitlab-runner common/buildlogger/internal/tokensanitizer/token_masker.go and common/buildlogger/internal/unique.go@v19.5.2 (MIT, Copyright (c) 2015-2019 GitLab Inc.).
func NewTokenSanitizer(w io.WriteCloser, prefixes []string) io.WriteCloser {
	unique := uniquePrefixes(prefixes)
	next := w
	for _, p := range unique[:min(len(unique), maxTokenPrefixes)] {
		next = &tokenSanitizer{next: next, prefix: []byte(p)}
	}
	return next
}

func uniquePrefixes(prefixes []string) []string {
	out := make([]string, len(prefixes))
	for i, p := range prefixes {
		out[i] = strings.TrimSpace(p)
	}
	slices.SortFunc(out, func(a, b string) int {
		if c := cmp.Compare(len(a), len(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return slices.DeleteFunc(slices.Compact(out), func(p string) bool { return p == "" })
}

func inTokenAlphabet(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '-' || c == '.' || c == '_' || c == '='
}

type tokenSanitizer struct {
	prefix   []byte
	matching int
	masked   bool
	next     io.WriteCloser
}

func (m *tokenSanitizer) Write(p []byte) (n int, err error) {
	if len(p) == 0 {
		return 0, nil
	}
	if string(p) == MaskText {
		return m.next.Write(p)
	}
	var last int
	for n < len(p) {
		if m.matching == len(m.prefix) {
			if inTokenAlphabet(p[n]) {
				m.masked = true
				n++
				last = n
				continue
			}
			if err = m.endToken(); err != nil {
				return n, err
			}
		}
		if m.matching == 0 {
			off := bytes.IndexByte(p[n:], m.prefix[0])
			if off < 0 {
				n = len(p)
				break
			}
			n += off
		}
		var advanced bool
		if n, advanced, err = m.matchPrefix(p, n, last); err != nil {
			return n, err
		}
		if advanced {
			last = n
		}
	}
	_, err = m.next.Write(p[last:n])
	return n, err
}

func (m *tokenSanitizer) endToken() error {
	m.matching = 0
	if !m.masked {
		return nil
	}
	m.masked = false
	_, err := m.next.Write([]byte(MaskText))
	return err
}

func (m *tokenSanitizer) matchPrefix(p []byte, n, last int) (int, bool, error) {
	k := min(len(m.prefix)-m.matching, len(p)-n)
	if bytes.HasPrefix(p[n:], m.prefix[m.matching:m.matching+k]) {
		if _, err := m.next.Write(p[last:n]); err != nil {
			return n, false, err
		}
		m.matching += k
		n += k
		if m.matching == len(m.prefix) {
			if _, err := m.next.Write(m.prefix); err != nil {
				return n, true, err
			}
		}
		return n, true, nil
	}
	if m.matching > 0 {
		if _, err := m.next.Write(m.prefix[:m.matching]); err != nil {
			return n, false, err
		}
		if m.prefix[0] == p[n] {
			m.matching = 1
			return n + 1, true, nil
		}
	}
	m.matching = 0
	return n + 1, false, nil
}

func (m *tokenSanitizer) Close() error {
	var werr error
	switch {
	case m.masked:
		_, werr = m.next.Write([]byte(MaskText))
	case m.matching < len(m.prefix):
		_, werr = m.next.Write(m.prefix[:m.matching])
	}
	if err := m.next.Close(); err != nil {
		return err
	}
	return werr
}
