package report

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/yamlutil"
)

const arrow = "←"

const (
	indent = "  "
	gap    = "  "
)

const variablesGroup = "variables"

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

// Trace is what a run knows of its origins. Phase 9 writes workflow:rules:variables into the model alone, since
// the profiles of a set share the tree and the table: Workflow carries them, nil for a run that stopped before it
type Trace struct {
	File     string
	Doc      yamlutil.Node
	Prov     *provenance.Builder
	Workflow *model.WorkflowResult
}

func (t Trace) Explain() ([]byte, error) {
	return t.explain(func(string) bool { return true })
}

func (t Trace) ExplainGroups(names []string) ([]byte, error) {
	return t.explain(func(group string) bool { return slices.Contains(names, group) })
}

func (t Trace) Group(group string) []TraceRow {
	if t.Prov == nil {
		return nil
	}
	groups := t.groups(func(name string) bool { return name == group })
	if len(groups) == 0 {
		return nil
	}

	return groups[0].Rows
}

func (t Trace) explain(keep func(string) bool) ([]byte, error) {
	if t.Prov == nil {
		return nil, errors.New("cannot explain the resolution: the run recorded no origins")
	}

	groups := t.groups(keep)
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

func (t Trace) groups(keep func(string) bool) []traceGroup {
	entries, isMapping := yamlutil.Mapping(t.File, t.Doc)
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

		placed := t.workflowRows(entry.Key)
		rows := withPlaced(t.rows(entry.Key, "", entry.Value, placed, nil), placed)
		if len(rows) == 0 {
			continue
		}
		out = append(out, traceGroup{Name: entry.Key, Rows: rows})
	}
	if placed := t.workflowRows(variablesGroup); len(placed) > 0 && !seen[variablesGroup] && keep(variablesGroup) {
		out = append(out, traceGroup{Name: variablesGroup, Rows: placed})
	}

	return out
}

func (t Trace) workflowRows(group string) []TraceRow {
	if t.Workflow == nil {
		return nil
	}
	rel, names := variablesGroup, t.Workflow.JobVariables[group]
	if group == variablesGroup {
		rel, names = "", t.Workflow.Variables.Order
	}
	out := make([]TraceRow, 0, len(names))
	for _, name := range names {
		v, ok := t.Workflow.Variables.Values[name]
		if !ok {
			continue
		}
		out = append(out, TraceRow{
			Path:  childKey(rel, name),
			Value: quoted(v.Value),
			Kind:  model.OriginWorkflow.String(),
			Where: whereText(v.Pos),
		})
	}

	return out
}

func withPlaced(rows, placed []TraceRow) []TraceRow {
	at := len(rows)
	for i, row := range rows {
		if strings.HasPrefix(row.Path, variablesGroup+".") {
			at = i + 1
		}
	}
	added := slices.DeleteFunc(placed, func(p TraceRow) bool {
		return slices.ContainsFunc(rows, func(row TraceRow) bool { return row.Path == p.Path })
	})

	return slices.Insert(rows, at, added...)
}

func (t Trace) rows(group, rel string, n yamlutil.Node, placed, out []TraceRow) []TraceRow {
	if i := slices.IndexFunc(placed, func(p TraceRow) bool { return p.Path == rel }); i >= 0 {
		return append(out, placed[i])
	}
	if entries, isMapping := yamlutil.Mapping(t.File, n); isMapping && len(entries) > 0 {
		for _, entry := range entries {
			out = t.rows(group, childKey(rel, entry.Key), entry.Value, placed, out)
		}

		return out
	}
	if items, isSequence := yamlutil.Sequence(n); isSequence && len(items) > 0 {
		for i, item := range items {
			out = t.rows(group, indexKey(rel, i), item, placed, out)
		}

		return out
	}

	origin, recorded := t.Prov.Lookup(joinKey(group, rel))
	if !recorded {
		return out
	}

	return append(out, TraceRow{
		Path:  rel,
		Value: valueText(t.File, n),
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
		return quoted(text)
	}
	if _, isMapping := yamlutil.Mapping(file, n); isMapping {
		return "{}"
	}
	if _, isSequence := yamlutil.Sequence(n); isSequence {
		return "[]"
	}

	return ""
}

func quoted(text string) string {
	if text == "" || strings.ContainsAny(text, "\n\r\t") || strings.TrimSpace(text) != text {
		return strconv.Quote(text)
	}

	return text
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
