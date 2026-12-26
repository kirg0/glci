package resolve

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
)

const (
	varRefName          = "CI_COMMIT_REF_NAME"
	varTag              = "CI_COMMIT_TAG"
	varPipelineSource   = "CI_PIPELINE_SOURCE"
	varProjectPath      = "CI_PROJECT_PATH"
	varKubernetesActive = "CI_KUBERNETES_ACTIVE"
)

const originJobVariables = "job:variables"

const (
	checkVarExpand = "var.expand"
	checkPipeRules = "pipe.rules"
)

const (
	workflowRuleLoc   = "workflow:rules:rule"
	hintRuleRaises    = "; GitLab evaluates the expression with the variables of the pipeline when it creates it, fails with an internal error and creates no pipeline"
	hintCompareToNull = "compare_to is null; GitLab fails with an internal error when it evaluates this clause and creates no pipeline"
)

const originMatrixVariables = "job:parallel:matrix"

// only:/except: facts come from the collection's predefined variables, never from variables: a job may shadow
type JobRulesOptions struct {
	Variables ConfigVariables

	// Nil fails the evaluation of a job with changes:
	Changes *rules.Changes
	// Nil, or nil returned: every exists: clause is true, with the reason
	Exists func() *rules.Exists
}

type jobRulesPhase struct {
	opts JobRulesOptions
}

func NewJobRulesPhase(opts JobRulesOptions) Phase {
	return jobRulesPhase{opts: opts}
}

func (jobRulesPhase) ID() PhaseID { return PhaseJobrules }

// A second run needs a fresh seeding by phase 10: a rule's needs replace the seeded EffectiveNeeds
func (p jobRulesPhase) Run(_ context.Context, st *State) errs.List {
	pipe := st.Typed
	if pipe == nil {
		st.Jobs = nil

		return errs.List{}
	}
	if st.Jobs == nil {
		return errs.List{}
	}

	if wf := st.Workflow; wf != nil && wf.Evaluated && !wf.Created {
		st.Jobs = []model.ResolvedJob{}

		return errs.List{}
	}

	collection := p.opts.Variables.once()
	var overlay *vars.Overlay
	jobOverlay := func() *vars.Overlay {
		if overlay == nil {
			overlay = vars.NewOverlay(collection.get(), vars.LevelJob)
		}

		return overlay
	}
	environments := map[vars.Environment]*vars.Overlay{}
	jobLayer := func(job, matrix model.Variables, env *model.Environment) (vars.Collection, func() vars.Collection) {
		layers := []vars.Declared{
			{Block: job, Origin: originJobVariables},
			{Block: matrix, Origin: originMatrixVariables},
		}
		raw, expanded := jobOverlay().Over(layers...)
		if env == nil || env.Name == "" {
			return raw, expanded
		}

		name, _, _ := expanded().Expand(env.Name, vars.SideGitLab, vars.Options{})
		key := vars.Environment{Name: name, URL: env.URL, Tier: env.DeploymentTier, Action: env.Action}
		o, ok := environments[key]
		if !ok {
			o = vars.NewOverlay(withEnvironment(collection.get(), key), vars.LevelJob)
			environments[key] = o
		}

		return o.Over(layers...)
	}
	acyclic := func(env model.Variables) bool {
		return jobOverlay().Acyclic(
			vars.Declared{Block: env, Origin: originJobVariables},
			vars.Declared{Block: model.Variables{}, Origin: originMatrixVariables},
		)
	}
	run := jobRun{
		collection:    collection,
		layer:         jobLayer,
		acyclic:       acyclic,
		conditions:    rules.NewConditions(ruleTarget(st.Target)),
		workflowRules: pipe.Workflow != nil && pipe.Workflow.HasRules,
	}
	var diags errs.List
	for i := range st.Jobs {
		if st.Jobs[i].Job == nil {
			continue
		}
		diags.Append(p.resolve(&st.Jobs[i], run, st))
		diags.Append(circularVariables(&st.Jobs[i], run))
	}

	return diags
}

func withEnvironment(c vars.Collection, env vars.Environment) vars.Collection {
	s := vars.NewStore()
	s.SetCollection(c)
	vars.EnvironmentPredefined(env, vars.MomentRules).Put(s)

	return s.Raw()
}

func circularVariables(rj *model.ResolvedJob, run jobRun) errs.List {
	var diags errs.List
	if !rj.Included || rj.Err != nil {
		return diags
	}
	// Seed::Build looks for a cycle in yaml_variables, which rules:variables are not merged into
	env := matrixEnv(rj.Variables, rj.Matrix)
	if run.acyclic(env) {
		return diags
	}
	raw, _ := run.layer(env, model.Variables{}, nil)
	_, cycles := raw.ExpandAll(vars.Options{})
	for _, e := range cycles.Errs {
		diags.Add(errs.New(checkVarExpand, jobPos(rj.Job), rj.Name+": "+e.Msg))
	}

	return diags
}

type jobRun struct {
	collection    ConfigVariables
	layer         func(job, matrix model.Variables, env *model.Environment) (vars.Collection, func() vars.Collection)
	acyclic       func(model.Variables) bool
	conditions    *rules.Conditions
	workflowRules bool
}

func (p jobRulesPhase) resolve(rj *model.ResolvedJob, run jobRun, st *State) errs.List {
	job := rj.Job
	rj.Included = false
	rj.Decision = model.RuleDecision{Index: -1}
	rj.Policy = nil
	rj.EffectiveWhen = ""
	rj.EffectiveAllowFailure = effectiveAllowFailure(job)
	rj.EffectiveStartIn = job.StartIn
	rj.EffectiveInterruptible = job.Interruptible
	rj.Env = model.Variables{}
	rj.Err = nil

	raw, expanded := run.layer(job.Variables, rj.Matrix, job.Environment)
	env := matrixEnv(job.Variables, rj.Matrix)

	if job.Rules != nil {
		p.byRules(rj, env, raw, expanded, run.conditions, st)
	} else {
		p.byPolicy(rj, env, run.collection.get(), raw, run.workflowRules, st)
	}

	var diags errs.List
	if d, failed := pipeRulesError(rj.Name, rj.Rules, jobPos(job), rj.Err, raw.Mask); failed {
		diags.Add(d)
	}

	return diags
}

func pipeRulesError(job string, list []model.Rule, jobAt errs.Position, err error, mask func(string) string) (errs.Error, bool) {
	if err == nil {
		return errs.Error{}, false
	}
	loc := workflowRuleLoc
	if job != "" {
		loc = locate("jobs", job) + ":rules:rule"
	}
	ruleAt := func(i int) errs.Position {
		if i < 0 || i >= len(list) {
			return jobAt
		}

		return writtenAt(list[i].Pos)
	}

	if pe, isPolicy := errors.AsType[*rules.PolicyError](err); isPolicy {
		key := onlyKey
		if pe.Except {
			key = exceptKey
		}
		msg := locate(locate("jobs", job), key) + " variables " + textCannotEvaluate

		return errs.New(checkPipeRules, jobAt, msg).WithHint(mask(pe.Err.Error()) + hintRuleRaises), true
	}
	if ce, isCondition := errors.AsType[*rules.ConditionError](err); isCondition {
		msg := loc + " if " + textCannotEvaluate

		return errs.New(checkPipeRules, ruleAt(ce.Index), msg).WithHint(mask(ce.Err.Error()) + hintRuleRaises), true
	}
	re, isRule := errors.AsType[*rules.RuleError](err)
	cte, isCompareTo := errors.AsType[*rules.CompareToError](err)
	if !isRule || !isCompareTo {
		return errs.Error{}, false
	}
	at := ruleAt(re.Index)
	if cte.Null {
		return errs.New(checkPipeRules, at, loc+":changes compare_to "+textCannotEvaluate).WithHint(hintCompareToNull), true
	}
	msg := loc + ":changes compare_to is not a valid ref"
	if job != "" {
		msg = re.SeedText(job)
	}

	return errs.New(checkPipeRules, at, msg).WithHint(compareToNoCommit(mask(cte.Ref))), true
}

func compareToNoCommit(ref string) string {
	if ref == "" {
		return "compare_to is empty, so it names no commit; GitLab creates no pipeline"
	}

	return "compare_to " + strconv.Quote(ref) + " names no commit, and this clone is complete; GitLab creates no pipeline"
}

func matrixEnv(job, matrix model.Variables) model.Variables {
	if len(matrix.Order) == 0 {
		return job
	}

	out := model.Variables{
		Values: make(map[string]model.Variable, len(job.Order)+len(matrix.Order)),
		Order:  make([]string, 0, len(job.Order)+len(matrix.Order)),
	}
	for _, block := range []model.Variables{job, matrix} {
		for _, name := range block.Order {
			v, ok := block.Values[name]
			if !ok {
				continue
			}
			if _, had := out.Values[name]; !had {
				out.Order = append(out.Order, name)
			}
			out.Values[name] = v
		}
	}

	return out
}

func (p jobRulesPhase) byRules(
	rj *model.ResolvedJob,
	env model.Variables,
	raw vars.Collection,
	expanded func() vars.Collection,
	conditions *rules.Conditions,
	st *State,
) {
	ctx := ruleContext(raw, expanded, st.Target, p.opts.Changes, p.opts.Exists)
	ctx.Conditions = conditions
	d, err := rules.Decide(rj.Rules, ctx)
	st.Warnings.Append(ruleComparisons(raw, d, func(rule int) errs.Position { return writtenAt(rj.Rules[rule].Pos) }, st.Target, st.noted()))
	rj.Decision = d
	rj.EffectiveWhen = model.WhenNever
	rj.Env = env

	switch {
	case err != nil:
		rj.Err = err
	case d.Matched:
		rule := &rj.Rules[d.Index]
		rj.EffectiveWhen = jobWhen(rj.Job)
		if rule.When != nil && *rule.When != "" {
			rj.EffectiveWhen = *rule.When
		}
		rj.Env = ruleEnv(rule.Variables, env)
		applyRuleOverrides(rj, rule)
		rj.Included = rj.EffectiveWhen != model.WhenNever
	}
}

func (p jobRulesPhase) byPolicy(rj *model.ResolvedJob, env model.Variables, facts, raw vars.Collection, workflowRules bool, st *State) {
	ref, _ := facts.Value(varRefName)
	// Presence, not value: GitLab defines CI_COMMIT_TAG only on a tag pipeline
	_, tag := facts.Value(varTag)
	source, _ := facts.Value(varPipelineSource)
	project, _ := facts.Value(varProjectPath)
	kube, _ := facts.Value(varKubernetesActive)

	ctx := rules.PolicyContext{
		Ref:         ref,
		Tag:         tag,
		Source:      source,
		ProjectPath: project,
		Env:         collectionEnv{c: raw},
		Target:      ruleTarget(st.Target),
		Changes:     p.opts.Changes,
		// GitLab defines CI_KUBERNETES_ACTIVE only for an active deployment platform
		KubernetesActive: kube != "",
		DefaultOnly:      rj.Only == nil && !rj.HasRules && !workflowRules,
		Masked:           maskedIn(raw),
		MaskText:         raw.Mask,
	}

	d, err := rules.DecidePolicy(rj.Only, rj.Except, ctx)
	st.Warnings.Append(policyComparisons(raw, rj.Only, d.Only, err, jobPos(rj.Job), st.Target, st.noted()))
	st.Warnings.Append(policyComparisons(raw, rj.Except, d.Except, err, jobPos(rj.Job), st.Target, st.noted()))
	rj.Policy = &d
	rj.Env = env
	if err != nil {
		rj.Err = err
		rj.EffectiveWhen = model.WhenNever

		return
	}
	rj.EffectiveWhen = jobWhen(rj.Job)
	rj.Included = d.Included && rj.EffectiveWhen != model.WhenNever
}

func jobWhen(job *model.Job) model.When {
	if job.When == "" {
		return model.WhenOnSuccess
	}

	return job.When
}

func effectiveAllowFailure(job *model.Job) model.AllowFailure {
	if job.AllowFailure != nil {
		return *job.AllowFailure
	}

	return model.AllowFailure{Allowed: job.When == model.WhenManual}
}

func applyRuleOverrides(rj *model.ResolvedJob, rule *model.Rule) {
	if rule.AllowFailure != nil {
		rj.EffectiveAllowFailure = model.AllowFailure{Allowed: rule.AllowFailure.Allowed}
	}
	if rule.StartIn != nil {
		rj.EffectiveStartIn = *rule.StartIn
	}
	if rule.Interruptible != nil {
		rj.EffectiveInterruptible = rule.Interruptible
	}
	rj.EffectiveNeeds = ruleNeeds(rule.Needs, rj.EffectiveNeeds)
}

func ruleNeeds(rule, job []model.Need) []model.Need {
	if !slices.ContainsFunc(rule, isJobNeed) {
		return job
	}

	out := make([]model.Need, 0, len(job)+len(rule))
	for _, n := range job {
		if !isJobNeed(n) {
			out = append(out, n)
		}
	}
	for _, n := range rule {
		if isJobNeed(n) {
			out = append(out, n)
		}
	}

	return out
}

func isJobNeed(n model.Need) bool {
	return n.Project == "" && n.Pipeline == ""
}

func ruleEnv(rule, job model.Variables) model.Variables {
	if len(rule.Order) == 0 {
		return job
	}

	out := model.Variables{
		Values: make(map[string]model.Variable, len(rule.Order)+len(job.Order)),
		Order:  make([]string, 0, len(rule.Order)+len(job.Order)),
	}
	for _, block := range []model.Variables{rule, job} {
		for _, name := range block.Order {
			v, ok := block.Values[name]
			if !ok {
				continue
			}
			if _, had := out.Values[name]; had {
				continue
			}
			out.Values[name] = v
			out.Order = append(out.Order, name)
		}
	}

	return out
}
