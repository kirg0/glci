package resolve

import (
	"math"
	"math/big"
	"time"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const defaultStage = "test"

type jobFieldTyper func(t *typer, job *model.Job, n yamlutil.Node)

func jobFieldTypers() map[string]jobFieldTyper {
	return map[string]jobFieldTyper{
		"stage": func(_ *typer, j *model.Job, n yamlutil.Node) {
			if !isNull(n) {
				j.Stage, _ = scalarText(n)
			}
		},
		"script":        func(_ *typer, j *model.Job, n yamlutil.Node) { j.Script = scriptOf(n) },
		"before_script": func(_ *typer, j *model.Job, n yamlutil.Node) { j.BeforeScript = scriptOf(n) },
		"after_script":  func(_ *typer, j *model.Job, n yamlutil.Node) { j.AfterScript = scriptOf(n) },
		"run":           func(_ *typer, j *model.Job, n yamlutil.Node) { j.Run = opaquesOf(n) },
		"image":         func(t *typer, j *model.Job, n yamlutil.Node) { j.Image = imageOf(t.fileOf(n), n) },
		"services":      func(t *typer, j *model.Job, n yamlutil.Node) { j.Services = t.servicesOf(n) },
		variablesKey:    func(t *typer, j *model.Job, n yamlutil.Node) { j.Variables = t.variablesOfJob(j.Name, n) },
		rulesKey:        func(t *typer, j *model.Job, n yamlutil.Node) { j.Rules, j.HasRules = t.jobRules(n), true },
		onlyKey:         func(t *typer, j *model.Job, n yamlutil.Node) { j.Only = filterOf(t.fileOf(n), n) },
		exceptKey:       func(t *typer, j *model.Job, n yamlutil.Node) { j.Except = filterOf(t.fileOf(n), n) },
		needsKey:        func(t *typer, j *model.Job, n yamlutil.Node) { j.Needs = t.needsOf(n) },
		"dependencies":  func(_ *typer, j *model.Job, n yamlutil.Node) { j.Dependencies = dependenciesOf(n) },
		"artifacts":     func(t *typer, j *model.Job, n yamlutil.Node) { j.Artifacts = artifactsOf(t.fileOf(n), n) },
		"cache":         func(t *typer, j *model.Job, n yamlutil.Node) { j.Cache = cachesOf(t.fileOf(n), n) },
		whenKey: func(_ *typer, j *model.Job, n yamlutil.Node) {
			text, _ := scalarText(n)
			j.When = model.When(text)
		},
		startInKey:      func(_ *typer, j *model.Job, n yamlutil.Node) { j.StartIn, _ = durationOf(n) },
		allowFailureKey: func(t *typer, j *model.Job, n yamlutil.Node) { j.AllowFailure = allowFailureOf(t.fileOf(n), n) },
		"retry":         func(t *typer, j *model.Job, n yamlutil.Node) { j.Retry = retryOf(t.fileOf(n), n) },
		"timeout":       func(_ *typer, j *model.Job, n yamlutil.Node) { j.Timeout, _ = durationOf(n) },
		"parallel":      func(t *typer, j *model.Job, n yamlutil.Node) { j.Parallel = parallelOf(t.fileOf(n), n) },
		"trigger":       func(t *typer, j *model.Job, n yamlutil.Node) { j.Trigger = t.triggerOf(n) },
		"environment":   func(t *typer, j *model.Job, n yamlutil.Node) { j.Environment = environmentOf(t.fileOf(n), n) },
		"coverage":      func(_ *typer, j *model.Job, n yamlutil.Node) { j.Coverage, _ = scalarText(n) },
		"tags":          func(_ *typer, j *model.Job, n yamlutil.Node) { j.Tags = stringsOf(n) },
		"resource_group": func(_ *typer, j *model.Job, n yamlutil.Node) {
			j.ResourceGroup, _ = scalarText(n)
		},
		"interruptible": func(_ *typer, j *model.Job, n yamlutil.Node) { j.Interruptible = boolOf(n) },
		"extends":       func(_ *typer, j *model.Job, n yamlutil.Node) { j.Extends = stringsOf(n) },
		inheritKey:      func(t *typer, j *model.Job, n yamlutil.Node) { j.Inherit = inheritOf(t.fileOf(n), n) },
		"hooks":         func(t *typer, j *model.Job, n yamlutil.Node) { j.Hooks = hooksOf(t.fileOf(n), n) },
		"identity":      func(_ *typer, j *model.Job, n yamlutil.Node) { j.Identity, _ = scalarText(n) },
		"id_tokens":     func(t *typer, j *model.Job, n yamlutil.Node) { j.IDTokens = idTokensOf(t.fileOf(n), n) },
		"release":       func(t *typer, j *model.Job, n yamlutil.Node) { j.Release = releaseOf(t.fileOf(n), n) },
		"pages":         func(t *typer, j *model.Job, n yamlutil.Node) { j.Pages = pagesOf(t.fileOf(n), n) },
		"publish":       func(_ *typer, j *model.Job, n yamlutil.Node) { j.Publish, _ = scalarText(n) },
		"secrets":       func(t *typer, j *model.Job, n yamlutil.Node) { j.Secrets = secretsOf(t.fileOf(n), n) },
		"dast_configuration": func(t *typer, j *model.Job, n yamlutil.Node) {
			j.DastConfiguration = dastOf(t.fileOf(n), n)
		},
		"manual_confirmation": func(_ *typer, j *model.Job, n yamlutil.Node) {
			j.ManualConfirmation, _ = scalarText(n)
		},
	}
}

func (t *typer) typeJob(job *model.Job, fields []yamlutil.Entry) {
	if t.jobFields == nil {
		t.jobFields = jobFieldTypers()
	}
	for _, field := range fields {
		if read, known := t.jobFields[field.Key]; known {
			read(t, job, field.Value)
		}
	}
	if job.Stage == "" && !stated(fields, "stage") {
		job.Stage = defaultStage
	}
}

func stated(fields []yamlutil.Entry, key string) bool {
	for _, field := range fields {
		if field.Key == key {
			return !isNull(field.Value)
		}
	}

	return false
}

func (t *typer) jobRules(n yamlutil.Node) []model.Rule {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence || len(items) == 0 {
		return nil
	}

	out := make([]model.Rule, 0, len(items))
	for _, item := range items {
		r, fields, ok := t.rule(item)
		if !ok {
			continue
		}
		for _, field := range fields {
			switch field.Key {
			case startInKey:
				if d, ok := durationOf(field.Value); ok {
					r.StartIn = &d
				}
			case allowFailureKey:
				r.AllowFailure = allowFailureOf(t.fileOf(field.Value), field.Value)
			case "interruptible":
				r.Interruptible = boolOf(field.Value)
			case needsKey:
				r.Needs = t.needsOf(field.Value)
			}
		}
		out = append(out, r)
	}

	return out
}

func scriptOf(n yamlutil.Node) []string {
	v, ok := yamlutil.Value(n)
	if !ok || v == nil {
		return nil
	}

	var out []string
	var flatten func(v any)
	flatten = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, item := range v {
				flatten(item)
			}
		}
	}
	flatten(v)

	return out
}

func stringsOf(n yamlutil.Node) []string {
	if isNull(n) {
		return nil
	}
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		if text, isScalar := scalarText(n); isScalar {
			return []string{text}
		}

		return nil
	}

	out := make([]string, 0, len(items))
	for _, item := range items {
		if isNull(item) {
			continue
		}
		if text, isScalar := scalarText(item); isScalar {
			out = append(out, text)
		}
	}

	return out
}

func opaquesOf(n yamlutil.Node) []model.Opaque {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		return nil
	}

	out := make([]model.Opaque, 0, len(items))
	for _, item := range items {
		out = append(out, opaqueOf(item))
	}

	return out
}

func opaqueOrNil(n yamlutil.Node) model.Opaque {
	if isNull(n) {
		return nil
	}

	return opaqueOf(n)
}

func durationOf(n yamlutil.Node) (time.Duration, bool) {
	v, ok := yamlutil.Value(n)
	if !ok {
		return 0, false
	}
	text, isString := v.(string)
	if !isString {
		return 0, false
	}

	return parseChronicDuration(text)
}

func boolOf(n yamlutil.Node) *bool {
	b, ok := boolValue(n)
	if !ok {
		return nil
	}

	return &b
}

func intOf(n yamlutil.Node) (int, bool) {
	v, ok := yamlutil.Value(n)
	if !ok {
		return 0, false
	}

	switch v := v.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case uint64:
		return int(min(v, math.MaxInt64)), true
	case *big.Int:
		if v.Sign() < 0 {
			return math.MinInt, true
		}

		return math.MaxInt, true
	case float64:
		if v != math.Trunc(v) || math.Abs(v) > 1<<53 {
			return 0, false
		}

		return int(v), true
	}

	return 0, false
}

func intsOf(n yamlutil.Node) []int {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		if i, ok := intOf(n); ok {
			return []int{i}
		}

		return nil
	}

	out := make([]int, 0, len(items))
	for _, item := range items {
		if i, ok := intOf(item); ok {
			out = append(out, i)
		}
	}

	return out
}

func imageOf(file string, n yamlutil.Node) *model.Image {
	if isNull(n) {
		return nil
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		if name, isScalar := scalarText(n); isScalar {
			return &model.Image{Name: name}
		}

		return nil
	}

	img := &model.Image{}
	for _, field := range fields {
		switch field.Key {
		case nameKey:
			img.Name, _ = scalarText(field.Value)
		case "entrypoint":
			img.Entrypoint = stringsOf(field.Value)
		case "pull_policy":
			img.PullPolicy = stringsOf(field.Value)
		case "docker":
			img.Docker = dockerOf(file, field.Value)
		case kubeKey:
			img.Kubernetes = opaqueOrNil(field.Value)
		case "ports":
			img.Ports = opaquesOf(field.Value)
		}
	}

	return img
}

func dockerOf(file string, n yamlutil.Node) *model.ImageDocker {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	d := &model.ImageDocker{}
	for _, field := range fields {
		switch field.Key {
		case "user":
			d.User, _ = scalarText(field.Value)
		case "platform":
			d.Platform, _ = scalarText(field.Value)
		}
	}

	return d
}

func (t *typer) servicesOf(n yamlutil.Node) []model.Service {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		return nil
	}

	out := make([]model.Service, 0, len(items))
	for _, item := range items {
		if isNull(item) {
			continue
		}
		fields, isMapping := t.files.Mapping(t.file, item)
		if !isMapping {
			if name, isScalar := scalarText(item); isScalar {
				out = append(out, model.Service{Name: name})
			}

			continue
		}

		var s model.Service
		for _, field := range fields {
			switch field.Key {
			case nameKey:
				s.Name, _ = scalarText(field.Value)
			case "alias":
				s.Aliases = stringsOf(field.Value)
			case "entrypoint":
				s.Entrypoint = stringsOf(field.Value)
			case "command":
				s.Command = stringsOf(field.Value)
			case "pull_policy":
				s.PullPolicy = stringsOf(field.Value)
			case "docker":
				s.Docker = dockerOf(t.fileOf(field.Value), field.Value)
			case variablesKey:
				s.Variables = t.variables(field.Value)
			case "ports":
				s.Ports = opaquesOf(field.Value)
			case kubeKey:
				s.Kubernetes = opaqueOrNil(field.Value)
			}
		}
		out = append(out, s)
	}

	return out
}

func (t *typer) needsOf(n yamlutil.Node) []model.Need {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		return nil
	}

	out := make([]model.Need, 0, len(items))
	for _, item := range items {
		if isNull(item) {
			continue
		}
		fields, isMapping := t.files.Mapping(t.file, item)
		if !isMapping {
			if name, isScalar := scalarText(item); isScalar {
				out = append(out, model.Need{Job: name, Artifacts: truePtr()})
			}

			continue
		}

		need := model.Need{Artifacts: truePtr()}
		for _, field := range fields {
			switch field.Key {
			case "job":
				need.Job, _ = scalarText(field.Value)
			case "artifacts":
				if b := boolOf(field.Value); b != nil {
					need.Artifacts = b
				}
			case "optional":
				need.Optional, _ = boolValue(field.Value)
			case "pipeline":
				need.Pipeline, _ = scalarText(field.Value)
			case projectKey:
				need.Project, _ = scalarText(field.Value)
			case refKey:
				need.Ref, _ = scalarText(field.Value)
			case "parallel":
				if matrix, ok := t.parallelMatrixOf(field.Value); ok {
					need.Parallel = &model.NeedParallel{Matrix: matrix}
				}
			}
		}
		out = append(out, need)
	}

	return out
}

func truePtr() *bool {
	b := true

	return &b
}

func (t *typer) parallelMatrixOf(n yamlutil.Node) ([]model.MatrixEntry, bool) {
	fields, isMapping := t.files.Mapping(t.file, n)
	if !isMapping {
		return nil, false
	}
	for _, field := range fields {
		if field.Key == matrixKey {
			return matrixOf(t.fileOf(field.Value), field.Value), true
		}
	}

	return nil, false
}

func matrixOf(file string, n yamlutil.Node) []model.MatrixEntry {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		return nil
	}

	out := make([]model.MatrixEntry, 0, len(items))
	for _, item := range items {
		fields, isMapping := yamlutil.Mapping(file, item)
		if !isMapping {
			continue
		}
		entry := model.MatrixEntry{Values: make(map[string][]string, len(fields))}
		for _, field := range fields {
			if _, seen := entry.Values[field.Key]; seen {
				continue
			}
			entry.Values[field.Key] = stringsOf(field.Value)
			entry.Order = append(entry.Order, field.Key)
		}
		out = append(out, entry)
	}
	if len(out) == 0 && len(items) > 0 {
		return nil
	}

	return out
}

func parallelOf(file string, n yamlutil.Node) *model.Parallel {
	if count, ok := intOf(n); ok {
		return &model.Parallel{Count: count}
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	p := &model.Parallel{}
	for _, field := range fields {
		if field.Key == matrixKey {
			p.Matrix = matrixOf(file, field.Value)
			if p.Matrix == nil && isNull(field.Value) {
				p.Matrix = []model.MatrixEntry{}
			}
		}
	}

	return p
}

func dependenciesOf(n yamlutil.Node) *[]string {
	if _, isSequence := yamlutil.Sequence(n); !isSequence {
		return nil
	}
	deps := stringsOf(n)

	return &deps
}

func allowFailureOf(file string, n yamlutil.Node) *model.AllowFailure {
	if b, ok := boolValue(n); ok {
		return &model.AllowFailure{Allowed: b}
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	af := &model.AllowFailure{}
	for _, field := range fields {
		if field.Key == exitCodesKey {
			af.ExitCodes = intsOf(field.Value)
		}
	}

	return af
}

func retryOf(file string, n yamlutil.Node) *model.Retry {
	if count, ok := intOf(n); ok {
		return &model.Retry{Max: count}
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	r := &model.Retry{}
	for _, field := range fields {
		switch field.Key {
		case maxKey:
			r.Max = retryMaxOf(field.Value)
		case whenKey:
			r.When = stringsOf(field.Value)
		case exitCodesKey:
			r.ExitCodes = intsOf(field.Value)
		}
	}

	return r
}

func artifactsOf(file string, n yamlutil.Node) *model.Artifacts {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	a := &model.Artifacts{}
	for _, field := range fields {
		switch field.Key {
		case pathsKey:
			a.Paths = stringsOf(field.Value)
		case "exclude":
			a.Exclude = stringsOf(field.Value)
		case whenKey:
			a.When, _ = scalarText(field.Value)
		case "expire_in":
			a.ExpireIn, _ = scalarText(field.Value)
		case "expose_as":
			a.ExposeAs, _ = scalarText(field.Value)
		case nameKey:
			a.Name, _ = scalarText(field.Value)
		case "public":
			a.Public = boolOf(field.Value)
		case "access":
			a.Access, _ = scalarText(field.Value)
		case "untracked":
			a.Untracked, _ = boolValue(field.Value)
		case "reports":
			a.Reports = reportsOf(file, field.Value)
		}
	}

	return a
}

func reportFields(r *model.ArtifactReports) map[string]*[]string {
	return map[string]*[]string{
		"junit":                  &r.JUnit,
		"dotenv":                 &r.Dotenv,
		"codequality":            &r.CodeQuality,
		"sast":                   &r.Sast,
		"dast":                   &r.Dast,
		"secret_detection":       &r.SecretDetection,
		"dependency_scanning":    &r.DependencyScanning,
		"container_scanning":     &r.ContainerScanning,
		"terraform":              &r.Terraform,
		"cyclonedx":              &r.CycloneDX,
		"annotations":            &r.Annotations,
		"performance":            &r.Performance,
		"browser_performance":    &r.BrowserPerformance,
		"load_performance":       &r.LoadPerformance,
		"license_scanning":       &r.LicenseScanning,
		"metrics":                &r.Metrics,
		"lsif":                   &r.LSIF,
		"accessibility":          &r.Accessibility,
		"coverage_fuzzing":       &r.CoverageFuzzing,
		"api_fuzzing":            &r.APIFuzzing,
		"cluster_image_scanning": &r.ClusterImageScanning,
		"requirements":           &r.Requirements,
		"requirements_v2":        &r.RequirementsV2,
		"repository_xray":        &r.RepositoryXray,
		"sarif":                  &r.Sarif,
	}
}

func reportsOf(file string, n yamlutil.Node) *model.ArtifactReports {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	r := &model.ArtifactReports{}
	lists := reportFields(r)
	for _, field := range fields {
		if field.Key == "coverage_report" {
			r.CoverageReport = coverageReportOf(file, field.Value)

			continue
		}
		if list, known := lists[field.Key]; known {
			*list = stringsOf(field.Value)
		}
	}

	return r
}

func coverageReportOf(file string, n yamlutil.Node) *model.CoverageReport {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	c := &model.CoverageReport{}
	for _, field := range fields {
		switch field.Key {
		case "coverage_format":
			c.CoverageFormat, _ = scalarText(field.Value)
		case "path":
			c.Path, _ = scalarText(field.Value)
		}
	}

	return c
}

func cachesOf(file string, n yamlutil.Node) []model.Cache {
	if _, isMapping := yamlutil.Mapping(file, n); isMapping {
		return []model.Cache{cacheOf(file, n)}
	}
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		return nil
	}

	out := make([]model.Cache, 0, len(items))
	for _, item := range items {
		if _, isMapping := yamlutil.Mapping(file, item); isMapping {
			out = append(out, cacheOf(file, item))
		}
	}

	return out
}

func cacheOf(file string, n yamlutil.Node) model.Cache {
	fields, _ := yamlutil.Mapping(file, n)

	var c model.Cache
	for _, field := range fields {
		switch field.Key {
		case "key":
			c.Key = cacheKeyOf(file, field.Value)
		case pathsKey:
			c.Paths = stringsOf(field.Value)
		case "policy":
			c.Policy, _ = scalarText(field.Value)
		case "untracked":
			c.Untracked, _ = boolValue(field.Value)
		case "unprotect":
			c.Unprotect, _ = boolValue(field.Value)
		case whenKey:
			c.When, _ = scalarText(field.Value)
		case "fallback_keys":
			c.FallbackKeys = stringsOf(field.Value)
		}
	}

	return c
}

func cacheKeyOf(file string, n yamlutil.Node) *model.CacheKey {
	if isNull(n) {
		return nil
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		if name, isScalar := scalarText(n); isScalar {
			return &model.CacheKey{Name: name}
		}

		return nil
	}

	k := &model.CacheKey{}
	for _, field := range fields {
		switch field.Key {
		case filesKey:
			k.Files = stringsOf(field.Value)
		case filesCommitsKey:
			k.FilesCommits = stringsOf(field.Value)
		case prefixKey:
			k.Prefix, _ = scalarText(field.Value)
		}
	}

	return k
}

// The cross-project inputs: has no model field and is not read
func (t *typer) triggerOf(n yamlutil.Node) *model.Trigger {
	if isNull(n) {
		return nil
	}
	fields, isMapping := t.files.Mapping(t.file, n)
	if !isMapping {
		if project, isScalar := scalarText(n); isScalar {
			return &model.Trigger{Project: project}
		}

		return nil
	}

	child := false
	for _, field := range fields {
		if field.Key == "include" {
			child = true
		}
	}

	tr := &model.Trigger{}
	for _, field := range fields {
		switch field.Key {
		case "include":
			tr.Include = t.triggerIncludesOf(field.Value)
		case projectKey:
			if !child {
				tr.Project, _ = scalarText(field.Value)
			}
		case "branch":
			if !child {
				tr.Branch, _ = scalarText(field.Value)
			}
		case "strategy":
			tr.Strategy, _ = scalarText(field.Value)
		case "forward":
			tr.Forward = forwardOf(t.fileOf(field.Value), field.Value)
		}
	}

	return tr
}

func (t *typer) triggerIncludesOf(n yamlutil.Node) []model.TriggerInclude {
	if isNull(n) {
		return nil
	}
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		items = []yamlutil.Node{n}
	}

	out := make([]model.TriggerInclude, 0, len(items))
	for _, item := range items {
		if isNull(item) {
			continue
		}
		if inc, ok := t.triggerIncludeOf(item); ok {
			out = append(out, inc)
		}
	}

	return out
}

func (t *typer) triggerIncludeOf(n yamlutil.Node) (model.TriggerInclude, bool) {
	inc := model.TriggerInclude{Pos: modelPos(t.files.NodePos(t.file, n))}
	fields, isMapping := t.files.Mapping(t.file, n)
	if !isMapping {
		local, isScalar := scalarText(n)
		inc.Local = local

		return inc, isScalar
	}

	for _, field := range fields {
		switch field.Key {
		case "local":
			inc.Local, _ = scalarText(field.Value)
		case projectKey:
			inc.Project, _ = scalarText(field.Value)
		case "file":
			inc.File = stringsOf(field.Value)
		case refKey:
			inc.Ref, _ = scalarText(field.Value)
		case "remote":
			inc.Remote, _ = scalarText(field.Value)
		case "template":
			inc.Template, _ = scalarText(field.Value)
		case "component":
			inc.Component, _ = scalarText(field.Value)
		case "inputs":
			if inputs, isMap := opaqueOf(field.Value).(map[string]any); isMap {
				inc.Inputs = inputs
			}
		case rulesKey:
			inc.Rules = t.includeRulesOf(field.Value)
		case "integrity":
			inc.Integrity, _ = scalarText(field.Value)
		case "cache":
			inc.Cache = opaqueOrNil(field.Value)
		case "artifact":
			inc.Artifact, _ = scalarText(field.Value)
		case "job":
			inc.Job, _ = scalarText(field.Value)
		}
	}

	return inc, true
}

func (t *typer) includeRulesOf(n yamlutil.Node) []model.IncludeRule {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		return nil
	}

	out := make([]model.IncludeRule, 0, len(items))
	for _, item := range items {
		r, _, ok := t.rule(item)
		if !ok {
			continue
		}
		ir := model.IncludeRule{If: r.If, Changes: r.Changes, Exists: r.Exists, Pos: r.Pos}
		if r.When != nil {
			ir.When = *r.When
		}
		out = append(out, ir)
	}

	return out
}

func forwardOf(file string, n yamlutil.Node) *model.TriggerForward {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	f := &model.TriggerForward{}
	for _, field := range fields {
		switch field.Key {
		case "pipeline_variables":
			f.PipelineVariables = boolOf(field.Value)
		case "yaml_variables":
			f.YamlVariables = boolOf(field.Value)
		}
	}

	return f
}

// An unstated action stays empty: the default is the instance's to apply
func environmentOf(file string, n yamlutil.Node) *model.Environment {
	if isNull(n) {
		return nil
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		if name, isScalar := scalarText(n); isScalar {
			return &model.Environment{Name: name}
		}

		return nil
	}

	env := &model.Environment{}
	for _, field := range fields {
		switch field.Key {
		case nameKey:
			env.Name, _ = scalarText(field.Value)
		case "url":
			env.URL, _ = scalarText(field.Value)
		case "on_stop":
			env.OnStop, _ = scalarText(field.Value)
		case "action":
			env.Action, _ = scalarText(field.Value)
		case "auto_stop_in":
			env.AutoStopIn, _ = scalarText(field.Value)
		case "deployment_tier":
			env.DeploymentTier, _ = scalarText(field.Value)
		case kubeKey:
			env.Kubernetes = opaqueOrNil(field.Value)
		}
	}

	return env
}

func hooksOf(file string, n yamlutil.Node) *model.Hooks {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	h := &model.Hooks{}
	for _, field := range fields {
		if field.Key == "pre_get_sources_script" {
			h.PreGetSourcesScript = scriptOf(field.Value)
		}
	}

	return h
}

func idTokensOf(file string, n yamlutil.Node) map[string]model.IDToken {
	names, isMapping := yamlutil.Mapping(file, n)
	if !isMapping || len(names) == 0 {
		return nil
	}

	out := make(map[string]model.IDToken, len(names))
	for _, name := range names {
		var token model.IDToken
		fields, _ := yamlutil.Mapping(file, name.Value)
		for _, field := range fields {
			if field.Key == "aud" {
				token.Audience = stringsOf(field.Value)
			}
		}
		out[name.Key] = token
	}

	return out
}

func releaseOf(file string, n yamlutil.Node) *model.Release {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	r := &model.Release{}
	for _, field := range fields {
		switch field.Key {
		case "tag_name":
			r.TagName, _ = scalarText(field.Value)
		case "tag_message":
			r.TagMessage, _ = scalarText(field.Value)
		case nameKey:
			r.Name, _ = scalarText(field.Value)
		case "description":
			r.Description, _ = scalarText(field.Value)
		case refKey:
			r.Ref, _ = scalarText(field.Value)
		case "milestones":
			r.Milestones = stringsOf(field.Value)
		case "released_at":
			r.ReleasedAt, _ = scalarText(field.Value)
		case "assets":
			r.Assets = assetsOf(file, field.Value)
		}
	}

	return r
}

func assetsOf(file string, n yamlutil.Node) *model.ReleaseAssets {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	a := &model.ReleaseAssets{}
	for _, field := range fields {
		if field.Key != "links" {
			continue
		}
		items, _ := yamlutil.Sequence(field.Value)
		for _, item := range items {
			linkFields, isLink := yamlutil.Mapping(file, item)
			if !isLink {
				continue
			}
			var link model.ReleaseLink
			for _, lf := range linkFields {
				switch lf.Key {
				case nameKey:
					link.Name, _ = scalarText(lf.Value)
				case "url":
					link.URL, _ = scalarText(lf.Value)
				case "filepath":
					link.Filepath, _ = scalarText(lf.Value)
				case "link_type":
					link.LinkType, _ = scalarText(lf.Value)
				}
			}
			a.Links = append(a.Links, link)
		}
	}

	return a
}

func pagesOf(file string, n yamlutil.Node) *model.Pages {
	if b := boolOf(n); b != nil {
		return &model.Pages{Enabled: b}
	}
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	p := &model.Pages{}
	for _, field := range fields {
		switch field.Key {
		case "publish":
			p.Publish, _ = scalarText(field.Value)
		case "path_prefix":
			p.PathPrefix, _ = scalarText(field.Value)
		case "expire_in":
			p.ExpireIn, _ = scalarText(field.Value)
		}
	}

	return p
}

func secretsOf(file string, n yamlutil.Node) map[string]model.Secret {
	names, isMapping := yamlutil.Mapping(file, n)
	if !isMapping || len(names) == 0 {
		return nil
	}

	out := make(map[string]model.Secret, len(names))
	for _, name := range names {
		s := model.Secret{Name: name.Key}
		fields, _ := yamlutil.Mapping(file, name.Value)
		for _, field := range fields {
			switch field.Key {
			case "vault":
				s.Vault = opaqueOrNil(field.Value)
			case "file":
				s.File = boolOf(field.Value)
			case "token":
				s.Token, _ = scalarText(field.Value)
			case "azure_key_vault":
				s.AzureKeyVault = opaqueOrNil(field.Value)
			case "gcp_secret_manager":
				s.GCPSecretManager = opaqueOrNil(field.Value)
			case "gitlab_secrets_manager":
				s.GitLabSecretsManager = opaqueOrNil(field.Value)
			case "aws_secrets_manager":
				s.AWSSecretsManager = opaqueOrNil(field.Value)
			}
		}
		out[name.Key] = s
	}

	return out
}

func dastOf(file string, n yamlutil.Node) *model.DastConfiguration {
	fields, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		return nil
	}

	d := &model.DastConfiguration{}
	for _, field := range fields {
		switch field.Key {
		case "site_profile":
			d.SiteProfile, _ = scalarText(field.Value)
		case "scanner_profile":
			d.ScannerProfile, _ = scalarText(field.Value)
		}
	}

	return d
}
