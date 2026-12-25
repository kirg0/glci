package resolve

import (
	"cmp"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/errs"
)

type serverFinding struct {
	diag  int
	input int
	rank  int
	text  string
}

// BaseInput#validate_param!, v18.11.9-ee: the default before the value, each through type, options and regex
const (
	rankDefaultType = iota
	rankDefaultOptions
	rankDefaultRegex
	rankType
	rankOptions
	rankRegex
)

// Interpolator#errors, v18.11.9-ee: the server joins the first three errors of the first layer that has any
const serverLineErrors = 3

func carryLine(diags *errs.List, findings []serverFinding) int {
	if len(findings) == 0 {
		return -1
	}
	texts := make([]string, 0, serverLineErrors)
	for _, f := range findings[:min(len(findings), serverLineErrors)] {
		texts = append(texts, f.text)
	}
	line := strings.Join(texts, ", ")
	first := findings[0].diag
	if diags.Errs[first].Msg == line {
		return -1
	}
	diags.Errs[first].Hint = refusal(line)

	return first
}

func inputLayer(findings []serverFinding) []serverFinding {
	out := slices.Clone(findings)
	slices.SortStableFunc(out, func(a, b serverFinding) int {
		if c := cmp.Compare(a.input, b.input); c != 0 {
			return c
		}

		return cmp.Compare(a.rank, b.rank)
	})

	return out
}
