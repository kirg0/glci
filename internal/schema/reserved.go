package schema

import (
	"slices"
	"strings"
)

func headerKeys() []string {
	return []string{"spec"}
}

func (d *Dict) RootKey(name string) (*Key, bool) {
	if strings.Contains(name, ".") || slices.Contains(headerKeys(), name) {
		return nil, false
	}

	return d.Lookup(SectionTop + "." + name)
}

func IsHeaderKey(name string) bool {
	return slices.Contains(headerKeys(), name)
}
