package app

import (
	"strconv"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/yamlutil"
)

// The trace paths come from the tree before phase 8, the config text is the typed job: a path the typing reshaped finds no line and gets 0
func shownOrigins(rows []report.TraceRow, config string) []events.ShownOrigin {
	lines := configLines(config)
	out := make([]events.ShownOrigin, 0, len(rows))
	for _, row := range rows {
		out = append(out, events.ShownOrigin{Path: row.Path, Line: lines[row.Path], Kind: row.Kind, Where: row.Where})
	}

	return out
}

func configLines(config string) map[string]int {
	lines := map[string]int{}
	parsed, diags := yamlutil.Parse("", []byte(config))
	if parsed == nil || !diags.IsEmpty() {
		return lines
	}
	collectLines(parsed.Body, "", lines)

	return lines
}

func collectLines(n yamlutil.Node, path string, lines map[string]int) {
	if entries, isMapping := yamlutil.Mapping("", n); isMapping {
		for _, entry := range entries {
			child := entry.Key
			if path != "" {
				child = path + "." + entry.Key
			}
			lines[child] = entry.Pos.Line
			collectLines(entry.Value, child, lines)
		}

		return
	}
	if items, isSequence := yamlutil.Sequence(n); isSequence {
		for i, item := range items {
			child := path + "[" + strconv.Itoa(i) + "]"
			lines[child] = yamlutil.NodePos("", item).Line
			collectLines(item, child, lines)
		}
	}
}
