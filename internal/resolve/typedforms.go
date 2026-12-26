package resolve

import (
	"math/big"
	"slices"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	textExistsForm      = "should be a string, an array of strings, or a hash"
	textExistsItems     = "config " + textArrayOfStrings
	textMissingKeys     = "config missing required keys: "
	textUnsupportedType = "has an unsupported type"
	textInvalidTypes    = "config uses invalid types: "
	textVariableValue   = "variable definition must be either a string or a hash"
	textEnvironmentName = "name can contain only letters, digits, '-', '_', '/', '$', '{', '}', '.', and spaces, but it cannot start or end with '/'"
	crossDependency     = "cross_dependency"
	environmentKey      = "environment"
	needElement         = "need"
	jobNeedKey          = "job"
	textEnvironmentForm = textImageForm
	textHashOrBoolean   = "should be a hash or a boolean value"
	allowFailureAttr    = "allow failure"
	textOutsidePages    = "can only be used within a `pages` job"
	pagesKey            = "pages"
)

func existsEntry(k *schema.Key) bool {
	switch k.Path {
	case schema.SectionJob + "." + rulesKey + "." + existsKey,
		schema.SectionTop + "." + workflowKey + "." + rulesKey + "." + existsKey,
		schema.SectionJob + "." + triggerKey + ".include." + rulesKey + "." + existsKey:
		return true
	}

	return false
}

func existsDefects(v any) []string {
	switch v := v.(type) {
	case nil, string:
		return nil
	case []any:
		if stringItems(v) {
			return nil
		}

		return []string{textExistsItems}
	case map[string]any:
		if len(v) == 0 {
			return nil
		}
		var missing []string
		if _, has := v[pathsKey]; !has {
			missing = append(missing, textMissingKeys+pathsKey)
		}
		_, hasRef := v[refKey]
		if _, hasProject := v[projectKey]; hasRef && !hasProject {
			missing = append(missing, textMissingKeys+projectKey)
		}

		return missing
	}

	return []string{textExistsForm}
}

func (t *typer) exists(entry yamlutil.Entry, k *schema.Key, here string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok {
		return true
	}
	defects := existsDefects(v)
	for _, defect := range defects {
		t.diags.Add(errs.New(structureCheck(k.Path), position(entry.Pos), serverText(here, defect)))
	}

	return !slices.Contains(defects, textExistsForm) && !slices.Contains(defects, textExistsItems)
}

func ruleNeedsEntry(k *schema.Key) bool {
	return k.Path == schema.SectionJob+"."+rulesKey+"."+needsKey
}

func jobNeedsEntry(k *schema.Key) bool {
	return k.Path == schema.SectionJob+"."+needsKey
}

type needKeys struct {
	job, project, ref, pipeline bool
}

func needKeysOf(fields []yamlutil.Entry) needKeys {
	_, job := writes(fields, jobNeedKey)
	_, project := writes(fields, projectKey)
	_, ref := writes(fields, refKey)
	_, pipeline := writes(fields, pipelineKey)

	return needKeys{job: job, project: project, ref: ref, pipeline: pipeline}
}

func modelNeedKeys(n model.Need) needKeys {
	return needKeys{job: n.Job != "", project: n.Project != "", ref: n.Ref != "", pipeline: n.Pipeline != ""}
}

type needStrategy uint8

const (
	needSamePipeline needStrategy = iota
	needCrossPipeline
	needUpstream
	needCrossProject
)

// The first matching strategy of the EE Need entry: CE's JobHash and CrossPipelineDependency, then BridgeHash and CrossProjectDependency
func (k needKeys) strategy() needStrategy {
	switch {
	case k.job && !k.project && !k.ref && !k.pipeline:
		return needSamePipeline
	case k.job && k.pipeline && !k.project:
		return needCrossPipeline
	case !k.job && !k.project:
		return needUpstream
	}

	return needCrossProject
}

type needVerdict uint8

const (
	needAccepted needVerdict = iota
	needUnsupported
	needCrossDependency
)

// A form both editions refuse is refused; a form only EE accepts passes, the CE instance's refusal of it is a known difference
func (k needKeys) jobVerdict(bridge bool) needVerdict {
	switch k.strategy() {
	case needUpstream:
		if !bridge || !k.pipeline {
			return needUnsupported
		}
	case needCrossProject:
		if bridge || !k.project || !k.job || !k.ref {
			return needUnsupported
		}
	case needCrossPipeline:
		if bridge {
			return needCrossDependency
		}
	case needSamePipeline:
	}

	return needAccepted
}

func (k needKeys) ruleVerdict() needVerdict {
	switch k.strategy() {
	case needUpstream, needCrossProject:
		return needUnsupported
	case needCrossPipeline:
		return needCrossDependency
	case needSamePipeline:
	}

	return needAccepted
}

func (t *typer) ruleNeeds(entry yamlutil.Entry, here string) bool {
	return t.needForms(entry, here, needKeys.ruleVerdict)
}

func (t *typer) jobNeeds(entry yamlutil.Entry, here string) bool {
	bridge := t.bridge

	return t.needForms(entry, here, func(k needKeys) needVerdict { return k.jobVerdict(bridge) })
}

func (t *typer) needForms(entry yamlutil.Entry, here string, verdict func(needKeys) needVerdict) bool {
	items, isSeq := yamlutil.Sequence(entry.Value)
	if !isSeq {
		return true
	}

	cross := false
	var unsupported []yamlutil.Node
	for _, item := range items {
		fields, isMapping := t.files.Mapping(t.file, item)
		if !isMapping {
			continue
		}
		switch verdict(needKeysOf(fields)) {
		case needUnsupported:
			unsupported = append(unsupported, item)
		case needCrossDependency:
			cross = true
		case needAccepted:
		}
	}

	if cross {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(here, textInvalidTypes+crossDependency)))
	}
	for _, item := range unsupported {
		t.diags.Add(errs.New(checkSchema, position(t.files.NodePos(t.file, item)),
			serverText(locate(here, needElement), textUnsupportedType)))
	}

	return !cross && len(unsupported) == 0
}

func (t *typer) upstreamNeed(fields []yamlutil.Entry) bool {
	needs, written := writes(fields, needsKey)
	if !written {
		return false
	}
	items, _ := yamlutil.Sequence(needs.Value)
	for _, item := range items {
		entries, isMapping := t.files.Mapping(t.file, item)
		if !isMapping {
			continue
		}
		if keys := needKeysOf(entries); keys.strategy() == needUpstream && keys.jobVerdict(true) == needAccepted {
			return true
		}
	}

	return false
}

func (t *typer) variableValue(name yamlutil.Entry, k *schema.Key) {
	if t.handedVariable(name, k) {
		return
	}
	if _, isSeq := yamlutil.Sequence(name.Value); !isSeq {
		return
	}

	t.diags.Add(errs.New(checkSchema, position(name.Pos), textVariableValue))
}

func environmentEntry(k *schema.Key) bool {
	return k.Path == schema.SectionJob+"."+environmentKey
}

func (t *typer) environment(entry yamlutil.Entry, here string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}

	switch v := v.(type) {
	case string:
		return true
	case map[string]any:
		switch v[nameAttr].(type) {
		case bool, int, int64, uint64, *big.Int, float64:
			t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(here, textEnvironmentName)))

			return false
		}

		return true
	}

	t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(here, textEnvironmentForm)))

	return false
}

func (t *typer) publishOutsidePages(name string, fields []yamlutil.Entry, loc string) {
	publish, written := writes(fields, publishKey)
	if !written || railsBlank(publish.Value) || pagesJob(name, fields) {
		return
	}

	defer t.labelled(publishKey)()
	t.diags.Add(errs.New(checkSchema, position(publish.Pos), entryText(loc, publishKey, textOutsidePages)))
}

// Entry::Job#pages_job?
func pagesJob(name string, fields []yamlutil.Entry) bool {
	pages, written := writes(fields, pagesKey)
	if !written {
		return name == pagesKey
	}
	if !railsBlank(pages.Value) {
		return true
	}
	enabled, isBool := boolValue(pages.Value)

	return name == pagesKey && (enabled || !isBool)
}

func jobAllowFailureEntry(k *schema.Key) bool {
	return k.Path == schema.SectionJob+"."+allowFailureKey
}

func (t *typer) jobAllowFailure(entry yamlutil.Entry, loc string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if t.bridge || !ok || v == nil {
		return true
	}

	switch v.(type) {
	case bool, map[string]any:
		return true
	}

	t.diags.Add(errs.New(checkSchema, position(entry.Pos), entryText(loc, allowFailureAttr, textHashOrBoolean)))

	return false
}
