package resolve

import (
	"slices"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	scriptKey       = "script"
	runKey          = "run"
	triggerKey      = "trigger"
	pipelineKey     = "pipeline"
	beforeScriptKey = "before_script"
	afterScriptKey  = "after_script"
)

func bridgeOf(fields []yamlutil.Entry) bool {
	_, script := writes(fields, scriptKey)
	_, run := writes(fields, runKey)
	_, trigger := writes(fields, triggerKey)
	_, needs := writes(fields, needsKey)

	return !script && !run && (trigger || needs)
}

func (t *typer) exclusive(fields []yamlutil.Entry, loc string, at yamlutil.Pos) []yamlutil.Entry {
	_, script := writes(fields, scriptKey)
	_, run := writes(fields, runKey)
	_, trigger := writes(fields, triggerKey)

	if script && trigger {
		t.together(fields, loc, at, scriptKey, triggerKey)
	}
	if run && trigger {
		t.together(fields, loc, at, runKey, triggerKey)
	}
	if (script || run) && trigger {
		t.foreign = triggerKey

		return without(fields, triggerKey)
	}

	return fields
}

func (t *typer) exclusiveAfter(fields []yamlutil.Entry, job, loc string, at yamlutil.Pos) {
	t.foreign = ""

	if _, run := writes(fields, runKey); !run {
		return
	}
	for _, key := range []string{scriptKey, beforeScriptKey, afterScriptKey} {
		if _, written := writes(fields, key); written && !t.handedToJob(job, key) {
			t.together(fields, loc, at, key, runKey)
		}
	}
}

func (t *typer) together(fields []yamlutil.Entry, loc string, at yamlutil.Pos, one, other string) {
	defer t.labelled(one + ", " + other)()

	first, second := one, other
	if slices.IndexFunc(fields, keyed(other)) < slices.IndexFunc(fields, keyed(one)) {
		first, second = other, one
	}
	t.diags.Add(errs.New(checkScript, position(at), serverText(loc, textTogether+first+", "+second)))
}

func keyed(key string) func(yamlutil.Entry) bool {
	return func(field yamlutil.Entry) bool { return field.Key == key }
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
