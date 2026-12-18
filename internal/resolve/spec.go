package resolve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"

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

	return SpecResult{Spec: spec, Warnings: d.warns}, d.diags
}

type SpecResult struct {
	Spec     *model.Spec
	Warnings errs.List
}

type decls struct {
	file   string
	target gitlabver.Target
	diags  errs.List
	warns  errs.List
}

func (d *decls) read(h *yamlutil.SpecHeader) *model.Spec {
	if isNull(h.Node) {
		return nil
	}

	entries, ok := yamlutil.Mapping(d.file, h.Node)
	if !ok {
		d.report(yamlutil.NodePos(d.file, h.Node), "spec: is not a mapping of keys")

		return nil
	}

	var inputs yamlutil.Entry
	for _, entry := range entries {
		if entry.Key == "inputs" {
			inputs = entry
		}
	}
	if inputs.Key == "" || isNull(inputs.Value) {
		return nil
	}

	declared, ok := yamlutil.Mapping(d.file, inputs.Value)
	if !ok {
		d.report(inputs.Pos, "spec:inputs is not a mapping of input names")

		return nil
	}

	spec := &model.Spec{Inputs: make(map[string]*model.Input, len(declared))}
	for _, entry := range declared {
		spec.Order = append(spec.Order, entry.Key)
		spec.Inputs[entry.Key] = d.input(entry)
	}
	d.references(spec)

	return spec
}

func (d *decls) input(entry yamlutil.Entry) *model.Input {
	in := &model.Input{
		Type: model.InputTypeString,
		Pos:  model.At(entry.Pos.File, entry.Pos.Line, entry.Pos.Col),
	}

	if isNull(entry.Value) {
		return in
	}
	keys, ok := yamlutil.Mapping(d.file, entry.Value)
	if !ok {
		d.report(entry.Pos, "input %s is not a mapping of keys", strconv.Quote(entry.Key))

		return in
	}

	held := make(map[string]yamlutil.Entry, len(keys))
	for _, key := range keys {
		if !slices.Contains(declKeys(), key.Key) {
			d.report(key.Pos, "input %s does not take a key %s; a declaration takes %s",
				strconv.Quote(entry.Key), strconv.Quote(key.Key), list(declKeys()))

			continue
		}
		held[key.Key] = key
	}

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
		d.report(entry.Pos, "input %s declares an unknown type, %s; the types are %s",
			strconv.Quote(name), source(entry.Value, text), list(typeNames()))

		return model.InputTypeString
	}

	if declared == model.InputTypeArray {
		if gate := d.target.Require(gitlabver.FeatInputsArray); gate != nil {
			d.report(entry.Pos, "input %s: %s", strconv.Quote(name), gate)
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
		d.report(entry.Pos, "the description of input %s is not a scalar", strconv.Quote(name))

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
		d.report(entry.Pos, "`%s` input: RegEx validation can only be used with string inputs", name)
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
		d.report(entry.Pos, "the regex of input %s does not compile: %s",
			strconv.Quote(name), compileReason(err))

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
		d.report(entry.Pos, "header:spec:inputs:%s input options should be an array", name)

		return
	}

	if !slices.Contains(optionTypes(d.target), in.Type) {
		d.report(entry.Pos, "%s", typeTakesNoOptions(name, d.target))
	}
	if len(items) > optionsLimit {
		d.report(entry.Pos, "input %s declares %d options; GitLab takes at most %d",
			strconv.Quote(name), len(items), optionsLimit)
	}

	in.Options = make([]any, 0, len(items))
	for _, item := range items {
		value, decoded := yamlutil.Value(item)
		if decoded && value == nil {
			d.report(yamlutil.NodePos(d.file, item),
				"the options of input %s hold a null value", strconv.Quote(name))
		}
		in.Options = append(in.Options, value)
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
		d.report(entry.Pos, "the default of input %s is not %s",
			strconv.Quote(name), article(in.Type))
	}
	if in.Options == nil || !slices.Contains(optionTypes(d.target), in.Type) {
		return
	}
	msg, outside := outsideOptions(in.Type, name, value, in.Options)
	switch {
	case msg != "":
		d.report(entry.Pos, "%s", msg)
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
		d.report(entry.Pos, "header:spec:inputs:%s config these keys cannot be used together: options, rules", name)
	}
	if _, also := held["default"]; also {
		d.report(entry.Pos, "header:spec:inputs:%s config these keys cannot be used together: default, rules", name)
	}
	if gate := d.target.Require(gitlabver.FeatInputsRules); gate != nil {
		d.report(entry.Pos, "input %s: %s", strconv.Quote(name), gate)
	}

	items, isSequence := yamlutil.Sequence(entry.Value)
	if !isSequence {
		d.report(entry.Pos, "the rules of input %s are not a sequence", strconv.Quote(name))

		return
	}

	in.Rules = make([]model.InputRule, 0, len(items))
	for i, item := range items {
		in.Rules = append(in.Rules, d.rule(name, i+1, item, in))
	}
}

func (d *decls) rule(name string, n int, node yamlutil.Node, in *model.Input) model.InputRule {
	at := yamlutil.NodePos(d.file, node)
	rule := model.InputRule{Pos: model.At(at.File, at.Line, at.Col)}

	keys, ok := yamlutil.Mapping(d.file, node)
	if !ok {
		d.report(at, "rule %d of input %s is not a mapping of keys", n, strconv.Quote(name))

		return rule
	}
	if len(keys) == 0 {
		d.report(at, "`%s` input: can't be blank", name)

		return rule
	}

	faulty := false
	held := make(map[string]yamlutil.Entry, len(keys))
	for _, key := range keys {
		if !slices.Contains(ruleKeys(), key.Key) {
			d.report(key.Pos, "rule %d of input %s does not take a key %s; a rule takes %s",
				n, strconv.Quote(name), strconv.Quote(key.Key), list(ruleKeys()))
			faulty = true

			continue
		}
		held[key.Key] = key
	}

	if condition, has := held["if"]; has {
		text, isScalar := yamlutil.Scalar(condition.Value)
		if isScalar {
			rule.If = text
		}
		addr := "`" + name + "` input:"
		at := position(yamlutil.NodePos(d.file, condition.Value))
		switch hint, verdict := expressionDefect(condition.Value, d.target); verdict {
		case exprInvalid, exprEvalFails:
			d.diags.Add(expressionDiag(addr, at, verdict, hint))
			faulty = true
		case exprTooManyTokens:
			d.warns.Add(tokensDiag(addr, at, hint))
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
		d.report(at, "`%s` input: rule must define 'options' with at least one value and a 'default'", name)
	}
	if hasOptions && len(rule.Options) > optionsLimit {
		d.report(held["options"].Pos, "`%s` input: cannot define more than %d options", name, optionsLimit)
	}
	if hasOptions && hasDefault && !slices.ContainsFunc(rule.Options, func(option any) bool {
		return rawEqual(option, rule.Default)
	}) {
		d.report(value.Pos, "`%s` input: default '%s' must be one of the options", name, toS(rule.Default))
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
		d.report(entry.Pos, "`%s` input: options should be an array", name)

		return nil, false
	}

	options := make([]any, 0, len(items))
	for _, item := range items {
		value, _ := yamlutil.Value(item)
		options = append(options, value)
	}

	return options, true
}

func (d *decls) references(spec *model.Spec) {
	edges := make(map[string][]string, len(spec.Order))

	for _, name := range spec.Order {
		in := spec.Inputs[name]
		if in == nil {
			continue
		}
		for i, rule := range in.Rules {
			for _, ref := range d.namedInputs(rule.If) {
				if _, declared := spec.Inputs[ref]; !declared {
					d.report(yamlPos(rule.Pos), "rule %d of input %s references an undefined input %s",
						i+1, strconv.Quote(name), strconv.Quote(ref))

					continue
				}
				if !slices.Contains(edges[name], ref) {
					edges[name] = append(edges[name], ref)
				}
			}
		}
	}

	d.cycles(spec, edges)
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
				d.report(yamlPos(at), "the rules of input %s form a cycle: %s",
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
	return fmt.Sprintf("`%s` input: Options can only be used with %s inputs",
		name, list(names(optionTypes(target))))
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
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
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

func typeNames() []string {
	return names(model.InputTypes())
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
