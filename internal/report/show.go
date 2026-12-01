package report

import (
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/vars"
)

func (p *Plain) jobShown(j events.JobShown) {
	if p.shown > 0 {
		p.write(p.out, "")
	}
	p.shown++
	for _, line := range shownLines(j) {
		p.write(p.out, line)
	}
}

func shownLines(j events.JobShown) []string {
	status := "created"
	if !j.Included {
		status = "not created"
	}
	needs := "-"
	if len(j.Needs) > 0 {
		needs = strings.Join(j.Needs, ", ")
	}

	out := []string{
		"job: " + EscapeControl(j.Name),
		"stage: " + EscapeControl(j.Stage),
		"status: " + status,
		"when: " + EscapeControl(j.When),
		"allow_failure: " + allowFailure(j),
		"needs: " + EscapeControl(needs),
	}
	if j.StartIn != "" {
		out = append(out, "start_in: "+EscapeControl(j.StartIn))
	}
	if j.Interruptible != nil {
		out = append(out, "interruptible: "+strconv.FormatBool(*j.Interruptible))
	}
	if j.Error != "" {
		out = append(out, "error: "+EscapeControl(j.Error))
	}

	out = append(out, "", "config:")
	for _, line := range strings.Split(strings.TrimRight(j.Config, "\n"), "\n") {
		if line == "" {
			out = append(out, "")

			continue
		}
		out = append(out, "  "+EscapeControl(line))
	}

	out = append(out, "", "rules:")

	return append(out, DecisionLines(j)...)
}

func allowFailure(j events.JobShown) string {
	text := strconv.FormatBool(j.AllowFailure)
	if len(j.AllowFailureExitCodes) == 0 {
		return text
	}
	codes := make([]string, 0, len(j.AllowFailureExitCodes))
	for _, c := range j.AllowFailureExitCodes {
		codes = append(codes, strconv.Itoa(c))
	}

	return text + " (exit_codes: " + strings.Join(codes, ", ") + ")"
}

func DecisionLines(j events.JobShown) []string {
	d := j.RuleDecision
	switch d.Kind {
	case events.DecisionRules:
		return ruleLines(j)
	case events.DecisionOnlyExcept:
		return policyLines(d.Policy)
	default:
		return []string{"  no rules, only or except: default policy"}
	}
}

func ruleLines(j events.JobShown) []string {
	d := j.RuleDecision
	var out []string
	for _, r := range d.Rules {
		mark, verdict := "  ", "not evaluated"
		switch {
		case r.Evaluated && d.Matched && d.Index == r.Index:
			mark, verdict = "* ", "matched"
		case r.Evaluated:
			verdict = "false"
		}
		condition := r.Condition
		if condition == "" {
			condition = "-"
		}
		line := mark + "#" + strconv.Itoa(r.Index+1) + " " + verdict + " " + EscapeControl(condition)
		if verdict == "matched" && j.When == "never" {
			line += " (when: never)"
		}
		out = append(out, line)

		for _, c := range r.Clauses {
			out = append(out, "      "+c.Kind+": "+strconv.FormatBool(c.Satisfied)+details(c.Pattern, c.Path, c.Reason))
		}
		if vs := variablesLine(r.Variables); vs != "" {
			out = append(out, vs)
		}
	}
	if !d.Matched && j.Error == "" {
		out = append(out, "  no rule matched: job not created")
	}

	return out
}

func policyLines(p *events.ShownPolicy) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, side := range []struct {
		name     string
		verdicts []events.ShownVerdict
	}{{"only", p.Only}, {"except", p.Except}} {
		for _, v := range side.verdicts {
			out = append(out, "  "+side.name+" "+v.Kind+": "+strconv.FormatBool(v.Satisfied)+details(v.Match, v.Path, v.Reason))
			if vs := variablesLine(v.Variables); vs != "" {
				out = append(out, vs)
			}
		}
	}

	return out
}

func details(first, second, reason string) string {
	var b strings.Builder
	for _, part := range []string{first, second} {
		if part != "" {
			b.WriteString(" " + part)
		}
	}
	if reason != "" {
		b.WriteString(" (" + reason + ")")
	}

	return EscapeControl(b.String())
}

func variablesLine(vs []events.ShownVariable) string {
	if len(vs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(vs))
	for _, v := range vs {
		name := EscapeControl(v.Name)
		if v.Input {
			name = "inputs." + v.Name
		}
		switch {
		case !v.Defined:
			parts = append(parts, name+" (undefined)")
		case v.Masked:
			parts = append(parts, name+" "+vars.MaskText)
		default:
			parts = append(parts, name+"="+strconv.Quote(v.Value))
		}
	}

	return "      vars: " + strings.Join(parts, ", ")
}
