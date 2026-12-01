package report

import (
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/events"
)

const (
	maskedValue     = "[MASKED]"
	notDefinedValue = "<not defined>"
	maxValueColumn  = 40
)

func (p *Plain) flushVariables() {
	if len(p.variables) == 0 {
		return
	}
	nameWidth, valueWidth := 0, 0
	names := make([]string, len(p.variables))
	values := make([]string, len(p.variables))
	for i, v := range p.variables {
		names[i] = EscapeControl(v.Name)
		values[i] = EscapeControl(variableValue(v))
		nameWidth = max(nameWidth, width(names[i]))
		if n := width(values[i]); n <= maxValueColumn {
			valueWidth = max(valueWidth, n)
		}
	}
	for i, v := range p.variables {
		line := pad(names[i], nameWidth) + "  " + pad(values[i], valueWidth) + "  " + EscapeControl(variableOrigin(v))
		p.write(p.out, line)
	}
	p.variables = nil
}

func variableValue(v events.VariableListed) string {
	switch {
	case !v.Defined:
		return notDefinedValue
	case v.Masked:
		return maskedValue
	case v.Value == "", strings.TrimSpace(v.Value) != v.Value, strings.ContainsAny(v.Value, "\t\r\n"):
		return strconv.Quote(v.Value)
	default:
		return v.Value
	}
}

func variableOrigin(v events.VariableListed) string {
	origin := v.Origin
	if v.Defined {
		origin = v.Level
		if v.Origin != "" && v.Origin != v.Level {
			origin += " (" + v.Origin + ")"
		}
	}
	if v.Reason != "" {
		origin += ": " + v.Reason
	}

	return origin
}
