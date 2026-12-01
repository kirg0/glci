package resolve

import (
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	scriptKey   = "script"
	runKey      = "run"
	triggerKey  = "trigger"
	pipelineKey = "pipeline"
)

// A needs: naming a pipeline: is left out: what the server says of it is not taken
func bridgeByNeeds(file string, fields []yamlutil.Entry) bool {
	needs, written := writes(fields, needsKey)
	if !written {
		return false
	}

	return !needsPipeline(file, needs.Value)
}

func needsPipeline(file string, n yamlutil.Node) bool {
	if entries, isMapping := yamlutil.Mapping(file, n); isMapping {
		_, named := writes(entries, pipelineKey)

		return named
	}

	items, _ := yamlutil.Sequence(n)
	for _, item := range items {
		entries, isMapping := yamlutil.Mapping(file, item)
		if !isMapping {
			continue
		}
		if _, named := writes(entries, pipelineKey); named {
			return true
		}
	}

	return false
}

func (t *typer) exclusive(fields []yamlutil.Entry, loc string, at yamlutil.Pos) []yamlutil.Entry {
	_, script := writes(fields, scriptKey)
	_, run := writes(fields, runKey)
	_, trigger := writes(fields, triggerKey)

	if script && trigger {
		t.together(loc, at, scriptKey, triggerKey)
	}
	if run && trigger {
		t.together(loc, at, runKey, triggerKey)
	}
	if (script || run) && trigger {
		t.foreign = triggerKey

		return without(fields, triggerKey)
	}

	return fields
}

func (t *typer) exclusiveAfter(fields []yamlutil.Entry, loc string, at yamlutil.Pos) {
	t.foreign = ""

	_, script := writes(fields, scriptKey)
	_, run := writes(fields, runKey)
	if script && run {
		t.together(loc, at, scriptKey, runKey)
	}
}

func (t *typer) together(loc string, at yamlutil.Pos, first, second string) {
	t.diags.Add(errs.New(checkScript, position(at), serverText(loc, textTogether+first+", "+second)))
}

func writes(fields []yamlutil.Entry, key string) (yamlutil.Entry, bool) {
	for _, field := range fields {
		if field.Key == key {
			return field, true
		}
	}

	return yamlutil.Entry{}, false
}

func without(fields []yamlutil.Entry, key string) []yamlutil.Entry {
	out := make([]yamlutil.Entry, 0, len(fields))
	for _, field := range fields {
		if field.Key != key {
			out = append(out, field)
		}
	}

	return out
}
