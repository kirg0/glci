package resolve

import (
	"regexp"
	"time"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	checkDuration     = "cfg.duration"
	textDuration      = "should be a duration"
	textDurationLimit = "should not exceed the limit"
	expireInAttr      = "expire in"
	autoStopInAttr    = "auto stop in"
	timeoutKey        = "timeout"
	expireInKey       = "expire_in"
)

const (
	// ActiveSupport 1.month, not 30 days: testdata/typed/duration/14, 15
	timeoutLimit = 2629746 * time.Second
	startInLimit = secondsPerWeek * time.Second
)

type durationRule struct {
	limit    time.Duration
	never    bool
	variable bool
}

func (t *typer) startIn(field yamlutil.Entry, loc string) {
	t.duration(field, durationRule{limit: startInLimit}, func(text string) string {
		return entryText(loc, startInAttr, text)
	})
}

func (t *typer) durationKey(entry yamlutil.Entry, k *schema.Key, loc, here string) {
	if k.Path == schema.SectionJob+".environment.auto_stop_in" {
		t.autoStopIn(entry, loc)

		return
	}
	if t.asTemplate || t.bridge {
		return
	}

	switch k.Path {
	case schema.SectionJob + "." + timeoutKey, schema.SectionTop + "." + defaultKey + "." + timeoutKey:
		t.duration(entry, durationRule{limit: timeoutLimit}, func(text string) string {
			return serverText(here, "config "+text)
		})
	case schema.SectionJob + ".artifacts." + expireInKey, schema.SectionTop + "." + defaultKey + ".artifacts." + expireInKey:
		t.duration(entry, durationRule{never: true}, func(text string) string {
			return entryText(loc, expireInAttr, text)
		})
	case schema.SectionJob + ".pages." + expireInKey:
		t.duration(entry, durationRule{never: true, variable: true}, func(text string) string {
			return entryText(loc, expireInAttr, text)
		})
	}
}

func (t *typer) duration(field yamlutil.Entry, rule durationRule, say func(string) string) {
	v, ok := yamlutil.Value(field.Value)
	if !ok || v == nil {
		return
	}
	if rule.variable && containsVariable(toS(v)) {
		return
	}

	var d time.Duration
	parsed := false
	if text, isString := v.(string); isString {
		var never bool
		d, never, parsed = ArtifactExpiry(text)
		if never && rule.never {
			return
		}
		parsed = parsed && !never
	}

	at := position(field.Pos)
	if !parsed {
		t.diags.Add(errs.New(checkDuration, at, say(textDuration)))
	}
	if rule.limit > 0 && (!parsed || d > rule.limit) {
		t.diags.Add(errs.New(checkDuration, at, say(textDurationLimit)))
	}
}

func (t *typer) autoStopIn(entry yamlutil.Entry, loc string) {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return
	}
	if _, isString := v.(string); isString {
		return
	}
	t.diags.Add(errs.New(checkSchema, position(entry.Pos), entryText(loc, autoStopInAttr, textString)))
}

var variableReference = regexp.MustCompile(`\$[a-zA-Z_][a-zA-Z0-9_]*|\$\{[a-zA-Z_][a-zA-Z0-9_]*\}|%[a-zA-Z_][a-zA-Z0-9_]*%`)

func containsVariable(text string) bool {
	return variableReference.MatchString(text)
}
