package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/transfer"
	"github.com/kirg0/glci/internal/vars"
)

const (
	defaultJobTimeout       = time.Hour
	workspacePrepareTimeout = 5 * time.Minute
	imagePullTimeout        = 10 * time.Minute
	containerRemoveTimeout  = time.Minute
	workspaceReclaimTimeout = 5 * time.Minute
)

type jobRunContext struct {
	repo       string
	buildsRoot string
	pipeline   int
	revision   string
	mode       exec.WorkspaceMode
	source     exec.WorkspaceSource
	endpoint   string
	pullPolicy []string
	offline    bool
	keep       bool
	privileged bool
	output     io.Writer
	tables     jobTables
	ids        map[*model.ResolvedJob]int
	logs       *jobLogs
	warn       func(string)
	events     *events.Emitter
	git        gitctx.Runner
	now        func() time.Time
	jobs       []model.ResolvedJob
	graph      *graph.Graph
	dotenv     transfer.DotenvLimits
	junit      *junitReports
	kept       *keptLog

	mask func(text string) string

	cacheLockTimeout time.Duration
	noCache          bool
	noArtifacts      bool
}

func (rc jobRunContext) clock() time.Time {
	if rc.now == nil {
		return time.Now()
	}

	return rc.now()
}

func (rc jobRunContext) hide(text string) string {
	if rc.mask == nil {
		return text
	}

	return rc.mask(text)
}

type maskedError struct {
	err  error
	text string
}

func (e maskedError) Error() string { return e.text }

func (e maskedError) Unwrap() error { return e.err }

func (rc jobRunContext) hideIn(err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	if hidden := rc.hide(text); hidden != text {
		return maskedError{err: err, text: hidden}
	}

	return err
}

func (rc jobRunContext) warnJob(job string, msgs ...string) {
	for _, m := range msgs {
		rc.warn(fmt.Sprintf("job %q: %s", job, rc.hide(m)))
	}
}

func (rc jobRunContext) warnJobErrs(job string, list []error) {
	for _, err := range list {
		rc.warnJob(job, err.Error())
	}
}

func newJobRunContext(ctx context.Context, res CheckResult, opts LintOptions, flags CheckFlags, rf RunFlags, jobs []model.ResolvedJob, warn func(string), em *events.Emitter) (jobRunContext, error) {
	if res.variables == nil || res.env == nil {
		return jobRunContext{}, errors.New("the checks never ran, so there is no runtime to run the jobs on")
	}
	facts := res.variables.facts()
	firstID := 1
	if rf.PipelineID > 0 {
		facts.PipelineFlag = rf.PipelineID
	} else {
		counter, err := config.StateFile{Paths: CachePathsFor(res.root, opts.Environ)}.NextPipeline(ctx, len(jobs))
		if err != nil {
			return jobRunContext{}, fmt.Errorf("cannot take CI_PIPELINE_ID from the counter of state.json: %w", err)
		}
		facts.PipelineID, facts.PipelineIID = int(counter.ID), int(counter.IID)
		firstID = int(counter.FirstJob)
	}
	facts.Now = time.Now()
	predef, _ := vars.Synthesize(facts, vars.MomentJob)
	pipeline, err := pipelineID(predef)
	if err != nil {
		return jobRunContext{}, err
	}
	if !flags.NoArtifacts {
		if err := clearPipelineArtifacts(res.root, pipeline); err != nil {
			return jobRunContext{}, err
		}
	}
	endpoint, err := res.env.RuntimeEndpoint(ctx)
	if err != nil {
		return jobRunContext{}, err
	}
	pull, err := exec.PullPolicies(string(PullPolicyFor(res.loaded.Config.Runtime, flags)))
	if err != nil {
		return jobRunContext{}, err
	}
	output := io.Discard
	if rf.Output != nil {
		output = &syncWriter{w: rf.Output}
	}
	ids := make(map[*model.ResolvedJob]int, len(jobs))
	numbers := make(map[*model.ResolvedJob]int, len(jobs))
	for i := range jobs {
		ids[&jobs[i]] = firstID + i
		numbers[&jobs[i]] = i + 1
	}

	return jobRunContext{
		repo:       res.root,
		buildsRoot: filepath.Join(res.root, config.DefaultDir, config.BuildsDirName),
		pipeline:   pipeline,
		revision:   runRevision(predef, facts),
		mode:       workspaceMode(rf.Workspace),
		source:     workspaceSource(rf.WorkspaceSource),
		endpoint:   endpoint,
		pullPolicy: pull,
		offline:    opts.Offline,
		keep:       rf.KeepContainers,
		privileged: rf.Privileged,
		output:     output,
		tables:     newJobTables(res, opts, facts),
		ids:        ids,
		logs:       newJobLogs(res.root, pipeline, jobs, numbers),
		warn:       warn,
		events:     em,
		git:        gitctx.CLI{},
		now:        time.Now,
		jobs:       jobs,
		dotenv:     dotenvLimits(res.loaded.Config.GitLab.Limits),

		noCache:     flags.NoCache,
		noArtifacts: flags.NoArtifacts,
	}, nil
}

func (rc jobRunContext) indexOf(rj *model.ResolvedJob) int {
	for i := range rc.jobs {
		if &rc.jobs[i] == rj {
			return i
		}
	}

	return -1
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.w.Write(p)
}

func pipelineID(predef vars.Result) (int, error) {
	p, _ := predef.Lookup("CI_PIPELINE_ID")
	n, err := strconv.Atoi(p.Value)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("CI_PIPELINE_ID %q is not a positive number", p.Value)
	}

	return n, nil
}

// One SHA for the whole run: a commit landing mid-run must not split the jobs between two revisions
func runRevision(predef vars.Result, facts vars.Facts) string {
	if p, ok := predef.Lookup("CI_COMMIT_SHA"); ok && fullSHA(p.Value) {
		return p.Value
	}
	if facts.Git.HeadSHA.OK() && fullSHA(facts.Git.HeadSHA.Text) {
		return facts.Git.HeadSHA.Text
	}

	return ""
}

func fullSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}

	return true
}

func workspaceMode(m exec.WorkspaceMode) exec.WorkspaceMode {
	if m == "" {
		return exec.WorkspaceIsolated
	}

	return m
}

func workspaceSource(s exec.WorkspaceSource) exec.WorkspaceSource {
	if s == "" {
		return exec.SourceWorktree
	}

	return s
}

func ParseWorkspaceMode(s string) (exec.WorkspaceMode, error) {
	return exec.ParseWorkspaceMode(s)
}

func ParseWorkspaceSource(s string) (exec.WorkspaceSource, error) {
	return exec.ParseWorkspaceSource(s)
}

type jobTables struct {
	facts       vars.Facts
	host        []vars.Var
	saved       []vars.Var
	secrets     []vars.Var
	hidden      []vars.Var
	declared    map[string]bool
	fileSecrets map[string]bool
	profile     ProfileInput
	files       []vars.Var
	cli         []vars.Var
	dotenv      []vars.Var
}

// SPEC §24.5: a decrypted secret reaches a job only when config.yml declares it
func newJobTables(res CheckResult, opts LintOptions, facts vars.Facts) jobTables {
	predef, _ := vars.ConfigPredefined(facts)
	hides := protectedIn(res.loaded.Config).hiding(predef)
	t := jobTables{
		facts:       facts,
		saved:       shown(res.saved, hides),
		hidden:      hiddenSecrets(slices.Concat(res.stored, opts.Vars), hides),
		declared:    map[string]bool{},
		fileSecrets: map[string]bool{},
		profile:     opts.ProfileInput,
		files:       res.variables.files,
		cli:         shown(opts.Vars, hides),
	}
	if opts.HostEnv {
		t.host = vars.HostEnv(opts.Environ)
	}
	for _, s := range res.loaded.Config.Secrets {
		t.declared[s.Name] = true
		if s.Type == config.SecretTypeFile {
			t.fileSecrets[s.Name] = true
		}
	}
	for _, v := range shown(res.stored, hides) {
		if t.declared[v.Name] {
			t.secrets = append(t.secrets, v)
		}
	}

	return t
}

type jobVariables struct {
	values     vars.Collection
	env        []string
	serviceEnv []string
	fileVars   []exec.FileVar
	masked     []string
	raw        vars.Collection
}

func (t jobTables) of(rj *model.ResolvedJob, id int, started time.Time) (jobVariables, errs.List) {
	environment, inName := t.environment(rj)
	facts := t.jobFacts(rj, environment)
	facts.Job.ID, facts.Job.StartedAt = id, started
	store, predef := t.store(rj, facts, vars.MomentJob)
	layJobSecrets(store, rj)
	store.MaskOnly(inName...)
	raw := store.Raw()
	expanded, list := raw.RunnerVariables()
	defs, replaced, warnings := vars.LayRunner(expanded, predef, exec.TempProjectDir)
	list.Append(warnings)
	dir := jobValue(vars.NewCollection(vars.RunnerPass(defs, nil)), "CI_PROJECT_DIR")
	fromServer := slices.Concat(replaced, defs)
	passed := vars.RunnerPass(fromServer, func(name string) string { return exec.FileVarRef(dir, name) })
	masked := vars.SecretValues(slices.Concat(passed, fromServer))
	passed = passed[len(replaced):]
	refs := make([]vars.Var, 0, len(passed))
	for _, v := range passed {
		if v.File {
			v.Value = exec.FileVarRef(dir, v.Name)
		}
		refs = append(refs, v)
	}
	out := jobVariables{values: vars.NewCollection(refs), masked: masked, raw: raw}
	for _, v := range passed {
		if v.File {
			out.fileVars = append(out.fileVars, exec.FileVar{Name: v.Name, Value: v.Value})

			continue
		}
		out.env = append(out.env, v.Name+"="+v.Value)
		if serviceVisible(v) {
			out.serviceEnv = append(out.serviceEnv, v.Name+"="+v.Value)
		}
	}

	return out, list
}

// Not a part of store: expandName reads that one for the server, which knows nothing of secrets:
func layJobSecrets(store *vars.Store, rj *model.ResolvedJob) {
	if rj.Job == nil {
		return
	}
	for name, s := range rj.Secrets {
		v, ok := store.Lookup(name)
		if !ok || v.Level > vars.LevelSaved {
			continue
		}
		v.File, v.Masked, v.Raw = s.File == nil || *s.File, true, true
		store.Set(v)
	}
}

func (t jobTables) undeclaredSecrets(rj *model.ResolvedJob, given vars.Collection) []string {
	var warnings []string
	for _, name := range slices.Sorted(maps.Keys(rj.Secrets)) {
		if _, ok := given.Lookup(name); !ok && !t.declared[name] {
			warnings = append(warnings, fmt.Sprintf("secret %s gets no value: config.yml declares no secret %s", name, name))
		}
	}

	return warnings
}

// A service gets only what GitLab Runner marks public or internal: YAML and predefined variables, never a credential
func serviceVisible(v vars.Var) bool {
	switch v.Level {
	case vars.LevelJob, vars.LevelGlobal, vars.LevelRule:
		return true
	case vars.LevelPredefined:
		return !nonPublicPredefined(v.Name)
	default:
		return false
	}
}

func nonPublicPredefined(name string) bool {
	switch name {
	case "CI_JOB_TOKEN",
		"CI_REGISTRY_PASSWORD",
		"CI_REPOSITORY_URL",
		"CI_DEPLOY_PASSWORD",
		"CI_DEPENDENCY_PROXY_PASSWORD",
		"KUBECONFIG":
		return true
	default:
		return false
	}
}

// GitLab saves the environment of a job before it expands resource_group, and only these three come from the saved one
func (t jobTables) resourceGroup(rj *model.ResolvedJob) string {
	if rj.Job == nil || rj.ResourceGroup == "" {
		return ""
	}
	environment, _ := t.environment(rj)
	saved, _ := vars.Synthesize(t.jobFacts(rj, environment), vars.MomentJob)
	var over []vars.Var
	for _, name := range []string{"CI_ENVIRONMENT_NAME", "CI_ENVIRONMENT_SLUG", "CI_ENVIRONMENT_ID"} {
		if p, _ := saved.Lookup(name); p.Defined {
			over = append(over, vars.Var{Name: name, Value: p.Value, Raw: true, Level: vars.LevelCLI, Source: p.Source})
		}
	}

	group, _ := t.expandName(rj, rj.ResourceGroup, over)

	return group
}

// The server expands both names while it creates the pipeline, before the job has an id or a runner
func (t jobTables) expandName(rj *model.ResolvedJob, name string, over []vars.Var) (string, []vars.Var) {
	store, _ := t.store(rj, t.jobFacts(rj, vars.Environment{}), vars.MomentRules)
	for _, v := range over {
		store.Set(v)
	}
	c, _ := store.Expanded(vars.Options{})
	expanded, _, _ := c.Expand(name, vars.SideGitLab, vars.Options{})

	return expanded, c.SecretsWithin(expanded)
}

func (t jobTables) jobFacts(rj *model.ResolvedJob, env vars.Environment) vars.Facts {
	f := t.facts
	f.Job = &vars.Job{
		Name:        rj.Name,
		Stage:       rj.Stage,
		NodeTotal:   rj.Total,
		Manual:      rj.EffectiveWhen == model.WhenManual || rj.EffectiveWhen == model.WhenDelayed,
		Environment: env,
	}
	if rj.Total > 0 {
		f.Job.NodeIndex = rj.Instance
	}
	if rj.Image != nil {
		f.Job.Image = rj.Image.Name
	}
	if timeout, stated := jobTimeout(rj); stated {
		f.Job.Timeout = timeout
	}

	return f
}

func (t jobTables) store(rj *model.ResolvedJob, facts vars.Facts, moment vars.Moment) (*vars.Store, vars.Result) {
	predef, _ := vars.Synthesize(facts, moment)

	store := vars.NewStore()
	store.MaskOnly(t.hidden...)
	predef.Put(store)
	for _, v := range t.host {
		store.Set(v)
	}
	store.SetDeclared(vars.LevelJob, rj.Env, rj.Name)
	for _, v := range t.saved {
		store.Set(v)
	}
	for _, v := range t.secrets {
		v.File = t.fileSecrets[v.Name]
		store.Set(v)
	}
	for _, v := range t.dotenv {
		store.Set(v)
	}
	t.profile.setOn(store)
	for _, v := range t.files {
		store.Set(v)
	}
	for _, v := range t.cli {
		if fromFormSecret(v) {
			v.File = t.fileSecrets[v.Name]
		}
		store.Set(v)
	}

	return store, predef
}

func (t jobTables) environment(rj *model.ResolvedJob) (vars.Environment, []vars.Var) {
	e := rj.Environment
	if e == nil || e.Name == "" {
		return vars.Environment{}, nil
	}
	name, secrets := t.expandName(rj, e.Name, nil)

	return vars.Environment{Name: name, URL: e.URL, Tier: e.DeploymentTier, Action: e.Action}, secrets
}

func jobTimeout(rj *model.ResolvedJob) (timeout time.Duration, stated bool) {
	if rj.Timeout > 0 {
		return rj.Timeout, true
	}

	return defaultJobTimeout, false
}

func jobValue(c vars.Collection, name string) string {
	v, _ := c.Value(name)

	return v
}

func runnerExpand(c vars.Collection, text string) string {
	out, _, _ := c.Expand(text, vars.SideRunner, vars.Options{})

	return out
}

type jobContainerSpec struct {
	Image      string
	Entrypoint []string
	User       string
	Platform   string
	PullPolicy []string
	Env        []string
	FileVars   []exec.FileVar
	ProjectDir string
	Services   []jobServiceSpec
}

type jobServiceSpec struct {
	Name       string
	Image      string
	Entrypoint []string
	Command    []string
	User       string
	Platform   string
	PullPolicy []string
	Env        []string
	Aliases    []string
}

type jobPlan struct {
	workspace exec.Workspace
	container jobContainerSpec
	stages    exec.Stages
	timeout   time.Duration
	masked    []string
	maskAll   bool
	warnings  []string
	artifacts *model.Artifacts
	caches    jobCaches
}

func (rc jobRunContext) plan(rj *model.ResolvedJob, started time.Time) (jobPlan, error) {
	var p jobPlan

	dotenv, err := rc.dotenvOf(rj)
	if err != nil {
		return p, err
	}
	if line, err := dotenvExportFailure(dotenv); err != nil {
		p.warnings = append(p.warnings, line)

		return p, err
	}
	tables := rc.tables
	tables.dotenv = dotenv
	v, found := tables.of(rj, rc.ids[rj], started)
	for _, e := range found.Errs {
		p.warnings = append(p.warnings, e.Msg)
	}
	p.warnings = append(p.warnings, tables.undeclaredSecrets(rj, v.values)...)
	p.masked = v.masked
	p.maskAll = jobValue(v.values, "FF_MASK_ALL_DEFAULT_TOKENS") == "true"

	ws, warnings, err := rc.workspace(rj.Name, v.values)
	p.warnings = append(p.warnings, warnings...)
	if err != nil {
		return p, err
	}
	p.workspace = ws

	if p.container, err = containerSpec(rj.Image, v); err != nil {
		return p, err
	}
	if p.container.Services, err = serviceSpecs(rj.Services, v); err != nil {
		return p, err
	}
	if !rc.privileged {
		if err := unprivilegedDind(p.container.Services); err != nil {
			return p, err
		}
	}
	if !rc.noArtifacts {
		p.artifacts = jobArtifacts(rj.Artifacts, v.values, p.container.ProjectDir)
	}
	if !rc.noCache {
		var cacheWarnings []string
		p.caches, cacheWarnings = planCaches(rj.Cache, v.values, p.container.ProjectDir)
		p.warnings = append(p.warnings, cacheWarnings...)
	}

	p.timeout, _ = jobTimeout(rj)
	after, err := exec.AfterScriptTimeout(jobValue(v.values, "RUNNER_AFTER_SCRIPT_TIMEOUT"), p.timeout)
	if err != nil {
		p.warnings = append(p.warnings, err.Error())
	}
	p.stages = exec.Stages{
		Script:            slices.Concat(rj.BeforeScript, rj.Script),
		AfterScript:       rj.AfterScript,
		AfterTimeout:      after,
		IgnoreAfterErrors: exec.AfterScriptIgnoreErrors(jobValue(v.values, "AFTER_SCRIPT_IGNORE_ERRORS")),
	}

	return p, nil
}

// ADR-0304 D5: GIT_SUBMODULE_STRATEGY is read only where a checkout happens
func (rc jobRunContext) workspace(job string, c vars.Collection) (exec.Workspace, []string, error) {
	w := exec.Workspace{
		Repo:       rc.repo,
		BuildsRoot: rc.buildsRoot,
		Pipeline:   rc.pipeline,
		Job:        job,
		Revision:   rc.revision,
		Mode:       rc.mode,
		Source:     rc.source,
		Offline:    rc.offline,
	}
	if rc.mode == exec.WorkspaceShared {
		return w, nil, nil
	}

	var warnings []string
	strategy, err := exec.ParseGitStrategy(jobValue(c, "GIT_STRATEGY"))
	if err != nil {
		warnings = append(warnings, err.Error())
	}
	w.Strategy = strategy
	w.Depth = exec.ParseGitDepth(jobValue(c, "GIT_DEPTH"))
	if strategy == exec.GitClone || strategy == exec.GitFetch {
		w.CleanFlags = exec.ParseCleanFlags(jobValue(c, "GIT_CLEAN_FLAGS"))
		if w.Submodules, err = exec.ParseSubmoduleStrategy(jobValue(c, "GIT_SUBMODULE_STRATEGY")); err != nil {
			return exec.Workspace{}, warnings, err
		}
	}

	return w, warnings, nil
}

func containerSpec(img *model.Image, v jobVariables) (jobContainerSpec, error) {
	if img == nil {
		return jobContainerSpec{}, errors.New("the job has no image")
	}
	spec := jobContainerSpec{
		Image:      runnerExpand(v.values, img.Name),
		Entrypoint: img.Entrypoint,
		PullPolicy: img.PullPolicy,
		Env:        v.env,
		FileVars:   v.fileVars,
		ProjectDir: jobValue(v.values, "CI_PROJECT_DIR"),
	}
	if spec.Image == "" {
		return jobContainerSpec{}, fmt.Errorf("image %q is empty after expanding variables", img.Name)
	}
	if d := img.Docker; d != nil {
		spec.User = runnerExpand(v.values, d.User)
		spec.Platform = runnerExpand(v.values, d.Platform)
	}
	if spec.ProjectDir == "" {
		return jobContainerSpec{}, errors.New("CI_PROJECT_DIR is undefined: the git remote origin names no project, pass --var CI_PROJECT_DIR=<path>")
	}

	return spec, nil
}

func serviceSpecs(services []model.Service, v jobVariables) ([]jobServiceSpec, error) {
	if len(services) == 0 {
		return nil, nil
	}
	out := make([]jobServiceSpec, 0, len(services))
	for _, s := range services {
		image := runnerExpand(v.values, s.Name)
		if image == "" {
			return nil, fmt.Errorf("service %q is empty after expanding variables", s.Name)
		}
		explicit := make([]string, 0, len(s.Aliases))
		for _, a := range s.Aliases {
			explicit = append(explicit, runnerExpand(v.values, a))
		}
		spec := jobServiceSpec{
			Name:       s.Name,
			Image:      image,
			PullPolicy: s.PullPolicy,
			Env:        serviceEnv(s.Variables, v),
			Aliases:    exec.ServiceAliases(image, strings.Join(explicit, " ")),
		}
		if len(s.Entrypoint) > 0 {
			spec.Entrypoint = s.Entrypoint
		}
		if len(s.Command) > 0 {
			spec.Command = s.Command
		}
		if d := s.Docker; d != nil {
			spec.User = runnerExpand(v.values, d.User)
			spec.Platform = runnerExpand(v.values, d.Platform)
		}
		out = append(out, spec)
	}

	return out, nil
}

// The runner starts docker:dind unprivileged without a word and the job times out on it; run refuses up front, SPEC §14.4
func unprivilegedDind(services []jobServiceSpec) error {
	for _, s := range services {
		if exec.IsDindImage(s.Image) {
			return fmt.Errorf("service %q: docker-in-docker needs privileged mode; pass --privileged", s.Name)
		}
	}

	return nil
}

// GitLab Runner's Build.GetServiceVariables: a service variable expands against the job's variables and the service's own raw values, the service's winning
func serviceEnv(declared model.Variables, v jobVariables) []string {
	if len(declared.Order) == 0 {
		return v.serviceEnv
	}
	own := make([]vars.Var, 0, len(declared.Order))
	for _, name := range declared.Order {
		d := declared.Values[name]
		own = append(own, vars.Var{Name: name, Value: d.Value, Raw: d.Expand != nil && !*d.Expand, Level: vars.LevelJob})
	}
	source := vars.NewCollection(slices.Concat(v.values.Vars(), own))

	env := make([]string, 0, len(v.serviceEnv)+len(own))
	for _, e := range v.serviceEnv {
		name, _, _ := strings.Cut(e, "=")
		if _, shadowed := declared.Values[name]; !shadowed {
			env = append(env, e)
		}
	}
	for _, o := range own {
		value := o.Value
		if !o.Raw {
			value = runnerExpand(source, value)
		}
		env = append(env, o.Name+"="+value)
	}

	return env
}

// The job's own deadline is the job's failure, as a timed-out job is in GitLab; the run's cancellation is not
func jobVerdict(run, job context.Context, timeout time.Duration, o exec.Outcome, err error) error {
	if err != nil {
		if run.Err() != nil {
			return err
		}
		if errors.Is(job.Err(), context.DeadlineExceeded) {
			return &exec.JobFailure{Reason: exec.JobExecutionTimeout, Cause: fmt.Errorf("timed out after %s: %w", timeout, err)}
		}

		return exec.RunnerSystem(err)
	}
	if !o.Failed {
		return nil
	}
	if o.ScriptCode != 0 {
		return &exec.JobFailure{Reason: exec.ScriptFailure, ExitCode: o.ScriptCode}
	}

	if o.AfterTimedOut {
		return &exec.JobFailure{Reason: exec.ScriptFailure, Cause: errors.New("after_script timed out")}
	}

	return &exec.JobFailure{Reason: exec.ScriptFailure, ExitCode: o.AfterCode, Cause: fmt.Errorf("after_script failed with exit code %d", o.AfterCode)}
}

func sharedIsolation(jobs []model.ResolvedJob, indexes []int, noCache, noArtifacts bool) []exec.JobIsolation {
	out := make([]exec.JobIsolation, 0, len(indexes))
	for _, i := range indexes {
		j := jobs[i]
		if j.Job == nil {
			continue
		}
		iso := exec.JobIsolation{
			Job:           j.Name,
			ArtifactPaths: !noArtifacts && j.Artifacts != nil && len(j.Artifacts.Paths) > 0,
			Dependencies:  !noArtifacts && j.Dependencies != nil,
		}
		for _, c := range j.Cache {
			if !noCache && c.Policy != "" {
				iso.CachePolicy = true
			}
		}
		out = append(out, iso)
	}

	return out
}

type jobSession interface {
	exec.Session
	Warnings() []error
	Name() string
	ClaimWorkspace(ctx context.Context) error
	ReclaimWorkspace(ctx context.Context) error
}

func containerProject(root string) string {
	sum := sha256.Sum256([]byte(fsguard.RealRoot(root)))

	return hex.EncodeToString(sum[:4])
}

type jobContainerRun struct {
	Project            string
	Pipeline           string
	Job                string
	Spec               jobContainerSpec
	Workspace          string
	Offline            bool
	Keep               bool
	ServicesPrivileged bool
	Stdout             io.Writer
	Stderr             io.Writer
}

type jobRuntime interface {
	CreateJob(ctx context.Context, c jobContainerRun) (jobSession, error)
	Close() error
}

type openJobRuntime func(endpoint string, pullPolicy []string) (jobRuntime, error)

// A failed job keeps its verdict: a cleanup error beside it is a warning, beside a clean job it is the environment's
func (rc jobRunContext) cleanup(job string, err, cleanupErr error) error {
	if cleanupErr == nil {
		return err
	}
	if _, failed := errors.AsType[*exec.JobFailure](err); failed {
		rc.warnJob(job, cleanupErr.Error())

		return err
	}

	return errors.Join(err, cleanupErr)
}

func runJob(ctx context.Context, rc jobRunContext, rj *model.ResolvedJob, open openJobRuntime) (err error) {
	defer func() { err = rc.hideIn(err) }()
	var started time.Time
	defer func() {
		if !started.IsZero() {
			rc.jobFinished(ctx, rj, started, err)
		}
	}()
	rc.junit.forget(rj)
	if err := rc.forgetArtifacts(rj); err != nil {
		return systemFailure(ctx, err)
	}

	rt, err := open(rc.endpoint, rc.pullPolicy)
	if err != nil {
		return systemFailure(ctx, err)
	}
	defer func() { err = rc.cleanup(rj.Name, err, rt.Close()) }()

	p, err := rc.plan(rj, time.Now())
	started = time.Now()
	rc.mask = secrets.NewTextMasker(p.masked, p.maskAll)
	rc.events.Emit(events.TypeJobStarted, events.JobStarted{Name: rj.Name, Instance: rj.Instance, Image: rc.hide(p.container.Image)})
	rc.warnJob(rj.Name, p.warnings...)
	if err != nil {
		return err
	}

	p.workspace.SetAside = func(to string, cause error) {
		rc.warnJob(rj.Name, fmt.Sprintf("could not remove the old workspace: %v; moved it aside to %s", cause, to))
	}
	prepareCtx, cancelPrepare := context.WithTimeout(ctx, workspacePrepareTimeout)
	dir, err := p.workspace.Prepare(prepareCtx)
	cancelPrepare()
	if err != nil {
		return systemFailure(ctx, err)
	}
	if p.workspace.LFSPointersLeft(ctx, dir) {
		rc.warnJob(rj.Name, "--offline skips the git lfs smudge filter: files tracked by git lfs stay pointer files in the workspace")
	}
	caches := rc.cacheEntries(ctx, rj.Name, p.caches, dir)
	if rc.mode != exec.WorkspaceShared {
		if err := rc.restoreArtifacts(rj, dir); err != nil {
			if _, failed := errors.AsType[*exec.JobFailure](err); failed {
				return err
			}

			return systemFailure(ctx, err)
		}
	}

	out := rc.jobOutput(rj, p.masked, p.maskAll)
	defer func() { err = rc.cleanup(rj.Name, err, out.Close()) }()
	if rc.mode != exec.WorkspaceShared {
		rc.restoreCache(rj.Name, caches, dir, out)
	}

	if rc.keep {
		rc.kept.reset(rj.Name)
	}
	createCtx, cancelCreate := context.WithTimeout(ctx, imagePullTimeout)
	s, err := rt.CreateJob(createCtx, jobContainerRun{
		Project:            containerProject(rc.repo),
		Pipeline:           strconv.Itoa(rc.pipeline),
		Job:                rj.Name,
		Spec:               p.container,
		Workspace:          dir,
		Offline:            rc.offline,
		Keep:               rc.keep,
		ServicesPrivileged: rc.privileged,
		Stdout:             out,
		Stderr:             out,
	})
	cancelCreate()
	if err != nil {
		return systemFailure(ctx, err)
	}
	defer func() {
		removeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), containerRemoveTimeout)
		defer cancel()
		closeErr := s.Close(removeCtx)
		if closeErr == nil && rc.keep {
			rc.kept.put(rj.Name, keptNotices(s, len(p.container.FileVars) > 0))
		}
		err = rc.cleanup(rj.Name, err, closeErr)
	}()
	rc.warnJobErrs(rj.Name, s.Warnings())
	if rc.mode != exec.WorkspaceShared {
		claimCtx, cancelClaim := context.WithTimeout(context.WithoutCancel(ctx), workspaceReclaimTimeout)
		if err := s.ClaimWorkspace(claimCtx); err != nil {
			rc.warnJob(rj.Name, "could not hand workspace files to the job: "+err.Error())
		}
		cancelClaim()
	}

	jobCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	o, runErr := exec.RunStages(jobCtx, s, p.stages)
	rc.warnJobErrs(rj.Name, o.Warnings)
	reclaimCtx, cancelReclaim := context.WithTimeout(context.WithoutCancel(ctx), workspaceReclaimTimeout)
	if err := s.ReclaimWorkspace(reclaimCtx); err != nil {
		rc.warnJob(rj.Name, "could not return workspace files to their owner: "+err.Error())
	}
	cancelReclaim()
	verdict := jobVerdict(ctx, jobCtx, p.timeout, o, runErr)
	if jobCtx.Err() == nil {
		rc.saveCache(ctx, rj.Name, caches, dir, verdict == nil, out)
	}

	// A timed-out or canceled job uploads nothing in GitLab Runner, whatever artifacts:when says
	if p.artifacts == nil || jobCtx.Err() != nil {
		return verdict
	}
	if transfer.ArtifactsDue(p.artifacts.When, verdict == nil) {
		if err := rc.saveArtifacts(ctx, rj, p.artifacts, dir); err != nil {
			return rc.cleanup(rj.Name, verdict, systemFailure(ctx, err))
		}
	}

	verdict = rc.saveJUnit(ctx, rj, p.artifacts, dir, verdict)

	return rc.saveDotenv(ctx, rj, p.artifacts, dir, verdict)
}

func (rc jobRunContext) jobFinished(ctx context.Context, rj *model.ResolvedJob, started time.Time, err error) {
	status := events.JobSuccess
	switch {
	case err == nil:
	case ctx.Err() != nil:
		status = events.JobCanceled
	default:
		status = events.JobFailed
	}
	f, _ := exec.FailureOf(err)
	rc.events.Emit(events.TypeJobFinished, events.JobFinished{
		Name:       rj.Name,
		Status:     status,
		ExitCode:   f.ExitCode,
		DurationMS: time.Since(started).Milliseconds(),
		Log:        rc.logs.path(rj),
	})
}

type serviceSession interface {
	ServiceNames() []string
	NetworkName() string
}

type keptLog struct {
	mu    sync.Mutex
	byJob map[string][]string
}

func newKeptLog() *keptLog {
	return &keptLog{byJob: map[string][]string{}}
}

func (k *keptLog) reset(job string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.byJob, job)
}

func (k *keptLog) put(job string, notices []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.byJob[job] = notices
}

func (k *keptLog) take(job string) []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	notices := k.byJob[job]
	delete(k.byJob, job)

	return notices
}

func keptNotifier(kept *keptLog, job func(node int) string, warn func(string)) func(node int) {
	return func(node int) {
		name := job(node)
		for _, m := range kept.take(name) {
			warn(fmt.Sprintf("job %q: %s", name, m))
		}
	}
}

func keptNotices(s jobSession, fileVars bool) []string {
	msg := fmt.Sprintf("container %q kept", s.Name())
	if fileVars {
		msg += ", file variables remain in it"
	}
	out := []string{msg}
	ss, ok := s.(serviceSession)
	if !ok {
		return out
	}
	for _, name := range ss.ServiceNames() {
		out = append(out, fmt.Sprintf("service container %q kept", name))
	}
	if n := ss.NetworkName(); n != "" {
		out = append(out, fmt.Sprintf("network %q kept", n))
	}

	return out
}

// A canceled run interrupted the runtime: the runtime did not fail
func systemFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}

	return exec.RunnerSystem(err)
}

// Built at the first job that starts: a run that starts none must not count a pipeline or need a runtime
func lazyJobRunner(build func(ctx context.Context) (JobRunner, error)) JobRunner {
	var (
		once   sync.Once
		runner JobRunner
		err    error
	)

	return func(ctx context.Context, rj *model.ResolvedJob) error {
		once.Do(func() { runner, err = build(ctx) })
		if err != nil {
			return err
		}

		return runner(ctx, rj)
	}
}
