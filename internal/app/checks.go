package app

import (
	"context"
	"net"
	"slices"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

func NewCheckRegistry() (*check.Registry, error) {
	b := check.NewRegistry()
	if err := RegisterEnvChecks(b); err != nil {
		return nil, err
	}
	if err := RegisterConfigChecks(b); err != nil {
		return nil, err
	}
	if err := RegisterComponentChecks(b); err != nil {
		return nil, err
	}
	if err := RegisterConnectionChecks(b); err != nil {
		return nil, err
	}
	if err := RegisterSecretChecks(b); err != nil {
		return nil, err
	}
	if err := RegisterVarChecks(b); err != nil {
		return nil, err
	}
	if err := RegisterJobChecks(b); err != nil {
		return nil, err
	}
	if err := RegisterSetChecks(b); err != nil {
		return nil, err
	}

	return b.Build()
}

func RegisterEnvChecks(b *check.Builder) error {
	for _, c := range check.EnvChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func RegisterConfigChecks(b *check.Builder) error {
	for _, c := range check.ConfigChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func RegisterComponentChecks(b *check.Builder) error {
	for _, c := range check.ComponentChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func RegisterConnectionChecks(b *check.Builder) error {
	for _, c := range check.ConnectionChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func RegisterSecretChecks(b *check.Builder) error {
	for _, c := range check.SecretChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func RegisterVarChecks(b *check.Builder) error {
	for _, c := range check.VarChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func RegisterJobChecks(b *check.Builder) error {
	for _, c := range check.JobChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func RegisterSetChecks(b *check.Builder) error {
	for _, c := range check.SetChecks() {
		if err := b.Register(c); err != nil {
			return err
		}
	}

	return nil
}

func ResolveReportOf(res LintResult) *check.ResolveReport {
	rep := &check.ResolveReport{
		Reached: phaseNumber(res.Reached),
		Missing: missingInputs(res), MissingDiags: res.missing.Diags,
		ProjectIncluded: askedFor(res, resolve.FormProject), ComponentIncluded: askedFor(res, resolve.FormComponent), TemplateIncluded: askedFor(res, resolve.FormTemplate),
		ProjectStoreClosed: storeClosedFor(res, resolve.FormProject), ComponentStoreClosed: storeClosedFor(res, resolve.FormComponent), RemoteStoreClosed: storeClosedFor(res, resolve.FormRemote),
		Offline: res.offline, CachedStrategy: slices.ContainsFunc(res.loaded.Config.Includes, func(inc config.Include) bool { return inc.Strategy == config.StrategyCached }),
		PinnedChecked: res.pinnedChecked,
		Unfetched:     unfetchedIncludes(res.unfetched),
		Withheld:      res.withheld, WithheldByRefusal: res.withheldByRefusal,
	}
	rep.Diags.Append(res.Diags)
	rep.Warnings.Append(res.runLevel)
	rep.Warnings.Append(res.Warnings)
	rep.Warnings.Append(strategyNotes(res.routes))

	return rep
}

func unfetchedIncludes(list []resolve.UnfetchedInclude) []check.UnfetchedInclude {
	out := make([]check.UnfetchedInclude, 0, len(list))
	for _, u := range list {
		out = append(out, check.UnfetchedInclude{Form: string(u.Form), Match: u.Match, Shown: u.Shown, Msg: u.Msg, Diags: u.Diags})
	}

	return out
}

func phaseNumber(id resolve.PhaseID) int {
	numbers := map[resolve.PhaseID]int{
		resolve.PhaseParse:     1,
		resolve.PhaseAnchors:   2,
		resolve.PhaseFetch:     3,
		resolve.PhaseSpec:      3,
		resolve.PhaseInterp:    3,
		resolve.PhaseMerge:     3,
		resolve.PhaseExtends:   4,
		resolve.PhaseReference: 5,
		resolve.PhaseDefaults:  6,
		resolve.PhaseGlobals:   7,
		resolve.PhaseTyped:     8,
		resolve.PhaseWorkflow:  9,
		resolve.PhaseMatrix:    10,
		resolve.PhaseJobrules:  11,
		resolve.PhaseGraph:     12,
	}

	return numbers[id]
}

type CheckInputs struct {
	Root               string
	Target             gitlabver.Target
	NoGit              bool
	Environ            []string
	LocalDefaultBranch string
	Pipeline           *model.Pipeline
	Resolve            *check.ResolveReport
	Vars               *check.VarsInput
	Jobs               *check.JobsInput
	Set                *check.SetInput
	Secrets            check.SecretsState
	stored             []vars.Var
	ConfigFile         string
	ConfigSource       []byte
	AsTemplate         bool
	Prompt             bool
	DockerHost         string
	PullPolicy         config.Pull
	Limits             config.Limits
	NoCache            bool
	NoArtifacts        bool
	dialer             check.Dialer
}

func NewCheckEnvFor(c config.Checks, offline bool, in CheckInputs) *check.Env {
	opts := checkEnvOptions(c, offline, nil, nil)
	if in.dialer != nil {
		opts.Dialer = in.dialer
		opts.Registry = newRegistryHTTP().dialing(netDialer(offline, in.dialer))
	}
	opts.Root = in.Root
	opts.Target = in.Target
	opts.Git = gitctx.CLI{}
	opts.NoGit = in.NoGit
	opts.Runtime = newRuntime()
	opts.DockerHost = in.DockerHost
	opts.PullPolicy = in.PullPolicy
	opts.Environ = vars.LookupIn(in.Environ)
	opts.LocalDefaultBranch = in.LocalDefaultBranch
	opts.Pipeline = in.Pipeline
	opts.Resolve = in.Resolve
	opts.Vars = in.Vars
	opts.Jobs = in.Jobs
	opts.Set = in.Set
	opts.Secrets = in.Secrets
	opts.ConfigFile = in.ConfigFile
	opts.ConfigSource = in.ConfigSource
	opts.AsTemplate = in.AsTemplate
	opts.Prompt = in.Prompt
	if in.Root != "" {
		opts.JobCacheDir = CachePathsFor(in.Root, in.Environ).JobCache
	}
	opts.ArtifactsMaxSize = int64(limitsOf(in.Limits).WithDefaults().MaxArtifactsSize) << 20
	opts.ArtifactsSize = artifactsSizeWith(opts.Git)
	opts.NoCache = in.NoCache
	opts.NoArtifacts = in.NoArtifacts

	return check.NewEnv(opts)
}

func NewCheckEnv(c config.Checks, offline bool) *check.Env {
	return newCheckEnv(c, offline, nil, nil)
}

func NewCheckEnvWithState(c config.Checks, offline bool, flags CheckFlags, paths config.CachePaths) *check.Env {
	opts := checkEnvOptions(c, offline, nil, nil)
	if ttl, ok := c.TTL(); !ok || ttl != 0 {
		now := time.Now
		opts = checkEnvOptions(c, offline, now, stateStore{file: config.StateFile{
			Paths:   paths,
			Now:     now,
			MaxSkew: check.MaxClockSkew,
			Keep: func(key string, r config.StateRecord) bool {
				return check.Restorable(check.ResourceKey(key), probeOf(r), now())
			},
		}})
	}
	opts.Recheck = flags.Recheck
	opts.Runtime = newRuntime()
	opts.DockerHost = flags.DockerHost
	opts.JobCacheDir = paths.JobCache
	opts.NoCache = flags.NoCache
	opts.NoArtifacts = flags.NoArtifacts

	return check.NewEnv(opts)
}

func CachePathsFor(root string, environ []string) config.CachePaths {
	dir, _ := vars.LookupIn(environ)(config.CacheDirEnv)

	return config.ResolveCachePaths(root, dir)
}

func newCheckEnv(c config.Checks, offline bool, now func() time.Time, store check.StateStore) *check.Env {
	return check.NewEnv(checkEnvOptions(c, offline, now, store))
}

func checkEnvOptions(c config.Checks, offline bool, now func() time.Time, store check.StateStore) check.EnvOptions {
	ttl, _ := c.TTL()

	return check.EnvOptions{
		Offline:    offline,
		NetworkTTL: ttl,
		Dialer:     &net.Dialer{},
		Registry:   newRegistryHTTP().dialing(netDialer(offline, nil)),
		Now:        now,
		State:      store,
		Writable:   config.ProbeWritable,
		FreeSpace:  config.FreeSpace,
		OwnerOnly:  config.OwnerOnly,
	}
}

type stateStore struct {
	file config.StateFile
}

func (s stateStore) Load(ctx context.Context) (map[check.ResourceKey]check.Probe, error) {
	recs, err := s.file.Load(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[check.ResourceKey]check.Probe, len(recs))
	for key, r := range recs {
		out[check.ResourceKey(key)] = probeOf(r)
	}

	return out, nil
}

func probeOf(r config.StateRecord) check.Probe {
	return check.Probe{
		Status:    probeStatus(r.Status),
		Detail:    r.Detail,
		ETag:      r.ETag,
		CheckedAt: r.CheckedAt,
		TTL:       r.TTL,
	}
}

func (s stateStore) Save(ctx context.Context, records map[check.ResourceKey]check.Probe) error {
	recs := make(map[string]config.StateRecord, len(records))
	for key, p := range records {
		recs[string(key)] = config.StateRecord{
			Status:    p.Status.String(),
			Detail:    p.Detail,
			ETag:      p.ETag,
			CheckedAt: p.CheckedAt,
			TTL:       p.TTL,
		}
	}

	return s.file.Save(ctx, recs)
}

func (s stateStore) LoadRuntime(ctx context.Context) (check.RuntimeChoice, error) {
	r, err := s.file.LoadRuntime(ctx)
	if err != nil {
		return check.RuntimeChoice{}, err
	}

	return check.RuntimeChoice(r), nil
}

func (s stateStore) SaveRuntime(ctx context.Context, c check.RuntimeChoice) error {
	return s.file.SaveRuntime(ctx, config.RuntimeRecord(c))
}

func probeStatus(s string) check.Status {
	for _, st := range []check.Status{check.StatusPass, check.StatusFail, check.StatusWarn} {
		if st.String() == s {
			return st
		}
	}

	return 0
}

func EmitPlan(em *events.Emitter, resources []check.ResourceKey) {
	keys := make([]string, 0, len(resources))
	for _, r := range resources {
		keys = append(keys, string(r))
	}
	slices.Sort(keys)

	em.Emit(events.TypeChecksPlanned, events.ChecksPlanned{Resources: slices.Compact(keys)})
}

func RunChecks(ctx context.Context, plan []check.Step, env *check.Env, opts check.RunOptions, mask func(string) string, em *events.Emitter) ([]check.Outcome, error) {
	opts.Started = func(s check.Spec) {
		em.Emit(events.TypeCheckStarted, events.CheckStarted{ID: s.ID.String(), Group: s.Group.String()})
	}
	opts.Settled = func(o check.Outcome) { emitCheckResult(em, o, mask) }

	outcomes, err := check.Run(ctx, plan, env, opts)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return outcomes, err
	}
	em.Emit(events.TypeChecksFinished, checksFinished(outcomes))

	return outcomes, nil
}

func emitCheckResult(em *events.Emitter, o check.Outcome, mask func(string) string) {
	ev := checkResultEvent(o)
	if mask != nil {
		ev.Detail = mask(ev.Detail)
	}
	em.Emit(events.TypeCheckResult, ev)
}

func CrossesThreshold(outcomes []check.Outcome, on config.FailOn) bool {
	return CrossesThresholdAsked(outcomes, on, false)
}

// CrossesThresholdAsked counts an unanswered NeedsInput of a run that asked as a failure of its severity, ADR-0294 D9
func CrossesThresholdAsked(outcomes []check.Outcome, on config.FailOn, asked bool) bool {
	return slices.ContainsFunc(outcomes, func(o check.Outcome) bool {
		return crosses(o.Severity, o.Result.Status, on, asked)
	})
}

func CheckResultCrosses(on config.FailOn) func(events.CheckResult) bool {
	return CheckResultCrossesAsked(on, false)
}

// CheckResultCrossesAsked is CrossesThresholdAsked for one check_result event, for consumers that see the stream only
func CheckResultCrossesAsked(on config.FailOn, asked bool) func(events.CheckResult) bool {
	return func(r events.CheckResult) bool {
		for _, sev := range []check.Severity{check.SeverityBlock, check.SeverityWarn, check.SeverityInfo} {
			if sev.String() != r.Severity {
				continue
			}
			for _, st := range []check.Status{check.StatusPass, check.StatusFail, check.StatusWarn, check.StatusSkip, check.StatusNeedsInput} {
				if st.String() == r.Status {
					return crosses(sev, st, on, asked)
				}
			}
		}

		return false
	}
}

func crosses(sev check.Severity, st check.Status, on config.FailOn, asked bool) bool {
	failed := st == check.StatusFail || (asked && st == check.StatusNeedsInput)
	if on == config.FailOnWarn {
		return sev != check.SeverityInfo && (failed || st == check.StatusWarn)
	}

	return failed && sev == check.SeverityBlock
}

func checkResultEvent(o check.Outcome) events.CheckResult {
	return events.CheckResult{
		ID:         o.Spec.ID.String(),
		Group:      o.Spec.Group.String(),
		Severity:   o.Severity.String(),
		Status:     o.Result.Status.String(),
		Reason:     o.Result.Reason.String(),
		Detail:     o.Result.Detail,
		DurationMS: o.Result.Duration.Milliseconds(),
		Fixes:      fixEvents(o.Result.Fixes),
	}
}

func fixEvents(fixes []check.Fix) []events.Fix {
	out := make([]events.Fix, 0, len(fixes))
	for _, f := range fixes {
		out = append(out, events.Fix{Kind: f.Kind.String(), Field: f.Field, Label: f.Label, Hint: f.Hint, Store: f.Store.String(), Choices: choiceEvents(f.Choices)})
	}

	return out
}

func choiceEvents(choices []check.Choice) []events.FixChoice {
	if len(choices) == 0 {
		return nil
	}
	out := make([]events.FixChoice, 0, len(choices))
	for _, c := range choices {
		fields := make([]events.FixField, 0, len(c.Fields))
		for _, f := range c.Fields {
			fields = append(fields, events.FixField{Field: f.Field, Label: f.Label, Hint: f.Hint, Required: f.Required})
		}
		out = append(out, events.FixChoice{Value: c.Value, Label: c.Label, Hint: c.Hint, Fields: fields})
	}

	return out
}

func checksFinished(outcomes []check.Outcome) events.ChecksFinished {
	var c events.ChecksFinished
	for _, o := range outcomes {
		switch o.Result.Status {
		case check.StatusPass:
			c.Pass++
		case check.StatusFail:
			c.Fail++
		case check.StatusWarn:
			c.Warn++
		case check.StatusSkip:
			c.Skip++
			if r := o.Result.Reason; r != check.SkipReasonNotApplicable && r != check.SkipReasonTemplateMode {
				c.Unverified = append(c.Unverified, events.UnverifiedCheck{ID: o.Spec.ID.String(), Reason: r.String()})
			}
		case check.StatusNeedsInput:
			c.NeedsInput++
		}
	}

	return c
}
