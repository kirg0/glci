package vars

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

const MaskText = "[MASKED]"

func (c Collection) Mask(text string) string {
	return MaskIn(text, c.masking())
}

// The form of Gitlab::Ci::MaskSecret, for a server text glci repeats: [MASKED] and an x per byte past eight, an x per byte below
func (c Collection) MaskAsServer(text string) string {
	for _, v := range secretsIn(c.masking()) {
		text = strings.ReplaceAll(text, v.Value, serverMask(v.Value))
	}

	return text
}

// A fact of a job is no secret, and every condition of a rule masks: laying the facts here would cost each job a store
func (c Collection) masking() []Var {
	c.under = nil

	return append(c.Vars(), c.maskOnly...)
}

func (c Collection) HasSecrets() bool {
	return len(secretsIn(c.masking())) > 0
}

func (c Collection) SecretsWithin(text string) []Var {
	var out []Var
	for _, v := range c.masking() {
		if (v.Masked || v.File) && v.Value != "" && strings.Contains(text, v.Value) {
			v.Masked = true
			out = append(out, v)
		}
	}

	return out
}

func SecretValues(defs []Var) []string {
	var out []string
	for _, v := range defs {
		if (v.Masked || v.File) && v.Value != "" && !slices.Contains(out, v.Value) {
			out = append(out, v.Value)
		}
	}

	return out
}

func serverMask(value string) string {
	if len(value) < len(MaskText) {
		return strings.Repeat("x", len(value))
	}

	return MaskText + strings.Repeat("x", len(value)-len(MaskText))
}

// A variable shadowed in a collection keeps a secret value all the same: vs may hold several values of one name
func MaskIn(text string, vs []Var) string {
	for _, form := range maskedForms(vs) {
		text = strings.ReplaceAll(text, form, MaskText)
	}

	return text
}

// Messages put values through strconv.Quote, and there a quote, a backslash or a line break of a secret is escaped
func maskedForms(vs []Var) []string {
	var forms []string
	for _, v := range secretsIn(vs) {
		quoted := strconv.Quote(v.Value)
		forms = append(forms, v.Value, quoted[1:len(quoted)-1])
	}
	slices.SortFunc(forms, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b))
	})

	return slices.Compact(forms)
}

func secretsIn(vs []Var) []Var {
	var secrets []Var
	for _, v := range vs {
		if (v.Masked || maskedName(v.Name)) && v.Value != "" {
			secrets = append(secrets, v)
			// The path of include:project is lowercased before a message names it
			if lower := strings.ToLower(v.Value); lower != v.Value {
				v.Value = lower
				secrets = append(secrets, v)
			}
		}
	}
	slices.SortFunc(secrets, func(a, b Var) int {
		if n := cmp.Compare(len(b.Value), len(a.Value)); n != 0 {
			return n
		}

		return cmp.Compare(a.Name, b.Name)
	})

	return secrets
}
