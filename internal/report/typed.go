package report

import (
	"errors"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

type pipelineKey struct {
	Key   string
	Build func(*model.Pipeline) yamlutil.Node
}

func pipelineKeys() []pipelineKey {
	return []pipelineKey{
		{Key: "stages", Build: func(p *model.Pipeline) yamlutil.Node {
			return stringsNode(p.Stages, yamlutil.Pos{})
		}},
		{Key: "variables", Build: func(p *model.Pipeline) yamlutil.Node {
			return variablesNode(p.Variables)
		}},
		{Key: "jobs", Build: jobsNode},
	}
}

type jobKey struct {
	Key   string
	Build func(*model.Job) yamlutil.Node
}

func jobKeys() []jobKey {
	return []jobKey{
		{Key: "stage", Build: func(j *model.Job) yamlutil.Node { return textNode(j.Stage, jobAt(j)) }},
		{Key: "script", Build: func(j *model.Job) yamlutil.Node { return stringsNode(j.Script, jobAt(j)) }},
		{Key: "run", Build: func(j *model.Job) yamlutil.Node { return opaquesNode(j.Run, jobAt(j)) }},
		{Key: "image", Build: func(j *model.Job) yamlutil.Node { return imageNode(j.Image, jobAt(j)) }},
		{Key: "services", Build: func(j *model.Job) yamlutil.Node { return servicesNode(j.Services, jobAt(j)) }},
		{Key: "before_script", Build: func(j *model.Job) yamlutil.Node { return stringsNode(j.BeforeScript, jobAt(j)) }},
		{Key: "after_script", Build: func(j *model.Job) yamlutil.Node { return stringsNode(j.AfterScript, jobAt(j)) }},
		{Key: "variables", Build: func(j *model.Job) yamlutil.Node { return variablesNode(j.Variables) }},
		{Key: "rules", Build: func(j *model.Job) yamlutil.Node { return rulesNode(j.Rules, jobAt(j)) }},
		{Key: "only", Build: func(j *model.Job) yamlutil.Node { return filterNode(j.Only, jobAt(j)) }},
		{Key: "except", Build: func(j *model.Job) yamlutil.Node { return filterNode(j.Except, jobAt(j)) }},
		{Key: "needs", Build: func(j *model.Job) yamlutil.Node { return needsNode(j.Needs, jobAt(j)) }},
		{Key: "dependencies", Build: func(j *model.Job) yamlutil.Node { return dependenciesNode(j.Dependencies, jobAt(j)) }},
		{Key: "artifacts", Build: func(j *model.Job) yamlutil.Node { return artifactsNode(j.Artifacts, jobAt(j)) }},
		{Key: "cache", Build: func(j *model.Job) yamlutil.Node { return cachesNode(j.Cache, jobAt(j)) }},
		{Key: "when", Build: func(j *model.Job) yamlutil.Node { return textNode(string(j.When), jobAt(j)) }},
		{Key: "start_in", Build: func(j *model.Job) yamlutil.Node { return durationNode(j.StartIn, jobAt(j)) }},
		{Key: "allow_failure", Build: func(j *model.Job) yamlutil.Node { return allowFailureNode(j.AllowFailure, jobAt(j)) }},
		{Key: "retry", Build: func(j *model.Job) yamlutil.Node { return retryNode(j.Retry, jobAt(j)) }},
		{Key: "timeout", Build: func(j *model.Job) yamlutil.Node { return durationNode(j.Timeout, jobAt(j)) }},
		{Key: "parallel", Build: func(j *model.Job) yamlutil.Node { return parallelNode(j.Parallel, jobAt(j)) }},
		{Key: "trigger", Build: func(j *model.Job) yamlutil.Node { return triggerNode(j.Trigger, jobAt(j)) }},
		{Key: "environment", Build: func(j *model.Job) yamlutil.Node { return environmentNode(j.Environment, jobAt(j)) }},
		{Key: "coverage", Build: func(j *model.Job) yamlutil.Node { return textNode(j.Coverage, jobAt(j)) }},
		{Key: "tags", Build: func(j *model.Job) yamlutil.Node { return stringsNode(j.Tags, jobAt(j)) }},
		{Key: "resource_group", Build: func(j *model.Job) yamlutil.Node { return textNode(j.ResourceGroup, jobAt(j)) }},
		{Key: "interruptible", Build: func(j *model.Job) yamlutil.Node { return boolPtrNode(j.Interruptible, jobAt(j)) }},
		{Key: "extends", Build: func(j *model.Job) yamlutil.Node { return stringsNode(j.Extends, jobAt(j)) }},
		{Key: "inherit", Build: func(j *model.Job) yamlutil.Node { return inheritNode(j.Inherit, jobAt(j)) }},
		{Key: "hooks", Build: func(j *model.Job) yamlutil.Node { return hooksNode(j.Hooks, jobAt(j)) }},
		{Key: "identity", Build: func(j *model.Job) yamlutil.Node { return textNode(j.Identity, jobAt(j)) }},
		{Key: "id_tokens", Build: func(j *model.Job) yamlutil.Node { return idTokensNode(j.IDTokens, jobAt(j)) }},
		{Key: "release", Build: func(j *model.Job) yamlutil.Node { return releaseNode(j.Release, jobAt(j)) }},
		{Key: "pages", Build: func(j *model.Job) yamlutil.Node { return pagesNode(j.Pages, jobAt(j)) }},
		{Key: "publish", Build: func(j *model.Job) yamlutil.Node { return textNode(j.Publish, jobAt(j)) }},
		{Key: "secrets", Build: func(j *model.Job) yamlutil.Node { return secretsNode(j.Secrets, jobAt(j)) }},
		{Key: "dast_configuration", Build: func(j *model.Job) yamlutil.Node {
			return dastNode(j.DastConfiguration, jobAt(j))
		}},
		{Key: "manual_confirmation", Build: func(j *model.Job) yamlutil.Node {
			return textNode(j.ManualConfirmation, jobAt(j))
		}},
	}
}

func jobAt(j *model.Job) yamlutil.Pos { return posOf(j.Pos) }

func Typed(pipe *model.Pipeline) ([]byte, error) {
	if pipe == nil {
		return nil, errors.New("cannot render the typed form: there is no model")
	}

	entries := make([]yamlutil.Entry, 0, len(pipelineKeys()))
	for _, key := range pipelineKeys() {
		node := key.Build(pipe)
		if node == nil {
			continue
		}
		entries = append(entries, yamlutil.Entry{Key: key.Key, Value: node})
	}

	return yamlutil.Render(yamlutil.MappingNode(entries, yamlutil.Pos{}))
}

func TypedJob(job *model.Job) (string, error) {
	if job == nil {
		return "", errors.New("cannot render the typed form: there is no job")
	}
	doc, err := yamlutil.Render(jobNode(job))
	if err != nil {
		return "", err
	}

	return string(doc), nil
}

func jobsNode(pipe *model.Pipeline) yamlutil.Node {
	entries := make([]yamlutil.Entry, 0, len(pipe.Order))
	for _, name := range pipe.Order {
		job, ok := pipe.Jobs[name]
		if !ok || job == nil {
			continue
		}
		entries = append(entries, yamlutil.Entry{
			Key:   name,
			Pos:   posOf(job.Pos),
			Value: jobNode(job),
		})
	}
	if len(entries) == 0 {
		return nil
	}

	return yamlutil.MappingNode(entries, yamlutil.Pos{})
}

func jobNode(job *model.Job) yamlutil.Node {
	at := posOf(job.Pos)

	entries := make([]yamlutil.Entry, 0, len(jobKeys()))
	for _, key := range jobKeys() {
		node := key.Build(job)
		if node == nil {
			continue
		}
		entries = append(entries, yamlutil.Entry{Key: key.Key, Pos: at, Value: node})
	}

	return yamlutil.MappingNode(entries, at)
}

func variablesNode(vars model.Variables) yamlutil.Node {
	entries := make([]yamlutil.Entry, 0, len(vars.Order))
	for _, name := range vars.Order {
		v, ok := vars.Values[name]
		if !ok {
			continue
		}
		entries = append(entries, yamlutil.Entry{
			Key:   name,
			Pos:   posOf(v.Pos),
			Value: variableNode(v),
		})
	}
	if len(entries) == 0 {
		return nil
	}

	return yamlutil.MappingNode(entries, yamlutil.Pos{})
}

func variableNode(v model.Variable) yamlutil.Node {
	at := posOf(v.Pos)
	value := yamlutil.StringNode(v.Value, at)
	if v.Description == "" && v.Expand == nil && len(v.Options) == 0 {
		return value
	}

	entries := []yamlutil.Entry{{Key: "value", Pos: at, Value: value}}
	if v.Description != "" {
		entries = append(entries, yamlutil.Entry{
			Key: "description", Pos: at, Value: yamlutil.StringNode(v.Description, at),
		})
	}
	if v.Expand != nil {
		entries = append(entries, yamlutil.Entry{
			Key: "expand", Pos: at, Value: yamlutil.BoolNode(*v.Expand, at),
		})
	}
	if options := stringsNode(v.Options, at); options != nil {
		entries = append(entries, yamlutil.Entry{Key: "options", Pos: at, Value: options})
	}

	return yamlutil.MappingNode(entries, at)
}

func stringsNode(items []string, at yamlutil.Pos) yamlutil.Node {
	if len(items) == 0 {
		return nil
	}

	nodes := make([]yamlutil.Node, 0, len(items))
	for _, item := range items {
		nodes = append(nodes, yamlutil.StringNode(item, at))
	}

	return yamlutil.SequenceNode(nodes, at)
}

func posOf(p model.Position) yamlutil.Pos {
	return yamlutil.Pos{File: p.File, Line: p.Line, Col: p.Col}
}
