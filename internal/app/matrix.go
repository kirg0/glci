package app

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/resolve"
)

type MatrixColumn struct {
	Profile string
	Resolve string
	CheckResult
	Err error
}

type MatrixResult struct {
	Columns []MatrixColumn
	// The section of the whole set, after the columns; no checks when none of the set is selected
	Set      CheckResult
	SetErr   error
	Diags    errs.List
	Warnings errs.List
	Err      error
	failOn   config.FailOn
}

func (m MatrixResult) FailOn() config.FailOn { return m.failOn }

func (m MatrixResult) Mask() func(string) string {
	var masks []func(string) string
	for _, c := range m.Columns {
		if c.Mask != nil {
			masks = append(masks, c.Mask)
		}
	}
	if len(masks) == 0 {
		return nil
	}

	return func(text string) string {
		for _, mask := range masks {
			text = mask(text)
		}

		return text
	}
}

// Nil names take default and then every declared profile in the order of the file
func Matrix(ctx context.Context, opts LintOptions, flags CheckFlags, names []string, em *events.Emitter) MatrixResult {
	var out MatrixResult
	set, loaded := startProfiles(ctx, "matrix", opts, names, em)
	if !set.Diags.IsEmpty() || set.Err != nil {
		out.Warnings, out.Diags, out.Err = set.Warnings, set.Diags, set.Err

		return out
	}
	out.failOn = FailOnFor(loaded.Config.Checks, flags)

	var profiles []check.ProfileJobs
	eachProfile(ctx, "matrix", opts, set.Names, em, func(name, kind string, pr ProfileResult, runErr error, em *events.Emitter) {
		col, jobs := matrixColumn(ctx, opts, name, kind, pr, runErr, flags, em)
		out.Columns = append(out.Columns, col)
		profiles = append(profiles, check.ProfileJobs{Profile: name, Jobs: jobs})
	})
	if ctx.Err() != nil {
		out.Err = canceled(ctx, em, nil)

		return out
	}
	out.Set, out.SetErr = matrixSetChecks(ctx, loaded.Config.Checks, flags, asTemplateOf(opts, loaded.Config.Template), profiles, out.Mask(), em)

	return out
}

type profileSet struct {
	Names    []string
	Profiles map[string]profile.Profile
	root     string
	Diags    errs.List
	Warnings errs.List
	Err      error
}

func startProfiles(ctx context.Context, command string, opts LintOptions, names []string, em *events.Emitter) (profileSet, config.Result) {
	var out profileSet
	started := events.RunStarted{Version: Version(), Command: command}

	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		em.Emit(events.TypeRunStarted, started)
		out.Diags.Add(errs.New("cfg.file", errs.Position{}, "cannot use the project root: "+err.Error()))
		EmitDiags(em, out.Diags)
		out.Err = err

		return out, config.Result{}
	}
	if opts.Files == nil {
		if src, err := parser.ReadFile(configPath(root, opts.File)); err == nil {
			started.ConfigHash = ConfigHash(src)
		}
	}
	em.Emit(events.TypeRunStarted, started)

	unnamed := opts
	unnamed.Profile = ""
	loaded, profiles, diags := loadConfig(ctx, root, unnamed)
	out.Names, out.Profiles, out.root = names, profiles, root
	if diags.IsEmpty() {
		var missing errs.List
		out.Names, missing = matrixProfiles(names, loaded)
		diags.Append(missing)
	}
	if !diags.IsEmpty() {
		out.Warnings, out.Diags, out.Err = loaded.Warnings, diags, diags
		emitWarnings(em, out.Warnings)
		EmitDiags(em, out.Diags)
	}

	return out, loaded
}

func eachProfile(ctx context.Context, command string, opts LintOptions, names []string, em *events.Emitter, column func(name, kind string, pr ProfileResult, runErr error, em *events.Emitter)) {
	eachResolved(ctx, command, opts, profileInputs(opts.ProfileInput, names), func(i int, kind string, pr ProfileResult, runErr error) {
		em.Emit(events.TypeProfileStarted, events.ProfileStarted{Profile: names[i], Resolve: kind})
		column(names[i], kind, pr, runErr, em.ForProfile(names[i]))
	})
}

func profileInputs(flags ProfileInput, names []string) []ProfileInput {
	inputs := make([]ProfileInput, 0, len(names))
	for _, name := range names {
		p := flags
		p.Profile, p.Named = name, NamesRun(name)
		inputs = append(inputs, p)
	}

	return inputs
}

// Phases 1-8 for the inputs without events; the error of the run goes to the last profile it reached.
// After a cancellation only that profile is shown: the others would not start phase 9
func eachResolved(ctx context.Context, command string, opts LintOptions, inputs []ProfileInput, each func(i int, kind string, pr ProfileResult, runErr error)) {
	if opts.session == nil {
		opts.session = newIncludeSession(envSecretSource(ctx, opts.Environ))
		defer opts.session.wipe()
	}
	resolved, runErr := ResolveProfiles(ctx, command, opts, inputs, nil)

	for i, pr := range resolved.Profiles {
		last := i == len(resolved.Profiles)-1
		if ctx.Err() != nil && (!last || runErr == nil) {
			continue
		}
		kind := events.ResolveRun
		if resolved.Invariant && i > 0 {
			kind = events.ResolveFork
		}
		var err error
		if last {
			err = runErr
		}
		each(i, kind, pr, err)
	}
}

// Ahead of the run, for a caller that must refuse before it draws: a configuration that does not load is the run's to report
func UndefinedProfiles(ctx context.Context, opts LintOptions, names []string) errs.List {
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return errs.List{}
	}
	unnamed := opts
	unnamed.Profile = ""
	loaded, _, diags := loadConfig(ctx, root, unnamed)
	if !diags.IsEmpty() {
		return errs.List{}
	}
	_, missing := matrixProfiles(names, loaded)

	return missing
}

func matrixProfiles(names []string, loaded config.Result) ([]string, errs.List) {
	if len(names) == 0 {
		names = append([]string{defaultProfile}, declaredProfiles(loaded)...)
	}
	var set []string
	var missing errs.List
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if e, ok := undefinedProfile(name, loaded); ok {
			missing.Add(e)

			continue
		}
		set = append(set, name)
	}

	return set, missing
}

func declaredProfiles(loaded config.Result) []string {
	names := slices.Collect(maps.Keys(loaded.Config.Profiles))
	slices.SortFunc(names, func(a, b string) int {
		pa, pb := loaded.ConfigKeys.Pos("profiles."+a), loaded.ConfigKeys.Pos("profiles."+b)

		return cmp.Or(cmp.Compare(pa.Line, pb.Line), cmp.Compare(pa.Col, pb.Col), strings.Compare(a, b))
	})

	return slices.DeleteFunc(names, func(name string) bool { return name == defaultProfile })
}

// A fork does not run group B again: it is that of the first profile. The jobs are nil when the profile does not resolve
func matrixColumn(ctx context.Context, opts LintOptions, name, kind string, pr ProfileResult, runErr error, flags CheckFlags, em *events.Emitter) (MatrixColumn, *check.JobsInput) {
	jobs := &jobsSnapshot{}
	list, err := resolveColumn(ctx, "matrix", kind, pr, runErr, jobs, em)
	col := MatrixColumn{Profile: name, Resolve: kind, Err: err}
	res := CheckResult{ListResult: list, FailOn: FailOnFor(list.checks, flags), Mask: list.mask}
	if err != nil {
		col.CheckResult = res

		return col, nil
	}

	outcomes, err := matrixChecks(ctx, opts, list.LintResult, jobs, flags, kind == events.ResolveFork, em)
	res.Checks = outcomes
	col.CheckResult, col.Err = res, err
	if list.Resolved == nil {
		return col, nil
	}

	return col, jobs.input
}

// A fork shows no diagnostics of phases 1-8 again: they are those of the first profile
func resolveColumn(ctx context.Context, command, kind string, pr ProfileResult, runErr error, hook resolve.Hook, em *events.Emitter) (ListResult, error) {
	lint := pr.Result
	if kind == events.ResolveFork {
		lint.Warnings = errs.List{}
	} else {
		emitWarnings(em, lint.Warnings)
		EmitDiags(em, lint.Diags)
	}
	if runErr != nil || !pr.complete() {
		return ListResult{LintResult: lint}, runErr
	}
	resolved, err := profileRun(ctx, command, pr.State, &lint, hook, em)
	if traceErr := lint.traced(pr.State, lint.variables.opts.Explain); err == nil {
		err = traceErr
	}

	return ListResult{LintResult: lint, Resolved: resolved}, err
}

func profileRun(ctx context.Context, command string, st *resolve.State, lint *LintResult, hook resolve.Hook, em *events.Emitter) (*events.PipelineResolved, error) {
	snap := &resolvedSnapshot{}
	reached := &lastPhase{}
	hooks := []resolve.Hook{reached}
	var children *downstreamHook
	if lint.downstream != nil {
		children = lint.downstream.hook(lint.variables, hookChain{snap, hook}, false)
		hooks = append(hooks, children)
	}
	pipe, err := resolve.NewPipeline(resolve.PipelineOptions{
		Phases: profilePhases(lint.variables),
		Hooks:  append(hooks, snap, hook),
	})
	if err != nil {
		return nil, err
	}
	diagsFrom, warningsFrom := len(st.Diag.Errs), len(st.Warnings.Errs)
	pipe.Run(ctx, st)

	diags := errs.List{Errs: slices.Clone(st.Diag.Errs[diagsFrom:])}
	warnings := errs.List{Errs: slices.Clone(st.Warnings.Errs[warningsFrom:])}
	lint.variables.noteReads(lint.variables.namedIn(st))
	warnings.Append(lint.variables.takeNotes())
	lint.Diags.Append(diags)
	lint.Warnings.Append(warnings)
	lint.Pipeline = st.Typed
	if reached.last != "" {
		lint.Reached = reached.last
	}
	emitWarnings(em, children.shown(warnings))
	EmitDiags(em, children.shown(diags))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if lint.Failed() {
		return nil, nil
	}
	if !snap.taken {
		return nil, fmt.Errorf("%s: phase 12 never ran, so there is no composition to show", command)
	}
	em.Emit(events.TypePipelineResolved, snap.payload)

	return &snap.payload, nil
}

func matrixChecks(ctx context.Context, opts LintOptions, lint LintResult, jobs *jobsSnapshot, flags CheckFlags, fork bool, em *events.Emitter) ([]check.Outcome, error) {
	reg, err := NewCheckRegistry()
	if err != nil {
		return nil, err
	}
	sel, err := TreeSelection(lint.checks, flags)
	if err != nil {
		return nil, err
	}
	plan := slices.DeleteFunc(reg.Plan(sel), func(s check.Step) bool { return s.Scope == check.ScopeSet })
	if fork {
		plan = slices.DeleteFunc(plan, func(s check.Step) bool { return !slices.Contains(sel.Also, s.ID) })
	}
	env := NewCheckEnvFor(lint.checks, true, CheckInputs{
		Root:               lint.root,
		Target:             lint.target,
		NoGit:              opts.NoGit,
		Environ:            opts.Environ,
		LocalDefaultBranch: lint.loaded.Local.DefaultBranch,
		Pipeline:           lint.Pipeline,
		Resolve:            ResolveReportOf(lint),
		Jobs:               jobs.input,
		AsTemplate:         lint.asTemplate,
		ConfigFile:         configFileOf(lint.loaded),
		ConfigSource:       lint.loaded.ConfigSource,
	})

	EmitPlan(em, check.PlanResources(plan, env))
	outcomes, err := check.Run(ctx, plan, env, RunOptionsFor(flags))
	if ctx.Err() != nil {
		emitCheckResults(em, outcomes, lint.mask)

		return outcomes, ctx.Err()
	}
	if err != nil {
		return outcomes, err
	}
	EmitMaskedChecks(em, outcomes, lint.mask)

	return outcomes, nil
}

// The section without a profile: its checks read phase 11 of every column
func matrixSetChecks(ctx context.Context, c config.Checks, flags CheckFlags, asTemplate bool, profiles []check.ProfileJobs, mask func(string) string, em *events.Emitter) (CheckResult, error) {
	res := CheckResult{FailOn: FailOnFor(c, flags)}
	reg, err := NewCheckRegistry()
	if err != nil {
		return res, err
	}
	sel, err := TreeSelection(c, flags)
	if err != nil {
		return res, err
	}
	plan := slices.DeleteFunc(reg.Plan(sel), func(s check.Step) bool { return s.Scope != check.ScopeSet })
	if len(plan) == 0 {
		return res, nil
	}
	env := NewCheckEnvFor(c, true, CheckInputs{Set: &check.SetInput{Profiles: profiles}, AsTemplate: asTemplate})

	EmitPlan(em, check.PlanResources(plan, env))
	res.Checks, err = check.Run(ctx, plan, env, RunOptionsFor(flags))
	if ctx.Err() != nil {
		emitCheckResults(em, res.Checks, mask)

		return res, canceled(ctx, em, nil)
	}
	if err != nil {
		return res, err
	}
	EmitMaskedChecks(em, res.Checks, mask)

	return res, nil
}
