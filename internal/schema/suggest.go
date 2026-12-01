package schema

import (
	"slices"
	"strings"
)

const (
	maxCandidates = 3

	shortWord  = 2
	mediumWord = 5

	mediumDistance = 1
	longDistance   = 2
)

func (d *Dict) Suggest(path string) []*Key {
	if d == nil {
		return nil
	}
	if _, known := d.Lookup(path); known {
		return nil
	}

	parent, leaf, found := cutLast(path)
	if !found || leaf == "" {
		return nil
	}

	siblings, ok := d.siblings(parent)
	if !ok {
		return nil
	}

	return nearest(leaf, siblings)
}

func (d *Dict) siblings(parent string) ([]*Key, bool) {
	if parent == SectionTop || parent == SectionJob {
		return d.Section(parent), true
	}

	k, ok := d.Lookup(parent)
	if !ok {
		return nil, false
	}

	return k.Children, true
}

func nearest(word string, candidates []*Key) []*Key {
	budget := budgetFor(word)

	type scored struct {
		key      *Key
		distance int
	}

	near := make([]scored, 0, len(candidates))

	for _, c := range candidates {
		_, name, found := cutLast(c.Path)
		if !found {
			name = c.Path
		}

		distance := editDistance(fold(word), fold(name))
		if distance <= budget {
			near = append(near, scored{key: c, distance: distance})
		}
	}

	slices.SortFunc(near, func(a, b scored) int {
		if a.distance != b.distance {
			return a.distance - b.distance
		}

		return strings.Compare(a.key.Path, b.key.Path)
	})

	if len(near) > maxCandidates {
		near = near[:maxCandidates]
	}

	out := make([]*Key, len(near))
	for i, s := range near {
		out[i] = s.key
	}

	return out
}

func budgetFor(word string) int {
	switch n := len([]rune(word)); {
	case n <= shortWord:
		return 0
	case n <= mediumWord:
		return mediumDistance
	default:
		return longDistance
	}
}

func fold(s string) string {
	return strings.ToLower(s)
}

func cutLast(path string) (prefix, last string, found bool) {
	i := strings.LastIndexByte(path, '.')
	if i < 0 {
		return "", path, false
	}

	return path[:i], path[i+1:], true
}

// Optimal string alignment, not full Damerau-Levenshtein: a key is mistyped once
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	if len(x) == 0 {
		return len(y)
	}
	if len(y) == 0 {
		return len(x)
	}

	prev2 := make([]int, len(y)+1)
	prev := make([]int, len(y)+1)
	curr := make([]int, len(y)+1)

	for j := range prev {
		prev[j] = j
	}

	for i := 1; i <= len(x); i++ {
		curr[0] = i

		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}

			curr[j] = min(
				prev[j]+1,
				curr[j-1]+1,
				prev[j-1]+cost,
			)

			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				curr[j] = min(curr[j], prev2[j-2]+1)
			}
		}

		prev2, prev, curr = prev, curr, prev2
	}

	return prev[len(y)]
}
