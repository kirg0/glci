package vars

import (
	"maps"
	"slices"
	"strings"
)

func HostEnv(environ []string) []Var {
	byName := map[string]string{}
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		byName[name] = value
	}
	out := make([]Var, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		out = append(out, Var{
			Name:   name,
			Value:  byName[name],
			Raw:    true,
			Level:  LevelHost,
			Source: SourceEnv,
			Origin: LevelHost.String(),
		})
	}
	return out
}
