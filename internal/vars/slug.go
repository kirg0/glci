package vars

import (
	"crypto/sha256"
	"math/big"
	"regexp"
	"strings"
	"unicode"
)

const slugMax = 63

func Slug(s string) string {
	var b strings.Builder
	for _, r := range s {
		r = unicode.ToLower(r)
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	out := b.String()
	if len(out) > slugMax {
		out = out[:slugMax]
	}
	return strings.Trim(out, "-")
}

const (
	envSlugMax    = 24
	envSlugKeep   = 17
	envSlugSuffix = 6
)

func EnvironmentSlug(name string) string {
	var b strings.Builder
	for _, r := range name {
		r = unicode.ToLower(r)
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	slug := b.String()
	if slug == "" || slug[0] < 'a' || slug[0] > 'z' {
		slug = "env-" + slug
	}
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	if len(slug) <= envSlugMax && slug == name {
		return strings.TrimSuffix(slug, "-")
	}
	if len(slug) > envSlugKeep {
		slug = slug[:envSlugKeep]
	}
	if !strings.HasSuffix(slug, "-") {
		slug += "-"
	}
	return slug + envSlugHash(name)
}

func envSlugHash(name string) string {
	sum := sha256.Sum256([]byte(name))
	n := new(big.Int).SetBytes(sum[:])
	s := n.Text(36)
	if len(s) > envSlugSuffix {
		s = s[len(s)-envSlugSuffix:]
	}
	return s
}

type tierRule struct {
	pattern string
	tier    string
}

func tierRules() []tierRule {
	return []tierRule{
		{`(?i)(dev|review|trunk)`, "development"},
		{`(?i)(test|tst|int|ac(ce|)pt|qa|qc|control|quality)`, "testing"},
		{`(?i)(st(a|)g|mod(e|)l|pre|demo|non)`, "staging"},
		{`(?i)(pr(o|)d|live)`, "production"},
	}
}

const tierOther = "other"

func EnvironmentTier(name string) string {
	for _, r := range tierRules() {
		if regexp.MustCompile(r.pattern).MatchString(name) {
			return r.tier
		}
	}
	return tierOther
}
