package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kirg0/glci/internal/check"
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
	configPath         string
	downstream         *downstreamVars

	secrets func() ([]vars.Var, error)
	notes   *errs.List
	scan    *nameScan
	tags    *tagMessages
}

// The jobs of a run read the facts at once
type tagMessages struct {
	mu   sync.Mutex
	read map[string]gitctx.Value
}

func (r *runVariables) tagMessage(tag string) gitctx.Value {
	r.tags.mu.Lock()
	defer r.tags.mu.Unlock()
	if v, ok := r.tags.read[tag]; ok {
		return v
	}
	v := gitctx.Reader{Root: r.root, NoGit: r.opts.NoGit}.TagMessage(r.ctx, tag)
	r.tags.read[tag] = v

	return v
}

func newRunVariables(ctx context.Context, root string, opts LintOptions, localDefaultBranch string) *runVariables {
	if opts.noted == nil {
		opts.noted = map[string]bool{}
	}

	return &runVariables{
		ctx:                ctx,
		root:               root,
		opts:               opts,
		localDefaultBranch: localDefaultBranch,
		notes:              &errs.List{},
		scan:               &nameScan{},
		tags:               &tagMessages{read: map[string]gitctx.Value{}},
	}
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
	return r.maskWith(nil)(text)
}

func (r *runVariables) maskWith(extra []vars.Var) func(string) string {
	return func(text string) string {
		return vars.MaskIn(text, slices.Concat(r.collection().Vars(), r.opts.Vars, extra))
	}
}

// The collection as a phase reads it: only then does a store that cannot be read concern the result
func (r *runVariables) resolving() vars.Collection {
	if _, err := r.stored(); err != nil && !r.opts.storeReported && r.ctx.Err() == nil {
		r.notes.Add(errs.New(string(check.SecStore), errs.Position{},
			config.SecretsFileName+" cannot be read, so rules and include see its secrets as undefined: "+err.Error()))
	}

	return r.collection()
}

func (r *runVariables) noteReads(names []string) {
	if len(names) == 0 {
		return
	}
	c := r.resolving()
	predef, _ := vars.ConfigPredefined(r.facts())
	seen := map[string]bool{}
	for queue := slices.Clone(names); len(queue) > 0; queue = queue[1:] {
		name := queue[0]
		if seen[name] {
			continue
		}
		seen[name] = true
		v, ok := c.Lookup(name)
		switch {
		case !ok:
		case v.Level == vars.LevelPredefined:
			p, _ := predef.Lookup(name)
			r.notes.Append(p.Warnings)
			if r.downstream != nil {
				r.notes.Append(r.downstream.guesses[name])
			}
		case v.Level <= vars.LevelSaved && !v.Raw && !v.Withheld:
			for _, ref := range vars.Refs(v.Value, vars.SideGitLab) {
				queue = append(queue, ref.Name)
			}
		}
	}
}

// Profiles forked from one resolve share the scan: it reads phases 1-8 only, and costs more than a fork
type nameScan struct {
	done  bool
	names []string
}

func (r *runVariables) namedIn(st *resolve.State) []string {
	if r.scan.done {
		return r.scan.names
	}
	names := slices.Clone(st.IncludeReads.Variables)
	for _, u := range vars.Scan(st.Typed, vars.ScanOptions{IfNames: ifNames(st.Target)}) {
		names = append(names, u.Name)
	}
	slices.Sort(names)
	r.scan.names, r.scan.done = slices.Compact(names), true

	return r.scan.names
}

func (r *runVariables) takeNotes() errs.List {
	var out errs.List
	for _, e := range r.notes.Errs {
		if !r.opts.noted[e.Msg] {
			r.opts.noted[e.Msg] = true
			out.Add(e)
		}
	}
	*r.notes = errs.List{}

	return out
}

func (r *runVariables) stored() ([]vars.Var, error) {
	if r.secrets == nil {
		return nil, nil
	}

	return r.secrets()
}

func (r *runVariables) collection() vars.Collection {
	predef, _ := vars.ConfigPredefined(r.facts())
	store := vars.NewStore()
	for _, v := range r.opts.Vars {
		if fromFormSecret(v) {
			store.MaskOnly(v)
		}
	}
	predef.Put(store)
	if r.opts.HostEnv {
		for _, v := range vars.HostEnv(r.opts.Environ) {
			store.Set(v)
		}
	}
	for _, v := range r.saved {
		store.Set(v)
	}
	secrets, _ := r.stored()
	for _, v := range secrets {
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
	for _, v := range withoutFormSecrets(r.opts.Vars) {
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
