package exec

import (
	"regexp"
	"strings"
)

const (
	refSeparator     = `(?:[._]|__|[-]+)`
	refPathComponent = `[a-z0-9]+(?:` + refSeparator + `[a-z0-9]+)*`
	refDomainPart    = `(?:[a-zA-Z0-9]|[a-zA-Z0-9][a-zA-Z0-9-]*[a-zA-Z0-9])`
	refHost          = `(?:` + refDomainPart + `(?:\.` + refDomainPart + `)*|\[(?:[a-fA-F0-9:]+)\])`
	refDomainAndPort = refHost + `(?::[0-9]+)?`
	refName          = `(?:` + refDomainAndPort + `/)?` + refPathComponent + `(?:/` + refPathComponent + `)*`
	refTag           = `[\w][\w.-]{0,127}`
	refDigest        = `[A-Za-z][A-Za-z0-9]*(?:[-_+.][A-Za-z][A-Za-z0-9]*)*[:][[:xdigit:]]{32,}`
)

func referencePattern() *regexp.Regexp {
	return regexp.MustCompile(`^(` + refName + `)(?::(` + refTag + `))?(?:@(` + refDigest + `))?$`)
}

func portPattern() *regexp.Regexp {
	return regexp.MustCompile(`^(.*?)(|:[0-9]+)(|/.*)$`)
}

func ServiceAliases(image, explicit string) []string {
	var out []string
	if match := referencePattern().FindStringSubmatch(image); match != nil {
		parts := portPattern().FindStringSubmatch(match[1])
		name := parts[1] + parts[3]
		first := strings.ReplaceAll(name, "/", "__")
		out = append(out, first)
		if second := strings.ReplaceAll(name, "/", "-"); second != first {
			out = append(out, second)
		}
	}

	return append(out, strings.Fields(strings.ReplaceAll(explicit, ",", " "))...)
}
