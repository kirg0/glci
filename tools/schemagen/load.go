package main

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

type document struct {
	Keys []*entry `yaml:"keys"`
}

type entry struct {
	Path         string   `yaml:"path"`
	State        string   `yaml:"state"`
	Forms        []string `yaml:"forms"`
	Since        string   `yaml:"since"`
	DeprecatedIn string   `yaml:"deprecated_in"`
	RemovedIn    string   `yaml:"removed_in"`
	Freeform     bool     `yaml:"freeform"`
	Element      string   `yaml:"element"`
	Values       []string `yaml:"values"`
	ValueText    string   `yaml:"value_text"`
	ValueType    string   `yaml:"value_type"`
	Attribute    bool     `yaml:"attribute"`
	Bridge       bool     `yaml:"bridge"`
	BridgeValues []string `yaml:"bridge_values"`
	MaxLength    *int     `yaml:"max_length"`
	Doc          string   `yaml:"doc"`
	Note         string   `yaml:"note"`
	Children     []*entry `yaml:"children"`
}

type node struct {
	src          *entry
	state        string
	forms        string
	valueText    string
	valueType    string
	since        string
	deprecatedIn string
	removedIn    string
	children     []int
	root         bool
}

func sectionNames() []string { return []string{"top", "job"} }

func stateNames() map[string]string {
	return map[string]string{
		"supported": "StateSupported",
		"accepted":  "StateAccepted",
	}
}

func valueTextNames() map[string]string {
	return map[string]string{
		"one_of":        "ValueOneOf",
		"pull_policy":   "ValuePullPolicy",
		"unknown_value": "ValueUnknownValue",
		"retry":         "ValueRetry",
		"should_be":     "ValueShouldBe",
	}
}

func valueTypeNames() map[string]string {
	return map[string]string{
		"string":                       "TypeString",
		"array_of_strings":             "TypeArrayOfStrings",
		"nested_array_of_strings":      "TypeNestedArrayOfStrings",
		"array_of_strings_or_string":   "TypeArrayOfStringsOrString",
		"array_of_integers_or_integer": "TypeArrayOfIntegersOrInteger",
	}
}

func valueTypeForms() map[string][]string {
	return map[string][]string{
		"string":                       {"scalar"},
		"array_of_strings":             {"seq"},
		"nested_array_of_strings":      {"seq"},
		"array_of_strings_or_string":   {"scalar", "seq"},
		"array_of_integers_or_integer": {"scalar", "seq"},
	}
}

func formNames() map[string]string {
	return map[string]string{
		"scalar": "FormScalar",
		"seq":    "FormSeq",
		"map":    "FormMap",
	}
}

func load(file string, src []byte) ([]*entry, error) {
	var doc document
	dec, err := yamlutil.Decode(file, src, &doc)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, d := range dec.Unknown {
		problems = append(problems, d.Pos.String()+": "+d.Msg)
	}
	for _, d := range dec.Dupes {
		problems = append(problems, d.Pos.String()+": "+d.Msg)
	}
	if len(problems) != 0 {
		return nil, errors.New(strings.Join(problems, "\n  "))
	}
	if len(doc.Keys) == 0 {
		return nil, errors.New(file + ": the dictionary is empty")
	}
	return doc.Keys, nil
}

func flatten(entries []*entry) ([]*node, error) {
	f := &flattener{seen: make(map[string]bool)}
	for _, e := range entries {
		f.visit(e, "")
	}
	f.checkSections()
	if len(f.problems) != 0 {
		return nil, errors.New(strings.Join(f.problems, "\n  "))
	}
	return f.nodes, nil
}

type flattener struct {
	nodes    []*node
	seen     map[string]bool
	problems []string
}

func (f *flattener) visit(e *entry, parent string) int {
	n := &node{src: e, root: parent == ""}
	idx := len(f.nodes)
	f.nodes = append(f.nodes, n)

	f.checkPath(e, parent)
	n.state = f.checkState(e)
	n.forms = f.checkForms(e)
	n.since = f.checkVersion(e, "since", e.Since)
	n.deprecatedIn = f.checkVersion(e, "deprecated_in", e.DeprecatedIn)
	n.removedIn = f.checkVersion(e, "removed_in", e.RemovedIn)
	f.checkNote(e)
	n.valueText = f.checkValues(e)
	n.valueType = f.checkValueType(e)
	f.checkBridge(e)
	f.checkMaxLength(e)
	f.checkFreeform(e)
	f.checkElement(e)
	f.checkText(e)

	for _, c := range e.Children {
		n.children = append(n.children, f.visit(c, e.Path))
	}
	return idx
}

func (f *flattener) checkPath(e *entry, parent string) {
	if e.Path == "" {
		f.problems = append(f.problems, "an entry has no path (under "+quoteOrRoot(parent)+")")
		return
	}
	if f.seen[e.Path] {
		f.fail(e, "duplicate path")
		return
	}
	f.seen[e.Path] = true

	segments := strings.Split(e.Path, ".")
	for _, s := range segments {
		if !wellFormedSegment(s) {
			f.fail(e, "path segment "+strconv.Quote(s)+" is not a lowercase GitLab key")
			return
		}
	}
	if parent == "" {
		if len(segments) != 2 {
			f.fail(e, "a top-level entry is <section>.<key>, with section one of "+strings.Join(sectionNames(), ", "))
		}
		return
	}
	if !strings.HasPrefix(e.Path, parent+".") || strings.Contains(strings.TrimPrefix(e.Path, parent+"."), ".") {
		f.fail(e, "is nested under "+strconv.Quote(parent)+", so its path must be that path plus one segment")
	}
}

func (f *flattener) checkSections() {
	for _, n := range f.nodes {
		if !n.root || n.src.Path == "" {
			continue
		}
		section, _, _ := strings.Cut(n.src.Path, ".")
		if !slices.Contains(sectionNames(), section) {
			f.fail(n.src, "section "+strconv.Quote(section)+" is not one of "+strings.Join(sectionNames(), ", "))
		}
	}
}

func (f *flattener) checkState(e *entry) string {
	table := stateNames()
	if e.State == "" {
		f.fail(e, "has no state; it is supported or accepted, and unknown is the absence of an entry (SPEC §9.8)")
		return table["accepted"]
	}
	name, ok := table[e.State]
	if !ok {
		f.fail(e, "state "+strconv.Quote(e.State)+" is not one of "+vocabulary(table))
		return table["accepted"]
	}
	return name
}

func (f *flattener) checkForms(e *entry) string {
	table := formNames()
	if len(e.Forms) == 0 {
		f.fail(e, "has no forms; a key is at least one of "+vocabulary(table))
		return table["scalar"]
	}
	var (
		names []string
		seen  = make(map[string]bool, len(e.Forms))
	)
	for _, form := range e.Forms {
		name, ok := table[form]
		if !ok {
			f.fail(e, "form "+strconv.Quote(form)+" is not one of "+vocabulary(table))
			continue
		}
		if seen[form] {
			f.fail(e, "form "+strconv.Quote(form)+" is listed twice")
			continue
		}
		seen[form] = true
		names = append(names, name)
	}
	if len(names) == 0 {
		return table["scalar"]
	}
	return strings.Join(names, " | ")
}

func (f *flattener) checkVersion(e *entry, field, raw string) string {
	if raw == "" {
		return "gitlabver.Version{}"
	}
	if strings.ContainsAny(raw, "-+") {
		f.fail(e, field+" "+strconv.Quote(raw)+" carries an edition suffix; a keyword appears in a release, not in an edition")
		return "gitlabver.Version{}"
	}
	if _, err := gitlabver.Parse(raw); err != nil {
		f.fail(e, field+" is not a GitLab version: "+err.Error())
		return "gitlabver.Version{}"
	}
	parts := strings.Split(raw, ".")
	numbers := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			f.fail(e, field+" "+strconv.Quote(raw)+" is not MAJOR.MINOR or MAJOR.MINOR.PATCH")
			return "gitlabver.Version{}"
		}
		numbers[i] = n
	}
	return "gitlabver.New(" + strconv.Itoa(numbers[0]) + ", " + strconv.Itoa(numbers[1]) + ", " + strconv.Itoa(numbers[2]) + ")"
}

func (f *flattener) checkNote(e *entry) {
	if e.Note != "" {
		return
	}
	for _, v := range []struct{ field, raw string }{
		{"since", e.Since},
		{"deprecated_in", e.DeprecatedIn},
		{"removed_in", e.RemovedIn},
	} {
		if v.raw != "" {
			f.fail(e, "states "+v.field+" "+strconv.Quote(v.raw)+" with no note saying where the number comes from (SPEC §9.9)")
			return
		}
	}
}

func (f *flattener) checkValues(e *entry) string {
	table := valueTextNames()
	if len(e.Values) == 0 {
		if e.ValueText != "" {
			f.fail(e, "states value_text "+strconv.Quote(e.ValueText)+" but closes no list of values")
		}
		return ""
	}
	scalarish := slices.Contains(e.Forms, "scalar") || slices.Contains(e.Forms, "seq")
	if !scalarish {
		f.fail(e, "lists values but takes neither a scalar nor a sequence, so there is nothing to close")
	}
	seen := make(map[string]bool, len(e.Values))
	for _, v := range e.Values {
		switch {
		case v == "":
			f.fail(e, "lists an empty value")
		case seen[v]:
			f.fail(e, "lists value "+strconv.Quote(v)+" twice")
		}
		seen[v] = true
	}

	if e.ValueText == "" {
		f.fail(e, "closes a list of values without saying how the server words a value outside it; value_text is one of "+vocabulary(table))
		return ""
	}
	name, ok := table[e.ValueText]
	if !ok {
		f.fail(e, "value_text "+strconv.Quote(e.ValueText)+" is not one of "+vocabulary(table))
		return ""
	}
	return name
}

func (f *flattener) checkValueType(e *entry) string {
	if e.ValueType == "" {
		if e.Attribute && e.MaxLength == nil {
			f.fail(e, "is an attribute but states neither value_type nor max_length, so there is no sentence to word as one")
		}
		return ""
	}
	table := valueTypeNames()
	name, ok := table[e.ValueType]
	if !ok {
		f.fail(e, "value_type "+strconv.Quote(e.ValueType)+" is not one of "+vocabulary(table))
		return ""
	}
	if e.Note == "" {
		f.fail(e, "states value_type "+strconv.Quote(e.ValueType)+" with no note naming the server's validator and its file at a tag")
	}
	want := valueTypeForms()[e.ValueType]
	if !sameForms(e.Forms, want) {
		f.fail(e, "states value_type "+strconv.Quote(e.ValueType)+", which takes forms ["+strings.Join(want, ", ")+"], but lists ["+strings.Join(e.Forms, ", ")+"]")
	}
	return name
}

func sameForms(have, want []string) bool {
	if len(have) != len(want) {
		return false
	}
	for _, form := range want {
		if !slices.Contains(have, form) {
			return false
		}
	}
	return true
}

func (f *flattener) checkBridge(e *entry) {
	section, key, _ := strings.Cut(e.Path, ".")
	if e.Bridge && (section != "job" || key == "" || strings.Contains(key, ".")) {
		f.fail(e, "states bridge, which stands only on a key of a job, job.<key>, and on nothing below it")
	}
	if len(e.BridgeValues) == 0 {
		return
	}
	if len(e.Values) == 0 {
		f.fail(e, "states bridge_values but closes no list of values to take them from")
		return
	}
	if !inOrder(e.BridgeValues, e.Values) {
		f.fail(e, "states bridge_values ["+strings.Join(e.BridgeValues, ", ")+"], which are not values ["+strings.Join(e.Values, ", ")+"] taken in their order")
	}
}

func inOrder(part, whole []string) bool {
	next := 0
	for _, v := range part {
		i := slices.Index(whole[next:], v)
		if i < 0 {
			return false
		}
		next += i + 1
	}
	return true
}

func (f *flattener) checkMaxLength(e *entry) {
	if e.MaxLength == nil {
		return
	}
	if *e.MaxLength <= 0 {
		f.fail(e, "states max_length "+strconv.Itoa(*e.MaxLength)+", and a limit is a positive number of characters")
	}
	if !slices.Contains(e.Forms, "scalar") {
		f.fail(e, "states max_length but takes no scalar, so there is no string to measure")
	}
	if e.Note == "" {
		f.fail(e, "states max_length with no note saying where the number comes from")
	}
}

func (f *flattener) checkFreeform(e *entry) {
	if !e.Freeform {
		return
	}
	if !slices.Contains(e.Forms, "map") && !slices.Contains(e.Forms, "seq") {
		f.fail(e, "is freeform but takes neither a map nor a sequence, so there are no author-chosen names under it")
	}
}

func (f *flattener) checkText(e *entry) {
	if strings.ContainsAny(e.Doc, "\n\r") {
		f.fail(e, "doc spans more than one line")
	}
	if strings.ContainsAny(e.Note, "\n\r") {
		f.fail(e, "note spans more than one line")
	}
}

func (f *flattener) checkElement(e *entry) {
	if e.Element == "" {
		return
	}
	if !slices.Contains(e.Forms, "seq") {
		f.fail(e, "names an element but takes no sequence, so it has no items to name")
	}
	if !wellFormedSegment(e.Element) {
		f.fail(e, "element "+strconv.Quote(e.Element)+" is not a lowercase GitLab key")
	}
}

func (f *flattener) fail(e *entry, msg string) {
	f.problems = append(f.problems, quoteOrRoot(e.Path)+" "+msg)
}

func wellFormedSegment(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '_':
		default:
			return false
		}
	}
	return true
}

func quoteOrRoot(path string) string {
	if path == "" {
		return "the root"
	}
	return strconv.Quote(path)
}

func vocabulary(m map[string]string) string {
	return strings.Join(slices.Sorted(maps.Keys(m)), ", ")
}
