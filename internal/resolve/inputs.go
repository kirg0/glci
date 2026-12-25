package resolve

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	SourceIncludeInputs  = "include:inputs"
	SourceInputFlag      = "--input"
	SourceInputFile      = "--input-file"
	SourceTemplateInputs = "template.inputs"
	// Fills only a required input no other source gives, and passes no name the file does not declare, ADR-0297
	SourceInputAsked = "the Input form"
)

type ValueSource struct {
	Name   string
	Values map[string]any
	Pos    errs.Position
	At     map[string]errs.Position
	Text   map[string]bool
	Order  []string
}

func (s ValueSource) names() []string {
	seen := make(map[string]bool, len(s.Values))
	out := make([]string, 0, len(s.Values))
	for _, name := range s.Order {
		if _, given := s.Values[name]; given && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Values)) {
		if !seen[name] {
			out = append(out, name)
		}
	}

	return out
}

func (s ValueSource) posOf(name string) errs.Position {
	if at, ok := s.At[name]; ok && !at.IsZero() {
		return at
	}

	return s.Pos
}

type ValuesOptions struct {
	Target  gitlabver.Target
	Sources []ValueSource
	At      errs.Position
}

type ValuesResult struct {
	Values   map[string]any
	Warnings errs.List
	Missing  MissingInputs
	findings []serverFinding
	line     int
}

// Names in declaration order of the required inputs that only an answer of the Input form could give;
// Diags counts the diagnostics that report them
type MissingInputs struct {
	Names []string
	Diags int
}

func Values(spec *model.Spec, opts ValuesOptions) (ValuesResult, errs.List) {
	v := &values{target: opts.Target, at: opts.At}
	settled := make(map[string]any)
	sources, asked := splitAsked(opts.Sources)

	declared := declaredNames(spec)
	for _, src := range sources {
		v.unknown(src, declared)
	}
	if spec == nil {
		return v.result(settled)
	}

	var done []string
	for i, name := range spec.Order {
		in := spec.Inputs[name]
		if in == nil {
			continue
		}
		v.input = i
		v.declaredDefault(name, in)
		before := v.diags.Len()

		value, src, given := pick(sources, name, in)
		askable := !given && required(in)
		if askable {
			value, src, given = pick(asked, name, in)
		}
		if !given && askable {
			v.missing(name, in)
			v.noteMissed(name, before)
			done = append(done, name)

			continue
		}

		var rule *model.InputRule
		n := 0
		if len(in.Rules) > 0 {
			env := inputEnv(inputContext(spec, sources, settled, done))
			rule, n = v.matchedRule(name, in, env)
			v.ruleDefault(name, in, rule, n)
		}
		done = append(done, name)

		if !given {
			v.fallback(settled, name, in, rule)

			continue
		}
		settled[name] = value
		v.validate(name, in, value, src, rule, n)
		if askable {
			v.noteMissed(name, before)
		}
	}

	return v.result(coerceSettled(spec, settled))
}

func (v *values) result(settled map[string]any) (ValuesResult, errs.List) {
	line := -1
	switch {
	case len(v.findings) > 0:
		line = carryLine(&v.diags, inputLayer(v.findings))
	case len(v.extra) > 0:
		line = carryLine(&v.diags, v.extra[:1])
	}

	return ValuesResult{Values: settled, Warnings: v.warns, Missing: v.missed, findings: v.findings, line: line}, v.diags
}

func joinLine(specDiags, valueDiags errs.List, declared []serverFinding, res ValuesResult) (errs.List, errs.List) {
	if res.line >= 0 {
		valueDiags.Errs[res.line].Hint = ""
	}
	n := specDiags.Len()
	all := errs.List{Errs: append(slices.Clone(specDiags.Errs), valueDiags.Errs...)}
	findings := slices.Clone(declared)
	for _, f := range res.findings {
		f.diag += n
		findings = append(findings, f)
	}
	carryLine(&all, inputLayer(findings))

	return errs.List{Errs: all.Errs[:n]}, errs.List{Errs: all.Errs[n:]}
}

func (v *values) noteMissed(name string, before int) {
	if v.diags.Len() == before {
		return
	}
	v.missed.Names = append(v.missed.Names, name)
	v.missed.Diags += v.diags.Len() - before
}

func splitAsked(all []ValueSource) (sources, asked []ValueSource) {
	for _, src := range all {
		if src.Name == SourceInputAsked {
			asked = append(asked, src)

			continue
		}
		sources = append(sources, src)
	}

	return sources, asked
}

func coerceSettled(spec *model.Spec, settled map[string]any) map[string]any {
	for name, value := range settled {
		in := spec.Inputs[name]
		if in == nil {
			continue
		}
		settled[name] = coerceForType(in.Type, value)
	}

	return settled
}

func coerceForType(t model.InputType, value any) any {
	if t == model.InputTypeString {
		if value == nil {
			return nil
		}
		if text, isString := value.(string); isString {
			return text
		}

		return toS(value)
	}

	return coerce(value)
}

type values struct {
	target   gitlabver.Target
	at       errs.Position
	diags    errs.List
	warns    errs.List
	missed   MissingInputs
	input    int
	findings []serverFinding
	extra    []serverFinding
}

func pick(sources []ValueSource, name string, in *model.Input) (any, ValueSource, bool) {
	for _, src := range sources {
		value, carried := src.Values[name]
		if !carried {
			continue
		}

		return value, src, isProvided(value, in)
	}

	return nil, ValueSource{}, false
}

func isProvided(value any, in *model.Input) bool {
	if value == nil {
		return false
	}
	if text, isString := value.(string); isString && text == "" && len(in.Rules) > 0 {
		return false
	}

	return true
}

func required(in *model.Input) bool {
	if in.HasDefault {
		return false
	}
	for _, rule := range in.Rules {
		if rule.HasDefault {
			return false
		}
	}

	return true
}

func (v *values) fallback(settled map[string]any, name string, in *model.Input, rule *model.InputRule) {
	if len(in.Rules) == 0 {
		settled[name] = in.Default

		return
	}

	if rule == nil || !rule.HasDefault {
		settled[name] = nil

		return
	}
	settled[name] = rule.Default
}

func (v *values) missing(name string, in *model.Input) {
	site := v.site(ValueSource{}, in)
	v.report(site, "no value was provided for the required input %s", strconv.Quote(name))
	v.server(rankType, "`"+name+"` input: required value has not been provided")
	v.atDecl(site, in, "input %s is declared here and takes no default, so a value must be provided",
		strconv.Quote(name))
}

func (v *values) validate(name string, in *model.Input, value any, src ValueSource, rule *model.InputRule, n int) {
	site := v.posOf(src, name, in)

	switch {
	case textFromFlagToArray(name, in, value, src):
		// Hint inside the message: the error event carries no Hint, SPEC §16.1
		v.report(site, "%s gives input %s a value that is not an array; pass an array as %s %s:json=VAL",
			src.Name, strconv.Quote(name), src.Name, name)
		v.server(rankType, "`"+name+"` input: provided value is not "+article(in.Type))
		v.atDecl(site, in, "input %s is declared here as %s, and the value provided for it is not one",
			strconv.Quote(name), article(in.Type))
	case !isType(v.target, in.Type, value):
		v.report(site, "%s gives input %s a value that is not %s",
			src.Name, strconv.Quote(name), article(in.Type))
		v.server(rankType, "`"+name+"` input: provided value is not "+article(in.Type))
		v.atDecl(site, in, "input %s is declared here as %s, and the value provided for it is not one",
			strconv.Quote(name), article(in.Type))
	}

	v.checkOptions(name, in, value, src, site, rule, n)
	v.checkRegex(name, in, value, src, site)
}

func (v *values) checkOptions(name string, in *model.Input, value any, src ValueSource, site errs.Position,
	rule *model.InputRule, n int,
) {
	if !slices.Contains(optionTypes(v.target), in.Type) {
		if rule != nil && rule.Options != nil {
			v.report(site, "%s", typeTakesNoOptions(name, v.target))
			v.server(rankOptions, typeTakesNoOptions(name, v.target))
		}

		return
	}
	switch {
	case rule != nil:
		v.ruleOptions(name, in, value, src, site, rule, n)
	case in.Options != nil:
		msg, outside := outsideOptions(in.Type, name, value, in.Options)
		if len(outside) == 0 {
			return
		}
		server := msg
		if msg == "" {
			msg = fmt.Sprintf("%s gives input %s a value outside its options: %s",
				src.Name, strconv.Quote(name), strings.Join(outside, ", "))
		}
		v.report(site, "%s", msg)
		v.server(rankOptions, server)
		v.atDecl(site, in, "input %s is declared here with options the value provided for it is not in: %s",
			strconv.Quote(name), strings.Join(outside, ", "))
	}
}

func (v *values) ruleOptions(name string, in *model.Input, value any, src ValueSource, site errs.Position,
	rule *model.InputRule, n int,
) {
	if len(rule.Options) == 0 {
		return
	}
	msg, outside := outsideOptions(in.Type, name, value, rule.Options)
	if len(outside) == 0 {
		return
	}
	server := msg
	if msg == "" {
		msg = fmt.Sprintf("%s gives input %s a value outside the options of its rule %d: %s",
			src.Name, strconv.Quote(name), n, strings.Join(outside, ", "))
	}
	v.report(site, "%s", msg)
	v.server(rankOptions, server)
	if at := rulePos(rule); at != site {
		v.diags.Addf("inc.inputs", at, "rule %d of input %s matched, and the value provided for it is not among its options: %s",
			n, strconv.Quote(name), strings.Join(outside, ", "))
	}
}

func (v *values) checkRegex(name string, in *model.Input, value any, src ValueSource, site errs.Position) {
	if !matchesRegex(v.target, in, value) {
		v.report(site, "%s gives input %s a value that does not match its regex %s",
			src.Name, strconv.Quote(name), strconv.Quote(in.Regex))
		v.server(rankRegex, "`"+name+"` input: provided value does not match required RegEx pattern")
		v.atDecl(site, in, "input %s is declared here with a regex the value provided for it does not match: %s",
			strconv.Quote(name), strconv.Quote(in.Regex))
	}
}

func textFromFlagToArray(name string, in *model.Input, value any, src ValueSource) bool {
	if src.Name != SourceInputFlag || in.Type != model.InputTypeArray || !src.Text[name] {
		return false
	}
	_, isText := value.(string)

	return isText
}

// Regex only: type and options of a default are reported by decls.defaultValue
func (v *values) declaredDefault(name string, in *model.Input) {
	if !in.HasDefault || in.Default == nil || matchesRegex(v.target, in, in.Default) {
		return
	}
	v.report(declPos(in), "`%s` input: default value does not match required RegEx pattern", name)
	v.server(rankDefaultRegex, "`"+name+"` input: default value does not match required RegEx pattern")
}

func matchesRegex(target gitlabver.Target, in *model.Input, value any) bool {
	if in.Pattern == nil || in.Type != model.InputTypeString || value == nil {
		return true
	}
	text, isString := value.(string)
	if !isString {
		if !target.Supports(gitlabver.FeatInputsStringAnyValue) {
			return true
		}
		text = toS(value)
	}

	return in.Pattern.MatchString(text)
}

func (v *values) unknown(src ValueSource, declared map[string]bool) {
	var names []string
	for _, name := range src.names() {
		if !declared[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return
	}

	at := v.site(src, nil)
	if len(names) == 1 {
		at = v.posOf(src, names[0], nil)
	}
	v.diags.Addf("inc.inputs", at, "%s passes %s, which the file does not declare", src.Name, quoted(names))
	if src.Name != SourceTemplateInputs {
		v.extra = append(v.extra, serverFinding{diag: v.diags.Len() - 1, text: "unknown input arguments: " + strings.Join(names, ", ")})
	}
}

func declaredNames(spec *model.Spec) map[string]bool {
	if spec == nil {
		return nil
	}

	out := make(map[string]bool, len(spec.Inputs))
	for name := range spec.Inputs {
		out[name] = true
	}

	return out
}

func (v *values) site(src ValueSource, in *model.Input) errs.Position {
	if !src.Pos.IsZero() {
		return src.Pos
	}
	if !v.at.IsZero() {
		return v.at
	}

	return declPos(in)
}

func (v *values) posOf(src ValueSource, name string, in *model.Input) errs.Position {
	if at := src.posOf(name); !at.IsZero() {
		return at
	}

	return v.site(ValueSource{}, in)
}

func declPos(in *model.Input) errs.Position {
	if in == nil {
		return errs.Position{}
	}

	return errs.At(in.Pos.File, in.Pos.Line, in.Pos.Col)
}

func (v *values) report(pos errs.Position, format string, args ...any) {
	v.diags.Addf("inc.inputs", pos, format, args...)
}

func (v *values) server(rank int, text string) {
	if text == "" {
		return
	}
	v.findings = append(v.findings, serverFinding{diag: v.diags.Len() - 1, input: v.input, rank: rank, text: text})
}

func (v *values) atDecl(site errs.Position, in *model.Input, format string, args ...any) {
	pos := declPos(in)
	if pos == site {
		return
	}
	v.diags.Addf("inc.inputs", pos, format, args...)
}

func quoted(names []string) string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, strconv.Quote(name))
	}

	return strings.Join(out, ", ")
}

func IncludeInputs(f *File) ValueSource {
	src := ValueSource{Name: SourceIncludeInputs, Pos: f.InputsPos}
	if f.Inputs == nil {
		return src
	}

	entries, isMapping := yamlutil.Mapping(f.IncludedAt.File, f.Inputs)
	if !isMapping {
		// Already reported by fetcher.inputsOf
		return src
	}

	src.Values = make(map[string]any, len(entries))
	src.At = make(map[string]errs.Position, len(entries))
	src.Order = make([]string, 0, len(entries))
	for _, e := range entries {
		value, _ := yamlutil.Value(e.Value)
		src.Values[e.Key] = value
		src.Order = append(src.Order, e.Key)
		src.At[e.Key] = position(e.Pos)
	}

	return src
}
