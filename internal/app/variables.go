package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

type runVariables struct {
	ctx   context.Context
	root  string
	opts  LintOptions
	files []vars.Var
	saved []vars.Var
	git   *gitctx.Context

	localDefaultBranch string
	serverURL          string
	serverVersion      string
	downstream         *downstreamVars
}

func newRunVariables(ctx context.Context, root string, opts LintOptions, localDefaultBranch string) *runVariables {
	return &runVariables{ctx: ctx, root: root, opts: opts, localDefaultBranch: localDefaultBranch}
}

func (r *runVariables) server(gitlab config.GitLab) {
	r.serverURL = gitlab.URL
	r.serverVersion = statedServerVersion(r.opts, gitlab)
}

func (r *runVariables) readFiles() (errs.List, error) {
	var diags errs.List
	var failed []error
	for _, path := range r.opts.VarFiles {
		defs, list, err := readVarFile(r.root, path)
		diags.Append(list)
		r.files = append(r.files, defs...)
		if err != nil {
			failed = append(failed, err)
		}
	}

	return diags, errors.Join(failed...)
}

func (r *runVariables) include() resolve.IncludeVariables {
	return resolve.IncludeVariables{
		Collection: r.collection,
		Strict:     r.opts.StrictVars,
		Changes:    func() *rules.Changes { return rules.NewChanges(r.changesBase()) },
		Exists:     r.exists,
	}
}

func (r *runVariables) exists() *rules.Exists {
	if r.opts.NoGit {
		return nil
	}
	head := r.gitContext().HeadSHA
	if !head.OK() {
		return nil
	}

	return rules.NewExists(gitctx.Differ{Root: r.root, Git: gitctx.CLI{}, Ctx: r.ctx}, head.Text)
}

func (r *runVariables) mask(text string) string {
	return r.collection().Mask(text)
}

func (r *runVariables) maskWith(extra []vars.Var) func(string) string {
	return func(text string) string {
		return vars.MaskIn(text, append(r.collection().Vars(), extra...))
	}
}

func (r *runVariables) collection() vars.Collection {
	predef, _ := vars.ConfigPredefined(r.facts())
	store := vars.NewStore()
	predef.Put(store)
	if r.opts.HostEnv {
		for _, v := range vars.HostEnv(r.opts.Environ) {
			store.Set(v)
		}
	}
	for _, v := range r.saved {
		store.Set(v)
	}
	if r.downstream != nil {
		for _, v := range slices.Concat(r.downstream.carried, r.downstream.pipeline) {
			store.Set(v)
		}

		return store.Config()
	}
	r.opts.setOn(store)
	for _, v := range r.files {
		store.Set(v)
	}
	for _, v := range r.opts.Vars {
		store.Set(v)
	}

	return store.Config()
}

func readVarFile(root, path string) ([]vars.Var, errs.List, error) {
	var diags errs.List
	at := errs.At(path, 0, 0)

	abs, err := fsguard.ResolveFlagPath(root, path)
	if err != nil {
		diags.Addf("cfg.file", at, "cannot use --var-file %s: %v", path, err)

		return nil, diags, nil
	}
	raw, err := readFlagFile(abs)
	if err != nil {
		diags.Addf("cfg.file", at, "%v", err)

		return nil, diags, err
	}

	switch strings.ToLower(filepath.Ext(path)) {
	case ".yml", ".yaml":
		defs, list := yamlVarFile(path, raw)

		return defs, list, nil
	default:
		defs, list := vars.ParseDotenv(path, raw)

		return defs, list, nil
	}
}

func yamlVarFile(path string, raw []byte) ([]vars.Var, errs.List) {
	res, diags := yamlutil.ParseAsWritten(path, raw)
	if !diags.IsEmpty() || res.Body == nil {
		return nil, diags
	}
	body, expanded := yamlutil.ExpandAnchors(path, res.Body, yamlutil.NewAliasBudget())
	if !expanded.IsEmpty() {
		return nil, expanded
	}

	entries, ok := yamlutil.Mapping(path, body)
	if !ok {
		diags.Addf("cfg.file", position(yamlutil.NodePos(path, body)),
			"--var-file %s must be a mapping of variable names to values", path)

		return nil, diags
	}

	var out []vars.Var
	for _, e := range entries {
		at := position(e.Pos)
		if !vars.ValidName(e.Key) {
			diags.Add(vars.InvalidName(e.Key, at))

			continue
		}
		value, isScalar := yamlutil.Scalar(e.Value)
		if !isScalar {
			diags.Addf("cfg.file", position(yamlutil.NodePos(path, e.Value)),
				"the value of variable %s must be a string, a number or a boolean", e.Key)

			continue
		}
		out = append(out, vars.Var{
			Name:   e.Key,
			Value:  value,
			Level:  vars.LevelVarFile,
			Source: vars.SourceDeclared,
			Origin: path,
			Pos:    at,
		})
	}

	return out, diags
}
