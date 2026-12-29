package config

import (
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type SecretEgress struct {
	Secret string
	Host   string
	Addr   string
	Key    string
}

func secretRefPattern() *regexp.Regexp {
	return regexp.MustCompile(`@secret:([A-Za-z_][A-Za-z0-9_]*)`)
}

func SecretRefNames(value string) []string {
	var out []string
	for _, m := range secretRefPattern().FindAllStringSubmatch(value, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}

	return out
}

func ExpandSecretRefs(value string, secret func(name string) ([]byte, error)) (string, error) {
	var b strings.Builder
	last := 0
	for _, m := range secretRefPattern().FindAllStringSubmatchIndex(value, -1) {
		v, err := secret(value[m[2]:m[3]])
		if err != nil {
			return "", err
		}
		b.WriteString(value[last:m[0]])
		b.Write(v)
		last = m[1]
	}
	b.WriteString(value[last:])

	return b.String(), nil
}

func (c *Config) SecretEgress() []SecretEgress {
	var out []SecretEgress
	add := func(secret string, to egressAddr, key string) {
		e := SecretEgress{Secret: secret, Host: to.host(), Addr: to.text, Key: key}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}

	if c.GitLab.TokenSecret != "" {
		add(c.GitLab.TokenSecret, egressAddr{text: c.GitLab.URL}, "gitlab.token_secret")
	}

	for i, inc := range c.Includes {
		tokenAddr, headerAddr, ok := inc.egressAddrs()
		if !ok {
			continue
		}
		prefix := fmt.Sprintf("includes[%d].", i)
		if inc.TokenSecret != "" {
			add(inc.TokenSecret, tokenAddr, prefix+"token_secret")
		}
		for _, name := range slices.Sorted(maps.Keys(inc.Headers)) {
			for _, secret := range SecretRefNames(inc.Headers[name]) {
				add(secret, headerAddr, prefix+"headers."+name)
			}
		}
	}

	return out
}

type egressAddr struct {
	text    string
	pattern bool
}

func (inc Include) egressAddrs() (token, headers egressAddr, ok bool) {
	target, match := egressAddr{text: inc.URL}, egressAddr{text: inc.Match, pattern: true}
	switch inc.Strategy {
	case StrategyGitLabAPI, StrategyMirror:
		return target, target, true
	case StrategyHTTP, StrategyDirect, "":
		return match, match, true
	case StrategyProxy:
		return egressAddr{text: inc.Proxy}, match, true
	default:
		return egressAddr{}, egressAddr{}, false
	}
}

func (a egressAddr) host() string {
	u, err := url.Parse(a.text)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	glyphs := "$*?[]{}"
	// The brackets of an IPv6 literal are a character class in a pattern
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.Is6() && !a.pattern {
		glyphs = "$*?{}"
	}
	if strings.ContainsAny(writtenAuthority(a.text), glyphs) {
		return ""
	}

	return NormalHost(u.Hostname())
}

// url.Parse ends the host at "?", so a glyph is looked for as written; userinfo counts too, since
// "https://*@a/x" also matches "https://b?@a/x", whose host is b
func writtenAuthority(addr string) string {
	_, rest, _ := strings.Cut(addr, "://")
	authority, _, _ := strings.Cut(rest, "/")

	return authority
}

// A letter outside ASCII never folds into an ASCII one: "gİtlab.corp" is dialed as xn--gitlab-qyd.corp, not as gitlab.corp
func NormalHost(h string) string {
	return strings.Map(func(r rune) rune {
		if l := unicode.ToLower(r); r < utf8.RuneSelf || l >= utf8.RuneSelf {
			return l
		}

		return r
	}, strings.TrimSuffix(h, "."))
}

func HostAllowed(allow map[string][]string, secret, host string) bool {
	host = NormalHost(host)
	if host == "" {
		return false
	}

	return slices.ContainsFunc(allow[secret], func(h string) bool { return NormalHost(h) == host })
}

type EgressRefusal int

const (
	EgressAllowed EgressRefusal = iota
	EgressHostNotListed
	EgressPlainHTTP
)

// ADR-0340 D10
func SecretRefusal(allow map[string][]string, secret, addr string) EgressRefusal {
	u, err := url.Parse(addr)
	if err != nil || !HostAllowed(allow, secret, u.Hostname()) {
		return EgressHostNotListed
	}
	if !SchemeCarriesSecret(addr) {
		return EgressPlainHTTP
	}

	return EgressAllowed
}

// The loopback host is taken by its name as written, never by DNS: what a name resolves to is not the owner's to vouch for
func SchemeCarriesSecret(addr string) bool {
	u, err := url.Parse(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") || NormalHost(u.Hostname()) == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(u.Hostname())

	return err == nil && ip.Unmap().IsLoopback()
}

func EgressOrigin(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}

	return u.Scheme + "://" + u.Host
}

// Cut as written: url.Parse rejects many unexpanded addresses
func RedactAddr(addr string) string {
	addr, _, _ = strings.Cut(addr, "#")
	addr, _, _ = strings.Cut(addr, "?")
	scheme, rest, found := strings.Cut(addr, "://")
	if !found {
		scheme, rest = "", addr
	}
	authority, path, slash := strings.Cut(rest, "/")
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		authority = "***@" + authority[i+1:]
	}

	out := authority
	if found {
		out = scheme + "://" + out
	}
	if slash {
		out += "/" + path
	}

	return out
}
