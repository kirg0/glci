package app

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
)

func VarsInputFor(ctx context.Context, root string, opts LintOptions, loaded config.Result, flags CheckFlags) (*check.VarsInput, errs.List) {
	return varsInputWith(ctx, root, opts, loaded, flags, nil)
}

func varsInputWith(ctx context.Context, root string, opts LintOptions, loaded config.Result, flags CheckFlags, stored []vars.Var) (*check.VarsInput, errs.List) {
	r := newRunVariables(ctx, root, opts, localFacts(loaded.Local))
	r.server(loaded.Config.GitLab)
	r.configPath = configPathFact(root, opts.File, asTemplateOf(opts, loaded.Config.Template))
	r.protected = protectedIn(loaded.Config)
	diags, _ := r.readFiles()
	facts := r.facts()
	predef, _ := vars.ConfigPredefined(facts)
	hides := r.protected.hiding(predef)

	cfg, keys := loaded.Config, loaded.ConfigKeys
	store := vars.NewStore()
	for _, v := range shown(savedVars(loaded), hides) {
		store.Set(v)
	}
	for _, v := range shown(stored, hides) {
		store.Set(v)
	}
	opts.setOn(store)
	for _, v := range r.files {
		store.Set(v)
	}
	for _, v := range shown(opts.Vars, hides) {
		store.Set(v)
	}

	target, _ := targetOf(opts, cfg.GitLab)

	return &check.VarsInput{
		Chain:      store.Raw(),
		Predefined: predef,
		ProjectDir: vars.ProjectDir(facts),
		Declared:   declaredVars(cfg, keys),
		Ignore:     append(slices.Clone(cfg.IgnoreVars), flags.IgnoreVars...),
		IfNames:    ifNames(target),
	}, diags
}

func savedVars(loaded config.Result) []vars.Var {
	cfg := loaded.Config
	var out []vars.Var
	for _, name := range slices.Sorted(maps.Keys(cfg.Variables)) {
		v := cfg.Variables[name]
		if v.Default == "" {
			continue
		}
		out = append(out, vars.Var{
			Name:   name,
			Value:  v.Default,
			Level:  vars.LevelSaved,
			Source: vars.SourceConfig,
			Origin: loaded.ConfigFile,
			Pos:    loaded.ConfigKeys.Pos("variables." + name + ".default"),
		})
	}

	return out
}

func declaredVars(cfg config.Config, keys config.Keys) []check.DeclaredVar {
	out := make([]check.DeclaredVar, 0, len(cfg.Variables)+len(cfg.Secrets))
	for _, name := range slices.Sorted(maps.Keys(cfg.Variables)) {
		out = append(out, check.DeclaredVar{
			Name:      name,
			Protected: cfg.Variables[name].Protected,
			Pos:       keys.Pos("variables." + name),
		})
	}
	for i, s := range cfg.Secrets {
		out = append(out, check.DeclaredVar{
			Name:      s.Name,
			Secret:    true,
			File:      s.Type == config.SecretTypeFile,
			Protected: s.Protected,
			Pos:       keys.Pos(fmt.Sprintf("secrets[%d].name", i)),
		})
	}

	return out
}

func ifNames(target gitlabver.Target) func(expr string) ([]vars.Ref, error) {
	return func(expr string) ([]vars.Ref, error) {
		tokens, err := rules.Lex(expr, target)
		if err != nil {
			return nil, err
		}
		var refs []vars.Ref
		for _, t := range tokens {
			if t.Kind == rules.KindVariable {
				refs = append(refs, vars.Ref{Name: t.Value, Text: t.Text, Start: t.Offset, End: t.Offset + len(t.Text)})
			}
		}

		return refs, nil
	}
}
