package resolve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"reflect"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

func declKeys() []string {
	return []string{"default", "description", "options", "regex", "rules", "type"}
}

func ruleKeys() []string {
	return []string{"default", "if", "options"}
}

const optionsLimit = 50

type SpecOptions struct {
	Target gitlabver.Target
}

func Spec(h *yamlutil.SpecHeader, opts SpecOptions) (SpecResult, errs.List) {
	if h == nil {
		return SpecResult{}, errs.List{}
	}
	d := &decls{file: h.Position.File, target: opts.Target}
	spec := d.read(h)
	if d.headerFailed {
		carryLine(&d.diags, d.header)
	}

	return SpecResult{Spec: spec, Warnings: d.warns, HeaderFailed: d.headerFailed, findings: d.inputs}, d.diags
}

type SpecResult struct {
	Spec     *model.Spec
	Warnings errs.List
	// The server stops at the header: it checks no value of the file and interpolates nothing in it
	HeaderFailed bool
	findings     []serverFinding
}

type decls struct {
	file         string
	target       gitlabver.Target
	diags        errs.List
	warns        errs.List
	headerFailed bool
	header       []serverFinding
	inputs       []serverFinding
	input        int
}

func specKeys() []string {
	return []string{"inputs", "include", "component", "description"}
}

const descriptionLimit = 256

func (d *decls) read(h *yamlutil.SpecHeader) *model.Spec {
	d.rootKeys(h.Root)
	if isNull(h.Node) {
		return nil
	}

	entries, ok := yamlutil.Mapping(d.file, h.Node)
	if !ok {
		d.serverHeader(yamlutil.NodePos(d.file, h.Node), "header:spec config should be a hash", 1)

		return nil
	}

	var inputs yamlutil.Entry
	var unknown []yamlutil.Entry
	for _, entry := range entries {
		switch {
		case !slices.Contains(specKeys(), entry.Key):
			unknown = append(unknown, entry)
		case entry.Key == "inputs":
			inputs = entry
		}
	}
	d.unknownKeys("header:spec", unknown)
	for _, entry := range entries {
		if entry.Key == "description" {
			d.specDescription(entry)
		}
	}
	if inputs.Key == "" || isNull(inputs.Value) {
		return nil
	}

	declared, ok := yamlutil.Mapping(d.file, inputs.Value)
	if !ok {
		d.serverHeader(inputs.Pos, "header:spec:inputs config should be a hash", 1)

		return nil
	}

	spec := &model.Spec{Inputs: make(map[string]*model.Input, len(declared))}
	for _, entry := range declared {
		if name, refused := refusedKey(entry, "input"); refused {
			d.serverHeader(entry.Pos, "header:spec:inputs:"+name+" key must be an alphanumeric string", 1)

			continue
		}
		d.input = len(spec.Order)
		spec.Order = append(spec.Order, entry.Key)
		spec.Inputs[entry.Key] = d.declaration(entry)
	}
	d.references(spec)

	return spec
}

func (d *decls) rootKeys(root yamlutil.Node) {
	entries, ok := yamlutil.Mapping(d.file, root)
	if !ok {
		return
	}
	var unknown []yamlutil.Entry
	for _, entry := range entries {
		if entry.Key != specKey {
			unknown = append(unknown, entry)
		}
	}
	d.unknownKeys("header", unknown)
}

const specKey = "spec"

func (d *decls) unknownKeys(loc string, unknown []yamlutil.Entry) {
	if len(unknown) == 0 {
		return
	}
	keys := make([]string, 0, len(unknown))
	for _, entry := range unknown {
		keys = append(keys, entry.Key)
	}
	d.serverHeader(unknown[0].Pos, loc+" config contains unknown keys: "+strings.Join(keys, ", "), 1)
}

// As laxly typed as the description of an input: any scalar is a string
func (d *decls) specDescription(entry yamlutil.Entry) {
	text, isScalar := yamlutil.Scalar(entry.Value)
	switch {
	case !isScalar:
		d.serverHeader(entry.Pos, "header:spec config description should be a string", 1)
	case utf8.RuneCountInString(text) > descriptionLimit:
		d.serverHeader(entry.Pos, fmt.Sprintf("header:spec config description is too long (maximum is %d characters)",
			descriptionLimit), 1)
	}
}

func (d *decls) declaration(entry yamlutil.Entry) *model.Input {
	in := &model.Input{
		Type: model.InputTypeString,
		Pos:  model.At(entry.Pos.File, entry.Pos.Line, entry.Pos.Col),
	}

	if isNull(entry.Value) {
		return in
	}
	keys, ok := yamlutil.Mapping(d.file, entry.Value)
	if !ok {
		d.serverHeader(entry.Pos, "header:spec:inputs:"+entry.Key+" config should be a hash", 2)

		return in
	}

	held := make(map[string]yamlutil.Entry, len(keys))
	var unknown []yamlutil.Entry
	for _, key := range keys {
		if !slices.Contains(declKeys(), key.Key) {
			unknown = append(unknown, key)

			continue
		}
		held[key.Key] = key
	}
	d.unknownKeys("header:spec:inputs:"+entry.Key, unknown)

	in.Type = d.declType(entry.Key, held)
	d.description(entry.Key, held, in)
	d.regex(entry.Key, held, in)
	d.options(entry.Key, held, in)
	d.defaultValue(entry.Key, held, in)
	d.rules(entry.Key, held, in)

	return in
}

func (d *decls) declType(name string, held map[string]yamlutil.Entry) model.InputType {
	entry, ok := held["type"]
	if !ok {
		return model.InputTypeString
	}

	text, isScalar := yamlutil.Scalar(entry.Value)
	declared := model.InputType(text)
	if !isScalar || !declared.Valid() {
		shown := text
		if !isScalar {
			shown = source(entry.Value, text)
		}
		d.serverHeader(entry.Pos, "header:spec:inputs:"+name+" input type unknown value: "+shown, 1)

		return model.InputTypeString
	}

	if declared == model.InputTypeArray {
		if gate := d.target.Require(gitlabver.FeatInputsArray); gate != nil {
			d.ownHeader(entry.Pos, "input %s: %s", strconv.Quote(name), gate)
		}
	}

	return declared
}

// Laxer than GitLab, which also refuses 1.5 and true: the two YAML parsers disagree on what is a string
func (d *decls) description(name string, held map[string]yamlutil.Entry, in *model.Input) {
	entry, ok := held["description"]
	if !ok {
		return
	}

	text, isScalar := yamlutil.Scalar(entry.Value)
	if !isScalar {
		d.ownHeader(entry.Pos, "the description of input %s is not a scalar", strconv.Quote(name))

		return
	}
	in.Description = text
}

func (d *decls) regex(name string, held map[string]yamlutil.Entry, in *model.Input) {
	entry, ok := held["regex"]
	if !ok {
		return
	}

	if in.Type != model.InputTypeString {
		d.inputFinding(errs.Newf("cfg.spec", position(entry.Pos),
			"`%s` input: RegEx validation can only be used with string inputs", name), rankDefaultRegex)
	}

	value, decoded := yamlutil.Value(entry.Value)
	if !decoded {
		return
	}
	if value == nil {
		if in.Type == model.InputTypeString {
			d.report(entry.Pos, "the regex of input %s is null; GitLab rejects the config with an internal error",
				strconv.Quote(name))
		}

		return
	}
	text, isString := value.(string)
	if !isString {
		d.report(entry.Pos, "the regex of input %s is not a string", strconv.Quote(name))

		return
	}
	in.Regex = text

	pattern, err := regexp.Compile(text)
	if err != nil {
		d.inputFinding(errs.Newf("cfg.spec", position(entry.Pos), "`%s` input: invalid regular expression", name).
			WithHint("the regex does not compile: "+compileReason(err)), rankDefaultRegex)

		return
	}
	in.Pattern = pattern

	if !anchored(text) {
		d.warn(entry.Pos, "the regex of input %s is not anchored: GitLab matches a substring, "+
			"so every value that holds a match anywhere in it is accepted", strconv.Quote(name))
	}
}

func compileReason(err error) string {
	if parseErr, ok := errors.AsType[*syntax.Error](err); ok {
		return fmt.Sprintf("%s: %s", parseErr.Code, strconv.Quote(parseErr.Expr))
	}

	return err.Error()
}

func anchored(pattern string) bool {
	return anchoredAtStart(pattern) && anchoredAtEnd(pattern)
}

func anchoredAtStart(pattern string) bool {
	return strings.HasPrefix(pattern, "^") || strings.HasPrefix(pattern, `\A`)
}

func anchoredAtEnd(pattern string) bool {
	switch {
	case strings.HasSuffix(pattern, "$"):
		return !escapedAt(pattern, len(pattern)-1)
	case strings.HasSuffix(pattern, `\z`):
		return !escapedAt(pattern, len(pattern)-2)
	}

	return false
}

func escapedAt(pattern string, i int) bool {
	backslashes := 0
	for j := i - 1; j >= 0 && pattern[j] == '\\'; j-- {
		backslashes++
	}

	return backslashes%2 == 1
}

func (d *decls) options(name string, held map[string]yamlutil.Entry, in *model.Input) {
	entry, ok := held["options"]
	if !ok || isNull(entry.Value) {
		return
	}

	items, isSequence := yamlutil.Sequence(entry.Value)
	if !isSequence {
		d.serverHeader(entry.Pos, "header:spec:inputs:"+name+" input options should be an array", 1)

		return
	}

	if !slices.Contains(optionTypes(d.target), in.Type) {
		d.inputFinding(errs.New("cfg.spec", position(entry.Pos), typeTakesNoOptions(name, d.target)), rankDefaultOptions)
	}
	if len(items) > optionsLimit {
		d.serverHeader(entry.Pos, fmt.Sprintf("header:spec:inputs:%s config cannot define more than %d options",
			name, optionsLimit), 1)
	}

	in.Options = make([]any, 0, len(items))
	nullAt := -1
	for i, item := range items {
		value, decoded := yamlutil.Value(item)
		if decoded && value == nil && nullAt < 0 {
			nullAt = i
		}
		in.Options = append(in.Options, value)
	}
	if nullAt >= 0 {
		d.serverHeader(yamlutil.NodePos(d.file, items[nullAt]),
			"header:spec:inputs:"+name+" config options array cannot contain null values", 1)
	}
}

func (d *decls) defaultValue(name string, held map[string]yamlutil.Entry, in *model.Input) {
	entry, ok := held["default"]
	if !ok {
		return
	}

	value, decoded := yamlutil.Value(entry.Value)
	in.HasDefault = true
	in.Default = value
	if !decoded || value == nil {
		return
	}

	if !isType(d.target, in.Type, value) {
		d.inputFinding(errs.Newf("cfg.spec", position(entry.Pos), "`%s` input: default value is not %s",
			name, article(in.Type)), rankDefaultType)
	}
	if in.Options == nil || !slices.Contains(optionTypes(d.target), in.Type) {
		return
	}
	msg, outside := outsideOptions(in.Type, name, value, in.Options)
	switch {
	case msg != "":
		d.inputFinding(errs.New("cfg.spec", position(entry.Pos), msg), rankDefaultOptions)
	case len(outside) > 0:
		d.report(entry.Pos, "the default of input %s is not among its options: %s",
			strconv.Quote(name), strings.Join(outside, ", "))
	}
}

func (d *decls) rules(name string, held map[string]yamlutil.Entry, in *model.Input) {
	entry, ok := held["rules"]
	if !ok {
		return
	}

	if _, also := held["options"]; also {
		d.serverHeader(entry.Pos, "header:spec:inputs:"+name+" config these keys cannot be used together: options, rules", 1)
	}
	if _, also := held["default"]; also {
		d.serverHeader(entry.Pos, "header:spec:inputs:"+name+" config these keys cannot be used together: default, rules", 1)
	}
	if gate := d.target.Require(gitlabver.FeatInputsRules); gate != nil {
		d.ownHeader(entry.Pos, "input %s: %s", strconv.Quote(name), gate)
	}

	items, isSequence := yamlutil.Sequence(entry.Value)
	if !isSequence {
		d.serverHeader(entry.Pos, "header:spec:inputs:"+name+":rules config should be an array", 1)

		return
	}

	in.Rules = make([]model.InputRule, 0, len(items))
	for _, item := range items {
		in.Rules = append(in.Rules, d.rule(name, item))
	}
}

func (d *decls) rule(name string, node yamlutil.Node) model.InputRule {
	at := yamlutil.NodePos(d.file, node)
	rule := model.InputRule{Pos: model.At(at.File, at.Line, at.Col)}

	keys, ok := yamlutil.Mapping(d.file, node)
	if !ok {
		d.ruleHeader(at, name, "config should be a hash")

		return rule
	}
	if len(keys) == 0 {
		d.ruleHeader(at, name, "config can't be blank")

		return rule
	}

	faulty := false
	held := make(map[string]yamlutil.Entry, len(keys))
	var unknown []string
	var unknownAt yamlutil.Pos
	for _, key := range keys {
		if !slices.Contains(ruleKeys(), key.Key) {
			if unknown == nil {
				unknownAt = key.Pos
			}
			unknown = append(unknown, key.Key)

			continue
		}
		held[key.Key] = key
	}
	if unknown != nil {
		d.ruleHeader(unknownAt, name, "config contains unknown keys: "+strings.Join(unknown, ", "))
		faulty = true
	}

	if condition, has := held["if"]; has {
		text, isScalar := yamlutil.Scalar(condition.Value)
		if isScalar {
			rule.If = text
		}
		at := position(yamlutil.NodePos(d.file, condition.Value))
		switch hint, verdict := expressionDefect(condition.Value, d.target); verdict {
		case exprInvalid, exprEvalFails, exprTooManyTokens:
			if verdict == exprTooManyTokens {
				verdict = exprInvalid
			}
			e := expressionDiag(ruleLoc(name), at, verdict, hint)
			e.Msg = ruleText(e.Msg)
			d.headerDiag(e)
			faulty = true
		case exprValid:
		}
	}

	options, optionsOK := d.ruleOptions(name, held)
	rule.Options = options
	if !optionsOK {
		faulty = true
	}
	value, hasDefault := held["default"]
	if hasDefault {
		rule.Default, _ = yamlutil.Value(value.Value)
		rule.HasDefault = true
		rule.DefaultPos = model.At(value.Pos.File, value.Pos.Line, value.Pos.Col)
	}
	if faulty {
		return rule
	}

	hasOptions := len(rule.Options) > 0
	if !hasDefault {
		d.ruleHeader(at, name, "rule must define 'options' with at least one value and a 'default'")
	}
	if hasOptions && len(rule.Options) > optionsLimit {
		d.ruleHeader(held["options"].Pos, name, fmt.Sprintf("cannot define more than %d options", optionsLimit))
	}
	if hasOptions && hasDefault && !slices.ContainsFunc(rule.Options, func(option any) bool {
		return rawEqual(option, rule.Default)
	}) {
		d.ruleHeader(value.Pos, name, "default '"+toS(rule.Default)+"' must be one of the options")
	}

	return rule
}

func (d *decls) ruleOptions(name string, held map[string]yamlutil.Entry) ([]any, bool) {
	entry, ok := held["options"]
	if !ok || isNull(entry.Value) {
		return nil, true
	}

	items, isSequence := yamlutil.Sequence(entry.Value)
	if !isSequence {
		d.ruleHeader(entry.Pos, name, "options should be an array")

		return nil, false
	}

	options := make([]any, 0, len(items))
	for _, item := range items {
		value, _ := yamlutil.Value(item)
		options = append(options, value)
	}

	return options, true
}

func ruleLoc(name string) string {
	return "header:spec:inputs:" + name + ":rules:rule"
}

// Rules#errors, v18.11.9-ee: the address is cut at the last word of the name, so my-input becomes my-`input`
func ruleText(text string) string {
	rewrite := regexp.MustCompile(`(?:header:spec:inputs:)?(\w+):rules:rule (?:base |config )?(.+)`)

	return rewrite.ReplaceAllString(strings.ToLower(text), "`${1}` input: ${2}")
}

func (d *decls) ruleHeader(pos yamlutil.Pos, name, rest string) {
	d.headerDiag(errs.New("cfg.spec", position(pos), ruleText(ruleLoc(name)+" "+rest)))
}

// "#{location} #{error}".downcase, v18.11.9-ee
func (d *decls) serverHeader(pos yamlutil.Pos, text string, copies int) {
	e := errs.New("cfg.spec", position(pos), strings.ToLower(text))
	d.headerDiag(e)
	for range copies - 1 {
		d.header = append(d.header, serverFinding{diag: d.diags.Len() - 1, text: e.Msg})
	}
}

func (d *decls) ownHeader(pos yamlutil.Pos, format string, args ...any) {
	d.headerDiag(errs.Newf("cfg.spec", position(pos), format, args...))
}

func (d *decls) headerDiag(e errs.Error) {
	d.diags.Add(e)
	d.headerFailed = true
	d.header = append(d.header, serverFinding{diag: d.diags.Len() - 1, text: e.Msg})
}

func (d *decls) inputFinding(e errs.Error, rank int) {
	d.diags.Add(e)
	d.inputs = append(d.inputs, serverFinding{diag: d.diags.Len() - 1, input: d.input, rank: rank, text: e.Msg})
}

func (d *decls) references(spec *model.Spec) {
	edges := make(map[string][]string, len(spec.Order))
	type below struct {
		at       yamlutil.Pos
		n        int
		from, to string
	}
	var downward []below

	for i, name := range spec.Order {
		in := spec.Inputs[name]
		if in == nil {
			continue
		}
		for r, rule := range in.Rules {
			for _, ref := range d.namedInputs(rule.If) {
				if _, declared := spec.Inputs[ref]; !declared {
					d.refWarn(yamlPos(rule.Pos), "rule %d of input %s references an undefined input %s",
						r+1, strconv.Quote(name), strconv.Quote(ref))

					continue
				}
				if !slices.Contains(edges[name], ref) {
					edges[name] = append(edges[name], ref)
				}
				if slices.Index(spec.Order, ref) > i {
					downward = append(downward, below{at: yamlPos(rule.Pos), n: r + 1, from: name, to: ref})
				}
			}
		}
	}

	for _, b := range downward {
		if reaches(edges, b.to, b.from) {
			continue
		}
		d.refWarn(b.at, "rule %d of input %s reads input %s, which is declared below it: GitLab evaluates the inputs "+
			"in declaration order, so the rule sees %s only when a value is passed for it",
			b.n, strconv.Quote(b.from), strconv.Quote(b.to), strconv.Quote(b.to))
	}

	d.cycles(spec, edges)
}

func reaches(edges map[string][]string, from, to string) bool {
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if name == to {
			return true
		}
		for _, next := range edges[name] {
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}

	return false
}

func (d *decls) cycles(spec *model.Spec, edges map[string][]string) {
	const (
		unseen = iota
		onStack
		done
	)

	state := make(map[string]int, len(spec.Order))
	var stack []string

	var walk func(name string)
	walk = func(name string) {
		state[name] = onStack
		stack = append(stack, name)
		for _, next := range edges[name] {
			switch state[next] {
			case onStack:
				at := model.Position{}
				if in := spec.Inputs[next]; in != nil {
					at = in.Pos
				}
				d.refWarn(yamlPos(at), "the rules of input %s form a cycle: %s",
					strconv.Quote(next), cycleText(stack, next))
			case unseen:
				walk(next)
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = done
	}

	for _, name := range spec.Order {
		if state[name] == unseen {
			walk(name)
		}
	}
}

func (d *decls) namedInputs(condition string) []string {
	if condition == "" {
		return nil
	}

	tokens, err := rules.Lex(condition, d.target)
	if err != nil {
		return nil
	}

	var out []string
	for _, tok := range tokens {
		if tok.Kind == rules.KindInput && !slices.Contains(out, tok.Value) {
			out = append(out, tok.Value)
		}
	}

	return out
}

func cycleText(stack []string, start string) string {
	from := max(slices.Index(stack, start), 0)

	names := make([]string, 0, len(stack)-from+1)
	for _, name := range stack[from:] {
		names = append(names, strconv.Quote(name))
	}
	names = append(names, strconv.Quote(start))

	return strings.Join(names, " -> ")
}

func yamlPos(p model.Position) yamlutil.Pos {
	return yamlutil.Pos{File: p.File, Line: p.Line, Col: p.Col}
}

func isNull(n yamlutil.Node) bool {
	if n == nil {
		return true
	}
	value, decoded := yamlutil.Value(n)

	return decoded && value == nil
}

func (d *decls) report(pos yamlutil.Pos, format string, args ...any) {
	d.diags.Addf("cfg.spec", position(pos), format, args...)
}

func (d *decls) warn(pos yamlutil.Pos, format string, args ...any) {
	d.warns.Addf("cfg.spec", position(pos), format, args...)
}

func (d *decls) refWarn(pos yamlutil.Pos, format string, args ...any) {
	d.warns.Addf("cfg.inputrefs", position(pos), format, args...)
}

func isType(target gitlabver.Target, t model.InputType, value any) bool {
	switch t {
	case model.InputTypeNumber:
		_, ok := number(coerce(value))

		return ok
	case model.InputTypeBoolean:
		_, ok := coerce(value).(bool)

		return ok
	case model.InputTypeArray:
		_, ok := coerce(value).([]any)

		return ok
	case model.InputTypeString:
		_, ok := value.(string)

		return ok || target.Supports(gitlabver.FeatInputsStringAnyValue)
	default:
		return true
	}
}

func coerce(value any) any {
	text, isString := value.(string)
	if !isString {
		return value
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return value
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return value
	}

	return jsonNumbers(out)
}

func jsonNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		text := v.String()
		if !strings.ContainsAny(text, ".eE") {
			if i, err := strconv.ParseInt(text, 10, 64); err == nil {
				return i
			}
			if u, err := strconv.ParseUint(text, 10, 64); err == nil {
				return u
			}
			if i, ok := new(big.Int).SetString(text, 10); ok {
				return i
			}
		}
		f, _ := v.Float64()

		return f
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = jsonNumbers(item)
		}

		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out[key] = jsonNumbers(v[key])
		}

		return out
	}

	return value
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case int64:
		return float64(v), true
	case uint64:
		return float64(v), true
	case *big.Int:
		f, _ := new(big.Float).SetInt(v).Float64()

		return f, true
	case float64:
		return v, true
	default:
		return 0, false
	}
}

func notInOptions(t model.InputType, value any, options []any) []string {
	values := []any{coerceForType(t, value)}
	if t == model.InputTypeArray {
		values, _ = coerce(value).([]any)
	}

	var outside []string
	for _, one := range values {
		if !allowed(t, one, options) {
			outside = append(outside, render(one))
		}
	}

	return outside
}

func allowed(t model.InputType, value any, options []any) bool {
	for _, option := range options {
		if t == model.InputTypeString {
			if render(option) == render(value) {
				return true
			}

			continue
		}
		if same(option, value) {
			return true
		}
	}

	return false
}

func same(a, b any) bool {
	na, aIsNumber := number(a)
	nb, bIsNumber := number(b)
	if aIsNumber || bIsNumber {
		return aIsNumber && bIsNumber && na == nb
	}

	return render(a) == render(b) && kindOf(a) == kindOf(b)
}

func rawEqual(a, b any) bool {
	na, aIsNumber := number(a)
	nb, bIsNumber := number(b)
	if aIsNumber || bIsNumber {
		return aIsNumber && bIsNumber && na == nb
	}

	switch x := a.(type) {
	case []any:
		y, ok := b.([]any)

		return ok && slices.EqualFunc(x, y, rawEqual)
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for _, key := range slices.Sorted(maps.Keys(x)) {
			other, has := y[key]
			if !has || !rawEqual(x[key], other) {
				return false
			}
		}

		return true
	}

	return reflect.DeepEqual(a, b)
}

func outsideOptions(t model.InputType, name string, value any, options []any) (string, []string) {
	outside := notInOptions(t, value, options)
	if len(outside) == 0 {
		return "", nil
	}

	switch t {
	case model.InputTypeString:
		return fmt.Sprintf("`%s` input: `%s` cannot be used because it is not in the list of allowed options",
			name, toS(coerceForType(t, value))), outside
	case model.InputTypeNumber:
		return fmt.Sprintf("`%s` input: `%s` cannot be used because it is not in the list of the allowed options",
			name, toS(coerce(value))), outside
	case model.InputTypeBoolean, model.InputTypeArray:
	}

	return "", outside
}

func typeTakesNoOptions(name string, target gitlabver.Target) string {
	types := names(optionTypes(target))
	joined := list(types)
	if len(types) > 2 {
		joined = strings.Join(types[:len(types)-1], ", ") + ", and " + types[len(types)-1]
	}

	return fmt.Sprintf("`%s` input: Options can only be used with %s inputs", name, joined)
}

func kindOf(value any) string {
	switch value.(type) {
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case nil:
		return "null"
	default:
		return "other"
	}
}

func render(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int64, uint64, *big.Int:
		text, _ := yamlutil.IntegerText(v)

		return text
	case float64:
		return yamlutil.RubyFloat(v)
	case nil:
		return ""
	default:
		return "value"
	}
}

func source(n yamlutil.Node, text string) string {
	if _, isScalar := yamlutil.Scalar(n); isScalar {
		return strconv.Quote(text)
	}
	if _, isSequence := yamlutil.Sequence(n); isSequence {
		return "a sequence"
	}

	return "a mapping"
}

func optionTypes(t gitlabver.Target) []model.InputType {
	out := []model.InputType{model.InputTypeString, model.InputTypeNumber}
	if t.Supports(gitlabver.FeatInputsArrayOptions) {
		out = append(out, model.InputTypeArray)
	}

	return out
}

func names(types []model.InputType) []string {
	out := make([]string, 0, len(types))
	for _, t := range types {
		out = append(out, string(t))
	}

	return out
}

func article(t model.InputType) string {
	switch t {
	case model.InputTypeArray:
		return "an array"
	case model.InputTypeNumber:
		return "a number"
	case model.InputTypeBoolean:
		return "a boolean"
	case model.InputTypeString:
		return "a string"
	default:
		return "a " + string(t)
	}
}

func list(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	default:
		return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
	}
}
