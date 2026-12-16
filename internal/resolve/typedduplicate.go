package resolve

import (
	"fmt"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const textDuplicatePipelines = "may allow multiple pipelines to run for a single action due to `rules:when` clause " +
	"with no `workflow:rules` - read more: " +
	"https://docs.gitlab.com/ee/ci/jobs/job_troubleshooting.html#job-may-allow-multiple-pipelines-to-run-for-a-single-action-warning"

const serverWarningLimit = 25

const hintWarningLimit = "GitLab lists at most %d of these warnings for a configuration; %s"

type loneWhen struct {
	job   string
	rules int
	at    yamlutil.Pos
}

func (t *typer) recordLoneWhen(name string, node int, fields []yamlutil.Entry) {
	rules, written := writes(fields, rulesKey)
	if !written {
		return
	}
	last, found := lastRule(rules.Value)
	if !found || !t.isLoneWhen(last) {
		return
	}
	t.loneWhens = append(t.loneWhens, loneWhen{
		job:   name,
		rules: t.entries.child(node, rulesKey),
		at:    t.files.NodePos(t.file, last),
	})
}

func lastRule(n yamlutil.Node) (yamlutil.Node, bool) {
	items, isSequence := yamlutil.Sequence(n)
	if !isSequence {
		return nil, false
	}
	for i := len(items) - 1; i >= 0; i-- {
		if _, nested := yamlutil.Sequence(items[i]); !nested {
			return items[i], true
		}
		if last, found := lastRule(items[i]); found {
			return last, true
		}
	}

	return nil, false
}

func (t *typer) isLoneWhen(rule yamlutil.Node) bool {
	fields, isMapping := t.files.Mapping(t.file, rule)
	if !isMapping {
		return false
	}
	var set []yamlutil.Entry
	for _, field := range fields {
		if !isNull(field.Value) {
			set = append(set, field)
		}
	}
	if len(set) != 1 || set[0].Key != whenKey {
		return false
	}
	text, _ := scalarText(set[0].Value)

	return model.When(text) != model.WhenNever
}

func (t *typer) duplicatePipelines() errs.List {
	refused := t.diags.refusals(t.entries)
	var listed []loneWhen
	for _, c := range t.loneWhens {
		if t.diags.failsWithin(t.entries, c.rules) {
			continue
		}
		if silenced(t.entries, refused, c.rules) {
			continue
		}
		listed = append(listed, c)
	}

	var out errs.List
	for i, c := range listed {
		if i == serverWarningLimit {
			break
		}
		w := errs.New(checkDuplicatePipelines, position(c.at), locate("jobs", c.job)+" "+textDuplicatePipelines)
		if more := len(listed) - serverWarningLimit; i == serverWarningLimit-1 && more > 0 {
			w = w.WithHint(fmt.Sprintf(hintWarningLimit, serverWarningLimit, notListed(more)))
		}
		out.Add(w)
	}

	return out
}

func notListed(more int) string {
	if more == 1 {
		return "1 more job is not listed"
	}

	return fmt.Sprintf("%d more jobs are not listed", more)
}
