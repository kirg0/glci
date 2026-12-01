package docker

import "fmt"

type aliasClaims struct {
	taken map[string]bool
}

func newAliasClaims() *aliasClaims {
	return &aliasClaims{taken: make(map[string]bool)}
}

func (c *aliasClaims) claim(service string, index int, candidates []string) (free []string, skipped []error) {
	for _, alias := range candidates {
		if c.taken[alias] {
			skipped = append(skipped, aliasInUse{alias: alias, service: service, index: index})

			continue
		}
		c.taken[alias] = true
		free = append(free, alias)
	}

	return free, skipped
}

func (c *aliasClaims) take(name string) {
	c.taken[name] = true
}

type aliasInUse struct {
	alias   string
	service string
	index   int
}

func (e aliasInUse) Error() string {
	return fmt.Sprintf("Skipping alias %q for service %q (services[%d]): alias is already in use by another service.", e.alias, e.service, e.index)
}
