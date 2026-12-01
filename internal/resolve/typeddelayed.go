package resolve

import (
	"strings"
	"unicode"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	startInAttr          = "start in"
	textDelayedMustBlank = "must be blank"
	textDelayedPresence  = "can't be blank"
	textDelayedRuleKey   = "config contains disallowed keys: " + startInKey
	ruleElement          = "rule"
)

func (t *typer) delayed(fields []yamlutil.Entry, loc string) {
	if t.asTemplate {
		return
	}

	if !bridgeJob(fields) {
		t.jobDelayed(fields, loc)
	}
}

func bridgeJob(fields []yamlutil.Entry) bool {
	_, script := writes(fields, scriptKey)
	_, run := writes(fields, runKey)
	_, trigger := writes(fields, triggerKey)

	return trigger && !script && !run
}

func (t *typer) delayedRules(k *schema.Key) bool {
	if t.asTemplate {
		return false
	}
	switch k.Path {
	case schema.SectionJob + "." + rulesKey, schema.SectionTop + "." + workflowKey + "." + rulesKey:
		return true
	default:
		return false
	}
}

func (t *typer) jobDelayed(fields []yamlutil.Entry, loc string) {
	whenField, delayed := delayedWhen(fields)
	startIn, hasStartIn := writes(fields, startInKey)
	present := hasStartIn && !blankStartIn(startIn.Value)
	_, hasRules := writes(fields, rulesKey)

	if delayed && !present {
		t.durationRefused(whenField, loc)
	}
	if delayed && present {
		t.startIn(startIn, loc)
	}
	if present && (hasRules || !delayed) {
		t.diags.Add(errs.New(checkDelayed, position(startIn.Pos), entryText(loc, startInAttr, textDelayedMustBlank)))
	}
}

// Workflow rules validate start_in: as job rules do, and a rule does not inherit the job's: ADR-0199
func (t *typer) ruleDelayed(fields []yamlutil.Entry, loc string) {
	whenField, delayed := delayedWhen(fields)
	startIn, hasStartIn := writes(fields, startInKey)

	if !delayed && hasStartIn {
		t.diags.Add(errs.New(checkDelayed, position(startIn.Pos), serverText(loc, textDelayedRuleKey)))
	}
	if delayed && (!hasStartIn || blankStartIn(startIn.Value)) {
		t.diags.Add(errs.New(checkDelayed, position(whenField.Pos), entryText(loc, startInAttr, textDelayedPresence)))
		t.durationRefused(whenField, loc)
	}
	if delayed && hasStartIn && !blankStartIn(startIn.Value) {
		t.startIn(startIn, loc)
	}
}

func (t *typer) durationRefused(whenField yamlutil.Entry, loc string) {
	at := position(whenField.Pos)
	t.diags.Add(errs.New(checkDelayed, at, entryText(loc, startInAttr, textDuration)))
	t.diags.Add(errs.New(checkDelayed, at, entryText(loc, startInAttr, textDurationLimit)))
}

func delayedWhen(fields []yamlutil.Entry) (yamlutil.Entry, bool) {
	field, written := writes(fields, whenKey)
	if !written {
		return field, false
	}
	text, _ := scalarText(field.Value)

	return field, model.When(text) == model.WhenDelayed
}

// Apart from blank: a whitespace-only text is unmeasured for a hidden job
func blankStartIn(n yamlutil.Node) bool {
	if blank(n) {
		return true
	}
	v, ok := yamlutil.Value(n)
	if !ok {
		return false
	}
	text, isString := v.(string)

	return isString && strings.TrimFunc(text, unicode.IsSpace) == ""
}
