package report

import (
	"maps"
	"slices"
	"time"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

type field struct {
	key  string
	node yamlutil.Node
}

func mappingOf(at yamlutil.Pos, fields ...field) yamlutil.Node {
	entries := make([]yamlutil.Entry, 0, len(fields))
	for _, f := range fields {
		if f.node == nil {
			continue
		}
		entries = append(entries, yamlutil.Entry{Key: f.key, Pos: at, Value: f.node})
	}

	return yamlutil.MappingNode(entries, at)
}

func textNode(text string, at yamlutil.Pos) yamlutil.Node {
	if text == "" {
		return nil
	}

	return yamlutil.StringNode(text, at)
}

func flagNode(b bool, at yamlutil.Pos) yamlutil.Node {
	if !b {
		return nil
	}

	return yamlutil.BoolNode(true, at)
}

func boolPtrNode(b *bool, at yamlutil.Pos) yamlutil.Node {
	if b == nil {
		return nil
	}

	return yamlutil.BoolNode(*b, at)
}

func durationNode(d time.Duration, at yamlutil.Pos) yamlutil.Node {
	if d == 0 {
		return nil
	}

	return yamlutil.StringNode(d.String(), at)
}

// nil, not empty: the model tells a stated empty list apart, and it prints as "[]"
func statedStringsNode(items []string, at yamlutil.Pos) yamlutil.Node {
	if items == nil {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(items))
	for _, item := range items {
		nodes = append(nodes, yamlutil.StringNode(item, at))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func intsNode(items []int, at yamlutil.Pos) yamlutil.Node {
	if len(items) == 0 {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(items))
	for _, item := range items {
		nodes = append(nodes, yamlutil.ValueNode(item, at))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func opaqueNode(v model.Opaque, at yamlutil.Pos) yamlutil.Node {
	if v == nil {
		return nil
	}

	return yamlutil.ValueNode(v, at)
}

func opaquesNode(items []model.Opaque, at yamlutil.Pos) yamlutil.Node {
	if len(items) == 0 {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(items))
	for _, item := range items {
		nodes = append(nodes, yamlutil.ValueNode(item, at))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func imageNode(img *model.Image, at yamlutil.Pos) yamlutil.Node {
	if img == nil {
		return nil
	}

	return mappingOf(at,
		field{"name", textNode(img.Name, at)},
		field{"entrypoint", stringsNode(img.Entrypoint, at)},
		field{"pull_policy", stringsNode(img.PullPolicy, at)},
		field{"docker", dockerNode(img.Docker, at)},
		field{"kubernetes", opaqueNode(img.Kubernetes, at)},
		field{"ports", opaquesNode(img.Ports, at)},
	)
}

func dockerNode(d *model.ImageDocker, at yamlutil.Pos) yamlutil.Node {
	if d == nil {
		return nil
	}

	return mappingOf(at,
		field{"user", textNode(d.User, at)},
		field{"platform", textNode(d.Platform, at)},
	)
}

func servicesNode(services []model.Service, at yamlutil.Pos) yamlutil.Node {
	if len(services) == 0 {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(services))
	for _, s := range services {
		nodes = append(nodes, mappingOf(at,
			field{"name", textNode(s.Name, at)},
			field{"alias", stringsNode(s.Aliases, at)},
			field{"entrypoint", stringsNode(s.Entrypoint, at)},
			field{"command", stringsNode(s.Command, at)},
			field{"pull_policy", stringsNode(s.PullPolicy, at)},
			field{"docker", dockerNode(s.Docker, at)},
			field{"variables", variablesNode(s.Variables)},
			field{"ports", opaquesNode(s.Ports, at)},
			field{"kubernetes", opaqueNode(s.Kubernetes, at)},
		))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func rulesNode(rules []model.Rule, at yamlutil.Pos) yamlutil.Node {
	if rules == nil {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(rules))
	for _, r := range rules {
		var when, startIn yamlutil.Node
		if r.When != nil {
			when = yamlutil.StringNode(string(*r.When), at)
		}
		if r.StartIn != nil {
			startIn = yamlutil.StringNode(r.StartIn.String(), at)
		}
		nodes = append(nodes, mappingOf(at,
			field{"if", textNode(r.If, at)},
			field{"changes", changesNode(r.Changes, at)},
			field{"exists", existsNode(r.Exists, at)},
			field{"when", when},
			field{"start_in", startIn},
			field{"allow_failure", allowFailureNode(r.AllowFailure, at)},
			field{"interruptible", boolPtrNode(r.Interruptible, at)},
			field{"needs", needsNode(r.Needs, at)},
			field{"variables", variablesNode(r.Variables)},
		))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func changesNode(c *model.Changes, at yamlutil.Pos) yamlutil.Node {
	if c == nil {
		return nil
	}

	return mappingOf(at,
		field{"paths", statedStringsNode(c.Paths, at)},
		field{"compare_to", compareToNode(c, at)},
	)
}

func compareToNode(c *model.Changes, at yamlutil.Pos) yamlutil.Node {
	switch {
	case c.CompareToNull:
		return yamlutil.ValueNode(nil, at)
	case c.CompareTo != nil:
		return yamlutil.StringNode(*c.CompareTo, at)
	}

	return nil
}

func existsNode(e *model.Exists, at yamlutil.Pos) yamlutil.Node {
	if e == nil {
		return nil
	}

	return mappingOf(at,
		field{"paths", statedStringsNode(e.Paths, at)},
		field{"project", textNode(e.Project, at)},
		field{"ref", textNode(e.Ref, at)},
	)
}

func filterNode(f *model.Filter, at yamlutil.Pos) yamlutil.Node {
	if f == nil {
		return nil
	}

	return mappingOf(at,
		field{"refs", statedStringsNode(f.Refs, at)},
		field{"variables", statedStringsNode(f.Variables, at)},
		field{"changes", statedStringsNode(f.Changes, at)},
		field{"kubernetes", textNode(f.Kubernetes, at)},
	)
}

// nil, not empty: a job with "needs: []" starts without waiting for earlier stages
func needsNode(needs []model.Need, at yamlutil.Pos) yamlutil.Node {
	if needs == nil {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(needs))
	for _, n := range needs {
		var parallel yamlutil.Node
		if n.Parallel != nil {
			parallel = mappingOf(at, field{"matrix", matrixNode(n.Parallel.Matrix, at)})
		}
		nodes = append(nodes, mappingOf(at,
			field{"job", textNode(n.Job, at)},
			field{"artifacts", boolPtrNode(n.Artifacts, at)},
			field{"optional", flagNode(n.Optional, at)},
			field{"pipeline", textNode(n.Pipeline, at)},
			field{"project", textNode(n.Project, at)},
			field{"ref", textNode(n.Ref, at)},
			field{"parallel", parallel},
		))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func matrixNode(matrix []model.MatrixEntry, at yamlutil.Pos) yamlutil.Node {
	if matrix == nil {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(matrix))
	for _, entry := range matrix {
		fields := make([]field, 0, len(entry.Order))
		for _, name := range entry.Order {
			fields = append(fields, field{name, statedStringsNode(entry.Values[name], at)})
		}
		nodes = append(nodes, mappingOf(at, fields...))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func dependenciesNode(deps *[]string, at yamlutil.Pos) yamlutil.Node {
	if deps == nil {
		return nil
	}
	if *deps == nil {
		return statedStringsNode([]string{}, at)
	}

	return statedStringsNode(*deps, at)
}

func artifactsNode(a *model.Artifacts, at yamlutil.Pos) yamlutil.Node {
	if a == nil {
		return nil
	}

	return mappingOf(at,
		field{"paths", stringsNode(a.Paths, at)},
		field{"exclude", stringsNode(a.Exclude, at)},
		field{"when", textNode(a.When, at)},
		field{"expire_in", textNode(a.ExpireIn, at)},
		field{"expose_as", textNode(a.ExposeAs, at)},
		field{"name", textNode(a.Name, at)},
		field{"public", boolPtrNode(a.Public, at)},
		field{"access", textNode(a.Access, at)},
		field{"untracked", flagNode(a.Untracked, at)},
		field{"reports", reportsNode(a.Reports, at)},
	)
}

type reportKey struct {
	Key   string
	Build func(r *model.ArtifactReports, at yamlutil.Pos) yamlutil.Node
}

func paths(get func(*model.ArtifactReports) []string) func(*model.ArtifactReports, yamlutil.Pos) yamlutil.Node {
	return func(r *model.ArtifactReports, at yamlutil.Pos) yamlutil.Node {
		return stringsNode(get(r), at)
	}
}

func reportKeys() []reportKey {
	return []reportKey{
		{"junit", paths(func(r *model.ArtifactReports) []string { return r.JUnit })},
		{"dotenv", paths(func(r *model.ArtifactReports) []string { return r.Dotenv })},
		{"coverage_report", coverageReportNode},
		{"codequality", paths(func(r *model.ArtifactReports) []string { return r.CodeQuality })},
		{"sast", paths(func(r *model.ArtifactReports) []string { return r.Sast })},
		{"dast", paths(func(r *model.ArtifactReports) []string { return r.Dast })},
		{"secret_detection", paths(func(r *model.ArtifactReports) []string { return r.SecretDetection })},
		{"dependency_scanning", paths(func(r *model.ArtifactReports) []string { return r.DependencyScanning })},
		{"container_scanning", paths(func(r *model.ArtifactReports) []string { return r.ContainerScanning })},
		{"terraform", paths(func(r *model.ArtifactReports) []string { return r.Terraform })},
		{"cyclonedx", paths(func(r *model.ArtifactReports) []string { return r.CycloneDX })},
		{"annotations", paths(func(r *model.ArtifactReports) []string { return r.Annotations })},
		{"performance", paths(func(r *model.ArtifactReports) []string { return r.Performance })},
		{"browser_performance", paths(func(r *model.ArtifactReports) []string { return r.BrowserPerformance })},
		{"load_performance", paths(func(r *model.ArtifactReports) []string { return r.LoadPerformance })},
		{"license_scanning", paths(func(r *model.ArtifactReports) []string { return r.LicenseScanning })},
		{"metrics", paths(func(r *model.ArtifactReports) []string { return r.Metrics })},
		{"lsif", paths(func(r *model.ArtifactReports) []string { return r.LSIF })},
		{"accessibility", paths(func(r *model.ArtifactReports) []string { return r.Accessibility })},
		{"coverage_fuzzing", paths(func(r *model.ArtifactReports) []string { return r.CoverageFuzzing })},
		{"api_fuzzing", paths(func(r *model.ArtifactReports) []string { return r.APIFuzzing })},
		{"cluster_image_scanning", paths(func(r *model.ArtifactReports) []string { return r.ClusterImageScanning })},
		{"requirements", paths(func(r *model.ArtifactReports) []string { return r.Requirements })},
		{"requirements_v2", paths(func(r *model.ArtifactReports) []string { return r.RequirementsV2 })},
		{"repository_xray", paths(func(r *model.ArtifactReports) []string { return r.RepositoryXray })},
		{"sarif", paths(func(r *model.ArtifactReports) []string { return r.Sarif })},
	}
}

func coverageReportNode(r *model.ArtifactReports, at yamlutil.Pos) yamlutil.Node {
	if r.CoverageReport == nil {
		return nil
	}

	return mappingOf(at,
		field{"coverage_format", textNode(r.CoverageReport.CoverageFormat, at)},
		field{"path", textNode(r.CoverageReport.Path, at)},
	)
}

func reportsNode(r *model.ArtifactReports, at yamlutil.Pos) yamlutil.Node {
	if r == nil {
		return nil
	}

	keys := reportKeys()
	fields := make([]field, 0, len(keys))
	for _, k := range keys {
		fields = append(fields, field{k.Key, k.Build(r, at)})
	}

	return mappingOf(at, fields...)
}

func cachesNode(caches []model.Cache, at yamlutil.Pos) yamlutil.Node {
	if len(caches) == 0 {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(caches))
	for _, c := range caches {
		nodes = append(nodes, mappingOf(at,
			field{"key", cacheKeyNode(c.Key, at)},
			field{"paths", stringsNode(c.Paths, at)},
			field{"policy", textNode(c.Policy, at)},
			field{"untracked", flagNode(c.Untracked, at)},
			field{"unprotect", flagNode(c.Unprotect, at)},
			field{"when", textNode(c.When, at)},
			field{"fallback_keys", stringsNode(c.FallbackKeys, at)},
		))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func cacheKeyNode(k *model.CacheKey, at yamlutil.Pos) yamlutil.Node {
	if k == nil {
		return nil
	}
	if k.Files == nil && k.FilesCommits == nil && k.Prefix == "" {
		return yamlutil.StringNode(k.Name, at)
	}

	return mappingOf(at,
		field{"files", stringsNode(k.Files, at)},
		field{"files_commits", stringsNode(k.FilesCommits, at)},
		field{"prefix", textNode(k.Prefix, at)},
	)
}

func allowFailureNode(af *model.AllowFailure, at yamlutil.Pos) yamlutil.Node {
	if af == nil {
		return nil
	}
	if af.ExitCodes == nil {
		return yamlutil.BoolNode(af.Allowed, at)
	}

	return mappingOf(at, field{"exit_codes", intsNode(af.ExitCodes, at)})
}

func retryNode(r *model.Retry, at yamlutil.Pos) yamlutil.Node {
	if r == nil {
		return nil
	}

	return mappingOf(at,
		field{"max", yamlutil.ValueNode(r.Max, at)},
		field{"when", stringsNode(r.When, at)},
		field{"exit_codes", intsNode(r.ExitCodes, at)},
	)
}

func parallelNode(p *model.Parallel, at yamlutil.Pos) yamlutil.Node {
	if p == nil {
		return nil
	}
	if p.Matrix == nil {
		return yamlutil.ValueNode(p.Count, at)
	}

	return mappingOf(at, field{"matrix", matrixNode(p.Matrix, at)})
}

func triggerNode(tr *model.Trigger, at yamlutil.Pos) yamlutil.Node {
	if tr == nil {
		return nil
	}

	var include, forward yamlutil.Node
	if len(tr.Include) > 0 {
		nodes := make([]yamlutil.Node, 0, len(tr.Include))
		for _, inc := range tr.Include {
			nodes = append(nodes, triggerIncludeNode(inc, at))
		}
		include = yamlutil.SequenceNode(nodes, at)
	}
	if tr.Forward != nil {
		forward = mappingOf(at,
			field{"pipeline_variables", boolPtrNode(tr.Forward.PipelineVariables, at)},
			field{"yaml_variables", boolPtrNode(tr.Forward.YamlVariables, at)},
		)
	}

	return mappingOf(at,
		field{"project", textNode(tr.Project, at)},
		field{"branch", textNode(tr.Branch, at)},
		field{"strategy", textNode(tr.Strategy, at)},
		field{"include", include},
		field{"forward", forward},
	)
}

func triggerIncludeNode(inc model.TriggerInclude, at yamlutil.Pos) yamlutil.Node {
	var inputs, rules yamlutil.Node
	if len(inc.Inputs) > 0 {
		inputs = yamlutil.ValueNode(inc.Inputs, at)
	}
	if len(inc.Rules) > 0 {
		nodes := make([]yamlutil.Node, 0, len(inc.Rules))
		for _, r := range inc.Rules {
			nodes = append(nodes, mappingOf(at,
				field{"if", textNode(r.If, at)},
				field{"changes", changesNode(r.Changes, at)},
				field{"exists", existsNode(r.Exists, at)},
				field{"when", textNode(string(r.When), at)},
			))
		}
		rules = yamlutil.SequenceNode(nodes, at)
	}

	return mappingOf(at,
		field{"local", textNode(inc.Local, at)},
		field{"project", textNode(inc.Project, at)},
		field{"file", stringsNode(inc.File, at)},
		field{"ref", textNode(inc.Ref, at)},
		field{"remote", textNode(inc.Remote, at)},
		field{"template", textNode(inc.Template, at)},
		field{"component", textNode(inc.Component, at)},
		field{"inputs", inputs},
		field{"rules", rules},
		field{"integrity", textNode(inc.Integrity, at)},
		field{"cache", opaqueNode(inc.Cache, at)},
		field{"artifact", textNode(inc.Artifact, at)},
		field{"job", textNode(inc.Job, at)},
	)
}

func environmentNode(env *model.Environment, at yamlutil.Pos) yamlutil.Node {
	if env == nil {
		return nil
	}

	return mappingOf(at,
		field{"name", textNode(env.Name, at)},
		field{"url", textNode(env.URL, at)},
		field{"on_stop", textNode(env.OnStop, at)},
		field{"action", textNode(env.Action, at)},
		field{"auto_stop_in", textNode(env.AutoStopIn, at)},
		field{"deployment_tier", textNode(env.DeploymentTier, at)},
		field{"kubernetes", opaqueNode(env.Kubernetes, at)},
	)
}

func inheritNode(in *model.Inherit, at yamlutil.Pos) yamlutil.Node {
	if in == nil {
		return nil
	}

	def := boolPtrNode(in.Default, at)
	if def == nil {
		def = statedStringsNode(in.DefaultKeys, at)
	}
	vars := boolPtrNode(in.Variables, at)
	if vars == nil {
		vars = statedStringsNode(in.VariableNames, at)
	}

	return mappingOf(at, field{"default", def}, field{"variables", vars})
}

func hooksNode(h *model.Hooks, at yamlutil.Pos) yamlutil.Node {
	if h == nil {
		return nil
	}

	return mappingOf(at, field{"pre_get_sources_script", stringsNode(h.PreGetSourcesScript, at)})
}

func idTokensNode(tokens map[string]model.IDToken, at yamlutil.Pos) yamlutil.Node {
	if len(tokens) == 0 {
		return nil
	}

	fields := make([]field, 0, len(tokens))
	for _, name := range slices.Sorted(maps.Keys(tokens)) {
		fields = append(fields, field{name, mappingOf(at, field{"aud", stringsNode(tokens[name].Audience, at)})})
	}

	return mappingOf(at, fields...)
}

func releaseNode(r *model.Release, at yamlutil.Pos) yamlutil.Node {
	if r == nil {
		return nil
	}

	var assets yamlutil.Node
	if r.Assets != nil {
		var links yamlutil.Node
		if len(r.Assets.Links) > 0 {
			nodes := make([]yamlutil.Node, 0, len(r.Assets.Links))
			for _, l := range r.Assets.Links {
				nodes = append(nodes, mappingOf(at,
					field{"name", textNode(l.Name, at)},
					field{"url", textNode(l.URL, at)},
					field{"filepath", textNode(l.Filepath, at)},
					field{"link_type", textNode(l.LinkType, at)},
				))
			}
			links = yamlutil.SequenceNode(nodes, at)
		}
		assets = mappingOf(at, field{"links", links})
	}

	return mappingOf(at,
		field{"tag_name", textNode(r.TagName, at)},
		field{"tag_message", textNode(r.TagMessage, at)},
		field{"name", textNode(r.Name, at)},
		field{"description", textNode(r.Description, at)},
		field{"ref", textNode(r.Ref, at)},
		field{"milestones", stringsNode(r.Milestones, at)},
		field{"released_at", textNode(r.ReleasedAt, at)},
		field{"assets", assets},
	)
}

func pagesNode(p *model.Pages, at yamlutil.Pos) yamlutil.Node {
	if p == nil {
		return nil
	}
	if p.Enabled != nil {
		return yamlutil.BoolNode(*p.Enabled, at)
	}

	return mappingOf(at,
		field{"publish", textNode(p.Publish, at)},
		field{"path_prefix", textNode(p.PathPrefix, at)},
		field{"expire_in", textNode(p.ExpireIn, at)},
	)
}

func secretsNode(secrets map[string]model.Secret, at yamlutil.Pos) yamlutil.Node {
	if len(secrets) == 0 {
		return nil
	}

	fields := make([]field, 0, len(secrets))
	for _, name := range slices.Sorted(maps.Keys(secrets)) {
		s := secrets[name]
		fields = append(fields, field{name, mappingOf(at,
			field{"vault", opaqueNode(s.Vault, at)},
			field{"file", boolPtrNode(s.File, at)},
			field{"token", textNode(s.Token, at)},
			field{"azure_key_vault", opaqueNode(s.AzureKeyVault, at)},
			field{"gcp_secret_manager", opaqueNode(s.GCPSecretManager, at)},
			field{"gitlab_secrets_manager", opaqueNode(s.GitLabSecretsManager, at)},
			field{"aws_secrets_manager", opaqueNode(s.AWSSecretsManager, at)},
		)})
	}

	return mappingOf(at, fields...)
}

func dastNode(d *model.DastConfiguration, at yamlutil.Pos) yamlutil.Node {
	if d == nil {
		return nil
	}

	return mappingOf(at,
		field{"site_profile", textNode(d.SiteProfile, at)},
		field{"scanner_profile", textNode(d.ScannerProfile, at)},
	)
}
