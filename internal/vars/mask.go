package vars

import (
	"cmp"
	"slices"
	"strings"
)

const MaskText = "[MASKED]"

func (c Collection) Mask(text string) string {
	return MaskIn(text, c.Vars())
}

// A variable shadowed in a collection keeps a secret value all the same: vs may hold several values of one name
func MaskIn(text string, vs []Var) string {
	var secrets []Var
	for _, v := range vs {
		if (v.Masked || maskedName(v.Name)) && v.Value != "" {
			secrets = append(secrets, v)
		}
	}
	slices.SortFunc(secrets, func(a, b Var) int {
		if n := cmp.Compare(len(b.Value), len(a.Value)); n != 0 {
			return n
		}

		return cmp.Compare(a.Name, b.Name)
	})
	for _, v := range secrets {
		text = strings.ReplaceAll(text, v.Value, MaskText)
	}

	return text
}
