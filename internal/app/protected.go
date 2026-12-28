package app

import (
	"slices"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/vars"
)

const refProtectedVar = "CI_COMMIT_REF_PROTECTED"

type protectedNames struct {
	variables, secrets map[string]bool
}

func protectedIn(cfg config.Config) protectedNames {
	out := protectedNames{variables: map[string]bool{}, secrets: map[string]bool{}}
	for name, v := range cfg.Variables {
		out.variables[name] = v.Protected
	}
	for _, s := range cfg.Secrets {
		out.secrets[s.Name] = s.Protected
	}

	return out
}

// Asks the synthesized variables, not a collection: neither --var nor a profile variable opens the filter
func (p protectedNames) hiding(predef vars.Result) func(vars.Var) bool {
	ref, _ := predef.Lookup(refProtectedVar)

	return func(v vars.Var) bool {
		switch {
		case ref.Value == "true":
			return false
		case v.Level == vars.LevelSecret, fromFormSecret(v):
			return p.secrets[v.Name]
		case v.Level == vars.LevelSaved:
			return p.variables[v.Name]
		default:
			return false
		}
	}
}

func (r *runVariables) hiding() func(vars.Var) bool {
	predef, _ := vars.ConfigPredefined(r.facts())

	return r.protected.hiding(predef)
}

func (r *runVariables) secretsNotNeeded(cfg config.Config) []string {
	hides := r.hiding()
	egress := cfg.SecretEgress()
	var out []string
	for _, name := range declaredSecrets(cfg) {
		sent := slices.ContainsFunc(egress, func(e config.SecretEgress) bool { return e.Secret == name })
		if !sent && hides(vars.Var{Name: name, Level: vars.LevelSecret}) {
			out = append(out, name)
		}
	}

	return out
}

func shown(defs []vars.Var, hides func(vars.Var) bool) []vars.Var {
	return slices.DeleteFunc(slices.Clone(defs), hides)
}

// Nameless: the runner pass looks references up among the masked values too, and $NAME must not reach this one
func hiddenSecrets(defs []vars.Var, hides func(vars.Var) bool) []vars.Var {
	var out []vars.Var
	for _, v := range defs {
		if hides(v) {
			out = append(out, vars.Var{Value: v.Value, Raw: true, Masked: true, Level: v.Level, Source: v.Source, Origin: v.Origin})
		}
	}

	return out
}
