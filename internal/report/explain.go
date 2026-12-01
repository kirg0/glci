package report

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/yamlutil"
)

const arrow = "←"

const (
	indent = "  "
	gap    = "  "
)

const emptyTrace = "nothing to explain: every value stands where it was written"

// Path is relative to the group: empty when the group's own node carries the origin
type TraceRow struct {
	Path  string
	Value string
	Kind  string
	Where string
}

type traceGroup struct {
	Name string
	Rows []TraceRow
}

func Explain(file string, doc yamlutil.Node, prov *provenance.Builder) ([]byte, error) {
	return explain(file, doc, prov, func(string) bool { return true })
}

func ExplainGroups(file string, doc yamlutil.Node, prov *provenance.Builder, names []string) ([]byte, error) {
	return explain(file, doc, prov, func(group string) bool { return slices.Contains(names, group) })
}

func GroupTrace(file string, doc yamlutil.Node, prov *provenance.Builder, group string) []TraceRow {
	if prov == nil {
		return nil
	}
	groups := traceGroups(file, doc, prov, func(name string) bool { return name == group })
	if len(groups) == 0 {
		return nil
	}

	return groups[0].Rows
}

func explain(file string, doc yamlutil.Node, prov *provenance.Builder, keep func(string) bool) ([]byte, error) {
	if prov == nil {
		return nil, errors.New("cannot explain the resolution: the run recorded no origins")
	}

	groups := traceGroups(file, doc, prov, keep)
	if len(groups) == 0 {
		return []byte(emptyTrace + "\n"), nil
	}

	var b strings.Builder
	for _, group := range groups {
		name := EscapeControl(group.Name)
		b.WriteString(name)
		b.WriteByte('\n')
		writeRows(&b, name, group.Rows)
	}

	return []byte(b.String()), nil
}

func traceGroups(file string, doc yamlutil.Node, prov *provenance.Builder, keep func(string) bool) []traceGroup {
	entries, isMapping := yamlutil.Mapping(file, doc)
	if !isMapping {
		return nil
	}

	out := make([]traceGroup, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if seen[entry.Key] || !keep(entry.Key) {
			continue
		}
		seen[entry.Key] = true

		rows := traceRows(file, entry.Key, "", entry.Value, prov, nil)
		if len(rows) == 0 {
			continue
		}
		out = append(out, traceGroup{Name: entry.Key, Rows: rows})
	}

	return out
}

func traceRows(
	file, group, rel string,
	n yamlutil.Node,
	prov *provenance.Builder,
	out []TraceRow,
) []TraceRow {
	if entries, isMapping := yamlutil.Mapping(file, n); isMapping && len(entries) > 0 {
		for _, entry := range entries {
			out = traceRows(file, group, childKey(rel, entry.Key), entry.Value, prov, out)
		}

		return out
	}
	if items, isSequence := yamlutil.Sequence(n); isSequence && len(items) > 0 {
		for i, item := range items {
			out = traceRows(file, group, indexKey(rel, i), item, prov, out)
		}

		return out
	}

	origin, recorded := prov.Lookup(joinKey(group, rel))
	if !recorded {
		return out
	}

	return append(out, TraceRow{
		Path:  rel,
		Value: valueText(file, n),
		Kind:  origin.Kind.String(),
		Where: whereText(origin.Position),
	})
}

func writeRows(b *strings.Builder, group string, rows []TraceRow) {
	shown := make([]TraceRow, 0, len(rows))
	for _, row := range rows {
		shown = append(shown, TraceRow{Path: EscapeControl(row.Path), Value: EscapeControl(row.Value), Kind: row.Kind, Where: EscapeControl(row.Where)})
	}
	rows = shown
	var pathWidth, valueWidth, kindWidth int
	for _, row := range rows {
		pathWidth = max(pathWidth, width(rowPath(group, row.Path)))
		valueWidth = max(valueWidth, width(row.Value))
		kindWidth = max(kindWidth, width(row.Kind))
	}

	for _, row := range rows {
		var line strings.Builder
		line.WriteString(indent)
		line.WriteString(pad(rowPath(group, row.Path), pathWidth))
		line.WriteString(gap)
		line.WriteString(pad(row.Value, valueWidth))
		line.WriteString(gap)
		line.WriteString(arrow)
		line.WriteByte(' ')
		line.WriteString(pad(row.Kind, kindWidth))
		line.WriteString(gap)
		line.WriteString(row.Where)

		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
}

func joinKey(group, rel string) string {
	switch {
	case rel == "":
		return group
	case strings.HasPrefix(rel, "["):
		return group + rel
	default:
		return group + "." + rel
	}
}

func childKey(rel, key string) string {
	if rel == "" {
		return key
	}

	return rel + "." + key
}

func indexKey(rel string, i int) string {
	return rel + "[" + strconv.Itoa(i) + "]"
}

func rowPath(group, rel string) string {
	if rel == "" {
		return group
	}

	return rel
}

func valueText(file string, n yamlutil.Node) string {
	if text, isScalar := yamlutil.Scalar(n); isScalar {
		if text == "" || strings.ContainsAny(text, "\n\r\t") || strings.TrimSpace(text) != text {
			return strconv.Quote(text)
		}

		return text
	}
	if _, isMapping := yamlutil.Mapping(file, n); isMapping {
		return "{}"
	}
	if _, isSequence := yamlutil.Sequence(n); isSequence {
		return "[]"
	}

	return ""
}

func whereText(p model.Position) string {
	switch {
	case p.File == "":
		return ""
	case p.Line == 0:
		return p.File
	default:
		return p.File + ":" + strconv.Itoa(p.Line)
	}
}

func pad(s string, w int) string {
	if n := w - width(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}

	return s
}

func width(s string) int {
	return utf8.RuneCountInString(s)
}
