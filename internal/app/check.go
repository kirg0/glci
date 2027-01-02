package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/kirg0/glci/internal/baseline"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

type CheckResult struct {
	ListResult
	Checks []check.Outcome
	FailOn config.FailOn
	// Nil when the run stopped before the variables were collected: there is nothing to mask then
	Mask func(string) string
	// Nil unless every phase ran clean
	Composition *baseline.Entry
	Asked       bool

	storeFailed bool
	env         *check.Env
	stored      []vars.Var
}

// Code 5 of SPEC §6.4: sec.store failed on a wrong password or a damaged store; a missing password is code 5 for run alone
func (r CheckResult) SecretStoreFailed() bool {
	return r.storeFailed
}

func CheckSelection(c config.Checks, f CheckFlags) (check.Selection, error) {
	sel, err := SelectionFor(c, f)
	if err != nil {
		return check.Selection{}, err
	}
	sel.Groups = []check.Group{
		check.GroupEnvironment,
		check.GroupConfiguration,
		check.GroupConnections,
		check.GroupData,
		check.GroupRunnable,
	}

	return sel, nil
}

// A nil term never prompts: the password then comes from the environment only
func Check(ctx context.Context, opts LintOptions, flags CheckFlags, term secrets.Terminal, em *events.Emitter) (CheckResult, error) {
	use := useAgent(opts.Environ, opts.Agent)

	return checkWith(ctx, opts, flags, em, use, func(root string, f *secrets.File) (check.SecretsState, error) {
		return checkPassword(root, opts.Environ, flags, term, use.keyFor(ctx, root, f))
	})
}

func checkWith(ctx context.Context, opts LintOptions, flags CheckFlags, em *events.Emitter, use *agentUse, password passwordSource) (CheckResult, error) {
	secrets := &secretSource{ctx: ctx, agent: use, password: password, typed: typedSecrets(opts.Vars)}

	return checkedRun(ctx, opts, flags, em, checkedCommand{
		name:      "check",
		selection: CheckSelection,
		secrets:   secrets,
		gather:    gatherSecrets(ctx, opts, flags, secrets),
	})
}

func gatherSecrets(ctx context.Context, opts LintOptions, flags CheckFlags, secrets *secretSource) func(LintResult, *CheckInputs) (errs.List, error) {
	return func(lint LintResult, in *CheckInputs) (errs.List, error) {
		var err error
		in.Secrets, err = secrets.take(lint.root, declaredSecrets(lint.loaded.Config))
		withEgress(&in.Secrets, lint.loaded, opts.AskedHosts)
		if lint.variables != nil {
			in.Secrets.NotNeeded = lint.variables.secretsNotNeeded(lint.loaded.Config)
		}
		in.Secrets.Session = askedNames(opts.Vars)
		in.Secrets.Moved = flags.Strategies.movedNames()
		warnings := saveSession(ctx, lint.root, in.Secrets.Vault, flags.Session)
		if in.Secrets.AgentErr != nil {
			if w := agentWarning(in.Secrets.AgentErr); !opts.noted[w.Msg] {
				warnings.Add(w)
				if opts.noted != nil {
					opts.noted[w.Msg] = true
				}
			}
		}
		// A pipeline means phase 3 ran, and it has already reported every --var-file error
		in.stored = vaultVars(in.Secrets.Vault)
		if lint.Pipeline != nil {
			in.Vars, _ = varsInputWith(lint.variables.ctx, lint.root, lint.variables.opts, lint.loaded, flags, in.stored)
		}

		return warnings, err
	}
}

type checkedCommand struct {
	name      string
	offline   bool
	selection func(config.Checks, CheckFlags) (check.Selection, error)
	secrets   *secretSource
	gather    func(LintResult, *CheckInputs) (errs.List, error)
	hooks     []resolve.Hook
}

func checkedRun(ctx context.Context, opts LintOptions, flags CheckFlags, em *events.Emitter, cmd checkedCommand) (CheckResult, error) {
	snap := &resolvedSnapshot{}
	jobs := &jobsSnapshot{}
	comp := &compositionSnapshot{}
	instances := &instancesSnapshot{}
	if cmd.secrets != nil {
		defer cmd.secrets.wipe()
		if opts.session == nil {
			opts.session = newIncludeSession(cmd.secrets)
			defer opts.session.wipe()
		}
		opts.session.secrets = cmd.secrets
	}
	flags.Strategies.noteRun()
	written := moveLeaks(ctx, opts, cmd.secrets, flags.Session, flags.Strategies)
	written.Append(saveStrategies(opts, flags.Strategies))
	if flags.RestrictStore {
		written.Append(restrictStore(opts))
	}
	opts.pinnedSources = !cmd.offline
	opts.storeReported = cmd.secrets != nil
	lint, err := resolveRun(ctx, cmd.name, opts, em, append(hookChain{snap, jobs, comp, instances}, cmd.hooks...), resolve.PhaseGraph)
	flags.Strategies.noteRead(lint.loaded)
	res := CheckResult{ListResult: ListResult{LintResult: lint}, FailOn: FailOnFor(lint.checks, flags), Mask: lint.mask, Asked: flags.Prompt}
	res.Warnings.Append(written)
	emitWarnings(em, written)
	if err != nil {
		return res, err
	}
	if !lint.Failed() {
		if !snap.taken {
			return res, fmt.Errorf("%s: phase 12 never ran, so there is no composition to show", cmd.name)
		}
		res.Resolved = &snap.payload
		res.Hidden = announceHidden(opts, lint)
		announceSkipped(opts, lint)
		res.Composition = comp.of(ranProfile(opts, lint))
		em.Emit(events.TypePipelineResolved, snap.payload)
		announceJobs(opts, lint, instances.jobs)
		emitHidden(em, res.Hidden)
	}

	reg, err := NewCheckRegistry()
	if err != nil {
		return res, err
	}
	sel, err := cmd.selection(lint.checks, flags)
	if err != nil {
		return res, err
	}
	plan := reg.Plan(sel)
	in := CheckInputs{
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
		Prompt:             flags.Prompt,
		DockerHost:         flags.DockerHost,
		PullPolicy:         PullPolicyFor(lint.loaded.Config.Runtime, flags),
		Limits:             lint.loaded.Config.GitLab.Limits,
		NoCache:            flags.NoCache,
		NoArtifacts:        flags.NoArtifacts,
		Recheck:            flags.Recheck,
		dialer:             opts.Dialer,
	}
	defer in.Secrets.Wipe()
	if cmd.gather != nil {
		warnings, err := cmd.gather(lint, &in)
		if len(in.stored) > 0 && lint.variables != nil {
			res.Mask = lint.variables.maskWith(in.stored)
		}
		res.Warnings.Append(warnings)
		emitWarnings(em, warnings)
		if ctx.Err() != nil {
			return res, canceled(ctx, em, err)
		}
		if err != nil {
			return res, err
		}
	}
	res.stored = in.stored
	if lint.variables != nil && in.Jobs != nil {
		in.expandPath = pathExpander(res, opts)
	}
	env := NewCheckEnvFor(lint.checks, cmd.offline || opts.Offline, in)
	res.env = env

	EmitPlan(em, check.PlanResources(plan, env))
	runOpts := RunOptionsFor(flags)
	runOpts.Parallelism = opts.parallelism
	runOpts.Completed = opts.checkDone
	restoreErr := env.Restore(ctx)
	outcomes, err := RunChecks(ctx, plan, env, runOpts, res.Mask, em)
	if err == nil && restoreErr == nil {
		_ = env.Persist(ctx)
	}
	flags.Strategies.noteOffers(outcomes)
	res.Checks = outcomes
	res.storeFailed = IsSecretStoreError(in.Secrets.Err) && slices.ContainsFunc(outcomes, func(o check.Outcome) bool {
		return o.Spec.ID == check.SecStore && o.Result.Status == check.StatusFail
	})
	if err != nil && ctx.Err() != nil {
		return res, canceled(ctx, em, err)
	}

	return res, err
}

type hookChain []resolve.Hook

func (h hookChain) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	for _, hook := range h {
		hook.AfterPhase(id, st)
	}
}

func (h hookChain) readDownstream(d *downstreamHook) {
	for _, hook := range h {
		if r, ok := hook.(downstreamReader); ok {
			r.readDownstream(d)
		}
	}
}
