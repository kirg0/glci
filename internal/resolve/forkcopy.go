package resolve

import (
	"math/big"
	"reflect"
	"slices"

	"github.com/kirg0/glci/internal/model"
)

// The typed half of Fork: reflection costs most of a fork under -race, where every reflect step is pointer-checked.
// Every struct is copied whole first and its shared parts replaced after, so a field this file misses stays shared;
// TestForkSharesNoMemoryWithTheOriginal fills every field of the model to catch that
type typedCopy struct {
	seen       map[any]any
	reflective copier
}

func newTypedCopy() *typedCopy {
	return &typedCopy{
		seen:       map[any]any{},
		reflective: copier{seen: map[pointer]reflect.Value{}, flat: map[reflect.Type]bool{}},
	}
}

func ref[T any](c *typedCopy, p *T, body func(T) T) *T {
	if p == nil {
		return nil
	}
	if done, ok := c.seen[p]; ok {
		out, _ := done.(*T)

		return out
	}
	out := new(T)
	c.seen[p] = out
	*out = body(*p)

	return out
}

func itself[T any](v T) T { return v }

func each[T any](in []T, f func(T) T) []T {
	if in == nil {
		return nil
	}
	out := make([]T, len(in))
	for i, v := range in {
		out[i] = f(v)
	}

	return out
}

func eachValue[K comparable, V any](in map[K]V, f func(V) V) map[K]V {
	if in == nil {
		return nil
	}
	out := make(map[K]V, len(in))
	for k, v := range in {
		out[k] = f(v)
	}

	return out
}

func (c *typedCopy) any(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case string, bool, int, int64, uint64, *big.Int, float64:
		return x
	case []any:
		return each(x, c.any)
	case map[string]any:
		return eachValue(x, c.any)
	default:
		return c.reflective.deepCopy(reflect.ValueOf(v)).Interface()
	}
}

func (c *typedCopy) opaque(v model.Opaque) model.Opaque {
	if v == nil {
		return nil
	}

	return c.any(v)
}

func (c *typedCopy) pipeline(p model.Pipeline) model.Pipeline {
	out := p
	out.Spec = ref(c, p.Spec, func(s model.Spec) model.Spec {
		cp, _ := c.reflective.deepCopy(reflect.ValueOf(s)).Interface().(model.Spec)

		return cp
	})
	out.Stages = slices.Clone(p.Stages)
	out.Variables = c.variables(p.Variables)
	out.Default = ref(c, p.Default, c.defaults)
	out.Workflow = ref(c, p.Workflow, c.workflow)
	out.Jobs = eachValue(p.Jobs, func(j *model.Job) *model.Job { return ref(c, j, c.job) })
	out.Order = slices.Clone(p.Order)

	return out
}

func (c *typedCopy) variables(v model.Variables) model.Variables {
	return model.Variables{Values: eachValue(v.Values, c.variable), Order: slices.Clone(v.Order)}
}

func (c *typedCopy) variable(v model.Variable) model.Variable {
	out := v
	out.Expand = ref(c, v.Expand, itself)
	out.Options = slices.Clone(v.Options)

	return out
}

func (c *typedCopy) defaults(d model.Defaults) model.Defaults {
	out := d
	out.Image = ref(c, d.Image, c.image)
	out.Services = each(d.Services, c.service)
	out.BeforeScript = slices.Clone(d.BeforeScript)
	out.AfterScript = slices.Clone(d.AfterScript)
	out.Cache = each(d.Cache, c.cache)
	out.Artifacts = ref(c, d.Artifacts, c.artifacts)
	out.Tags = slices.Clone(d.Tags)
	out.Retry = ref(c, d.Retry, c.retry)
	out.Interruptible = ref(c, d.Interruptible, itself)
	out.Hooks = ref(c, d.Hooks, c.hooks)
	out.IDTokens = eachValue(d.IDTokens, c.idToken)

	return out
}

func (c *typedCopy) workflow(w model.Workflow) model.Workflow {
	out := w
	out.Rules = each(w.Rules, c.workflowRule)
	out.AutoCancel = ref(c, w.AutoCancel, itself)

	return out
}

func (c *typedCopy) workflowRule(r model.WorkflowRule) model.WorkflowRule {
	out := r
	out.Changes = ref(c, r.Changes, c.changes)
	out.Exists = ref(c, r.Exists, c.exists)
	out.Clauses = slices.Clone(r.Clauses)
	out.Variables = c.variables(r.Variables)
	out.AutoCancel = ref(c, r.AutoCancel, itself)
	out.StartIn = c.opaque(r.StartIn)
	out.AllowFailure = c.opaque(r.AllowFailure)
	out.Needs = c.opaque(r.Needs)

	return out
}

func (c *typedCopy) service(s model.Service) model.Service {
	out := s
	out.Aliases = slices.Clone(s.Aliases)
	out.Entrypoint = slices.Clone(s.Entrypoint)
	out.Command = slices.Clone(s.Command)
	out.PullPolicy = slices.Clone(s.PullPolicy)
	out.Docker = ref(c, s.Docker, itself)
	out.Variables = c.variables(s.Variables)
	out.Ports = each(s.Ports, c.opaque)
	out.Kubernetes = c.opaque(s.Kubernetes)

	return out
}

func (c *typedCopy) image(i model.Image) model.Image {
	out := i
	out.Entrypoint = slices.Clone(i.Entrypoint)
	out.PullPolicy = slices.Clone(i.PullPolicy)
	out.Docker = ref(c, i.Docker, itself)
	out.Kubernetes = c.opaque(i.Kubernetes)
	out.Ports = each(i.Ports, c.opaque)

	return out
}

func (c *typedCopy) allowFailure(a model.AllowFailure) model.AllowFailure {
	out := a
	out.ExitCodes = slices.Clone(a.ExitCodes)

	return out
}

func (c *typedCopy) cache(k model.Cache) model.Cache {
	out := k
	out.Key = ref(c, k.Key, c.cacheKey)
	out.Paths = slices.Clone(k.Paths)
	out.FallbackKeys = slices.Clone(k.FallbackKeys)

	return out
}

func (c *typedCopy) cacheKey(k model.CacheKey) model.CacheKey {
	out := k
	out.Files = slices.Clone(k.Files)
	out.FilesCommits = slices.Clone(k.FilesCommits)

	return out
}

func (c *typedCopy) retry(r model.Retry) model.Retry {
	out := r
	out.When = slices.Clone(r.When)
	out.ExitCodes = slices.Clone(r.ExitCodes)

	return out
}

func (c *typedCopy) parallel(p model.Parallel) model.Parallel {
	out := p
	out.Matrix = each(p.Matrix, c.matrixEntry)

	return out
}

func (c *typedCopy) matrixEntry(m model.MatrixEntry) model.MatrixEntry {
	return model.MatrixEntry{Values: eachValue(m.Values, slices.Clone), Order: slices.Clone(m.Order)}
}

func (c *typedCopy) rule(r model.Rule) model.Rule {
	out := r
	out.Changes = ref(c, r.Changes, c.changes)
	out.Exists = ref(c, r.Exists, c.exists)
	out.Clauses = slices.Clone(r.Clauses)
	out.When = ref(c, r.When, itself)
	out.StartIn = ref(c, r.StartIn, itself)
	out.AllowFailure = ref(c, r.AllowFailure, c.allowFailure)
	out.Interruptible = ref(c, r.Interruptible, itself)
	out.Needs = each(r.Needs, c.need)
	out.Variables = c.variables(r.Variables)

	return out
}

func (c *typedCopy) changes(ch model.Changes) model.Changes {
	out := ch
	out.Paths = slices.Clone(ch.Paths)
	out.CompareTo = ref(c, ch.CompareTo, itself)

	return out
}

func (c *typedCopy) exists(e model.Exists) model.Exists {
	out := e
	out.Paths = slices.Clone(e.Paths)

	return out
}

func (c *typedCopy) need(n model.Need) model.Need {
	out := n
	out.Artifacts = ref(c, n.Artifacts, itself)
	out.Parallel = ref(c, n.Parallel, func(p model.NeedParallel) model.NeedParallel {
		return model.NeedParallel{Matrix: each(p.Matrix, c.matrixEntry)}
	})

	return out
}

func (c *typedCopy) artifacts(a model.Artifacts) model.Artifacts {
	out := a
	out.Paths = slices.Clone(a.Paths)
	out.Exclude = slices.Clone(a.Exclude)
	out.Public = ref(c, a.Public, itself)
	out.Reports = ref(c, a.Reports, c.reports)

	return out
}

func (c *typedCopy) reports(r model.ArtifactReports) model.ArtifactReports {
	out := r
	out.JUnit = slices.Clone(r.JUnit)
	out.Dotenv = slices.Clone(r.Dotenv)
	out.CoverageReport = ref(c, r.CoverageReport, itself)
	out.CodeQuality = slices.Clone(r.CodeQuality)
	out.Sast = slices.Clone(r.Sast)
	out.Dast = slices.Clone(r.Dast)
	out.SecretDetection = slices.Clone(r.SecretDetection)
	out.DependencyScanning = slices.Clone(r.DependencyScanning)
	out.ContainerScanning = slices.Clone(r.ContainerScanning)
	out.Terraform = slices.Clone(r.Terraform)
	out.CycloneDX = slices.Clone(r.CycloneDX)
	out.Annotations = slices.Clone(r.Annotations)
	out.Performance = slices.Clone(r.Performance)
	out.BrowserPerformance = slices.Clone(r.BrowserPerformance)
	out.LoadPerformance = slices.Clone(r.LoadPerformance)
	out.LicenseScanning = slices.Clone(r.LicenseScanning)
	out.Metrics = slices.Clone(r.Metrics)
	out.LSIF = slices.Clone(r.LSIF)
	out.Accessibility = slices.Clone(r.Accessibility)
	out.CoverageFuzzing = slices.Clone(r.CoverageFuzzing)
	out.APIFuzzing = slices.Clone(r.APIFuzzing)
	out.ClusterImageScanning = slices.Clone(r.ClusterImageScanning)
	out.Requirements = slices.Clone(r.Requirements)
	out.RequirementsV2 = slices.Clone(r.RequirementsV2)
	out.RepositoryXray = slices.Clone(r.RepositoryXray)
	out.Sarif = slices.Clone(r.Sarif)

	return out
}

func (c *typedCopy) environment(e model.Environment) model.Environment {
	out := e
	out.Kubernetes = c.opaque(e.Kubernetes)

	return out
}

func (c *typedCopy) trigger(t model.Trigger) model.Trigger {
	out := t
	out.Include = each(t.Include, c.triggerInclude)
	out.Forward = ref(c, t.Forward, func(f model.TriggerForward) model.TriggerForward {
		return model.TriggerForward{
			PipelineVariables: ref(c, f.PipelineVariables, itself),
			YamlVariables:     ref(c, f.YamlVariables, itself),
		}
	})

	return out
}

func (c *typedCopy) triggerInclude(i model.TriggerInclude) model.TriggerInclude {
	out := i
	out.File = slices.Clone(i.File)
	out.Inputs = eachValue(i.Inputs, c.any)
	out.Rules = each(i.Rules, func(r model.IncludeRule) model.IncludeRule {
		cp := r
		cp.Changes = ref(c, r.Changes, c.changes)
		cp.Exists = ref(c, r.Exists, c.exists)

		return cp
	})
	out.Cache = c.opaque(i.Cache)

	return out
}

func (c *typedCopy) release(r model.Release) model.Release {
	out := r
	out.Milestones = slices.Clone(r.Milestones)
	out.Assets = ref(c, r.Assets, func(a model.ReleaseAssets) model.ReleaseAssets {
		return model.ReleaseAssets{Links: slices.Clone(a.Links)}
	})

	return out
}

func (c *typedCopy) pages(p model.Pages) model.Pages {
	out := p
	out.Enabled = ref(c, p.Enabled, itself)

	return out
}

func (c *typedCopy) idToken(t model.IDToken) model.IDToken {
	return model.IDToken{Audience: slices.Clone(t.Audience)}
}

func (c *typedCopy) secret(s model.Secret) model.Secret {
	out := s
	out.File = ref(c, s.File, itself)
	out.Vault = c.opaque(s.Vault)
	out.AzureKeyVault = c.opaque(s.AzureKeyVault)
	out.GCPSecretManager = c.opaque(s.GCPSecretManager)
	out.GitLabSecretsManager = c.opaque(s.GitLabSecretsManager)
	out.AWSSecretsManager = c.opaque(s.AWSSecretsManager)

	return out
}

func (c *typedCopy) inherit(i model.Inherit) model.Inherit {
	out := i
	out.Default = ref(c, i.Default, itself)
	out.DefaultKeys = slices.Clone(i.DefaultKeys)
	out.Variables = ref(c, i.Variables, itself)
	out.VariableNames = slices.Clone(i.VariableNames)

	return out
}

func (c *typedCopy) hooks(h model.Hooks) model.Hooks {
	return model.Hooks{PreGetSourcesScript: slices.Clone(h.PreGetSourcesScript)}
}

func (c *typedCopy) filter(f model.Filter) model.Filter {
	out := f
	out.Refs = slices.Clone(f.Refs)
	out.Variables = slices.Clone(f.Variables)
	out.Changes = slices.Clone(f.Changes)

	return out
}

func (c *typedCopy) job(j model.Job) model.Job {
	out := j
	out.Script = slices.Clone(j.Script)
	out.Run = each(j.Run, c.opaque)
	out.Image = ref(c, j.Image, c.image)
	out.Services = each(j.Services, c.service)
	out.BeforeScript = slices.Clone(j.BeforeScript)
	out.AfterScript = slices.Clone(j.AfterScript)
	out.Variables = c.variables(j.Variables)
	out.Rules = each(j.Rules, c.rule)
	out.Only = ref(c, j.Only, c.filter)
	out.Except = ref(c, j.Except, c.filter)
	out.Needs = each(j.Needs, c.need)
	out.Dependencies = ref(c, j.Dependencies, slices.Clone)
	out.Artifacts = ref(c, j.Artifacts, c.artifacts)
	out.Cache = each(j.Cache, c.cache)
	out.AllowFailure = ref(c, j.AllowFailure, c.allowFailure)
	out.Retry = ref(c, j.Retry, c.retry)
	out.Parallel = ref(c, j.Parallel, c.parallel)
	out.Trigger = ref(c, j.Trigger, c.trigger)
	out.Environment = ref(c, j.Environment, c.environment)
	out.Tags = slices.Clone(j.Tags)
	out.Interruptible = ref(c, j.Interruptible, itself)
	out.Extends = slices.Clone(j.Extends)
	out.Inherit = ref(c, j.Inherit, c.inherit)
	out.Hooks = ref(c, j.Hooks, c.hooks)
	out.IDTokens = eachValue(j.IDTokens, c.idToken)
	out.Release = ref(c, j.Release, c.release)
	out.Pages = ref(c, j.Pages, c.pages)
	out.Secrets = eachValue(j.Secrets, c.secret)
	out.DastConfiguration = ref(c, j.DastConfiguration, itself)

	return out
}
