package resolve

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const maxFunctions = 3

const textBuiltText = "interpolation builds more than 64 MiB of text in the configuration"

// Template::MAX_BLOCKS and Access::MAX_INDICES, v18.11.9-ee
const (
	maxBlocks  = 10_000
	maxIndices = 5
)

type InterpOptions struct {
	Values    map[string]any
	Target    gitlabver.Target
	Variables ConfigVariables
	Budget    *yamlutil.InputBudget
}

type InterpResult struct {
	Body     yamlutil.Node
	Warnings errs.List
	// Read by expand_vars: what makes the body differ between profiles
	Variables []string
}

func Interpolate(file string, body yamlutil.Node, opts InterpOptions) (InterpResult, errs.List) {
	if opts.Budget == nil {
		opts.Budget = yamlutil.NewInputBudget()
	}
	i := &interp{file: file, values: opts.Values, target: opts.Target, vars: opts.Variables.once(), budget: opts.Budget}
	if at, over := tooManyBlocks(file, body); over {
		i.report(at, "too many interpolation blocks")

		return InterpResult{Body: body}, i.diags
	}
	out, refused := yamlutil.MapScalars(file, body, opts.Budget, i.scalar)
	i.diags.Append(refused)

	return InterpResult{Body: out, Warnings: i.warns, Variables: slices.Sorted(maps.Keys(i.reads))}, i.diags
}

type interp struct {
	file   string
	values map[string]any
	target gitlabver.Target
	vars   ConfigVariables
	budget *yamlutil.InputBudget
	diags  errs.List
	warns  errs.List
	reads  map[string]bool
	blocks map[string]block
}

type block struct {
	value any
	text  string
}

func (i *interp) read(name string) {
	if i.vars == nil {
		return
	}
	if i.reads == nil {
		i.reads = map[string]bool{}
	}
	i.reads[name] = true
}

// BLOCK_REGEXP transcribed, not improved: "$[[ a ]]" and a block broken across lines stay text, ADR-0116
func blockPattern() *regexp.Regexp {
	return regexp.MustCompile(`\$\[\[\s*(\S.*?\S)\s*\]\]`)
}

func tooManyBlocks(file string, body yamlutil.Node) (yamlutil.Pos, bool) {
	seen := make(map[string]bool)
	var at yamlutil.Pos
	over := false
	_, _ = yamlutil.MapScalars(file, body, yamlutil.NewInputBudget(), func(text string, pos yamlutil.Pos, _ bool) (any, bool) {
		if over {
			return nil, false
		}
		for _, m := range blockPattern().FindAllStringIndex(text, -1) {
			seen[text[m[0]:m[1]]] = true
			if len(seen) > maxBlocks {
				at, over = pos, true

				break
			}
		}

		return nil, false
	})

	return at, over
}

func (i *interp) scalar(text string, pos yamlutil.Pos, key bool) (any, bool) {
	blocks := blockPattern().FindAllStringSubmatchIndex(text, -1)
	if len(blocks) == 0 {
		return nil, false
	}

	if !key && len(blocks) == 1 && blocks[0][0] == 0 && blocks[0][1] == len(text) {
		b, ok := i.block(text[blocks[0][2]:blocks[0][3]], pos)
		if !ok {
			return nil, false
		}

		return b.value, true
	}
	if i.budget.Exhausted() {
		return nil, false
	}

	parts := make([]string, 0, 2*len(blocks)+1)
	last := 0
	for _, m := range blocks {
		part := text[m[0]:m[1]]
		if b, ok := i.printed(text[m[2]:m[3]], pos); ok {
			part = b
		}
		if !i.builds(m[0]-last+len(part), pos) {
			return nil, false
		}
		parts = append(parts, text[last:m[0]], part)
		last = m[1]
	}
	if !i.builds(len(text)-last, pos) {
		return nil, false
	}
	parts = append(parts, text[last:])

	return strings.Join(parts, ""), true
}

func (i *interp) builds(size int, pos yamlutil.Pos) bool {
	reported := i.budget.Exhausted()
	fits := i.budget.TakeText(size)
	if !fits && !reported {
		i.report(pos, textBuiltText)
	}

	return fits
}

// Template#interpolate_blocks: a block written many times is evaluated once
func (i *interp) block(data string, pos yamlutil.Pos) (block, bool) {
	if b, known := i.blocks[data]; known {
		return b, true
	}
	value, ok := i.eval(data, pos)
	if !ok {
		return block{}, false
	}
	b := block{value: value}
	i.keep(data, b)

	return b, true
}

func (i *interp) printed(data string, pos yamlutil.Pos) (string, bool) {
	b, ok := i.block(data, pos)
	if ok && b.text == "" {
		b.text = toS(b.value)
		i.keep(data, b)
	}

	return b.text, ok
}

func (i *interp) keep(data string, b block) {
	if i.blocks == nil {
		i.blocks = map[string]block{}
	}
	i.blocks[data] = b
}

func (i *interp) eval(data string, pos yamlutil.Pos) (any, bool) {
	parts := strings.Split(data, "|")
	value, ok := i.access(strings.TrimSpace(parts[0]), pos)
	if !ok {
		return nil, false
	}

	calls := make([]string, 0, len(parts))
	for _, part := range parts[1:] {
		if call := strings.TrimSpace(part); call != "" {
			calls = append(calls, call)
		}
	}
	if len(calls) > maxFunctions {
		i.report(pos, "too many functions in interpolation block")

		return nil, false
	}

	for at, call := range calls {
		value, ok = i.apply(call, value, pos, at == len(calls)-1)
		if !ok {
			return nil, false
		}
	}

	return value, true
}

func (i *interp) access(path string, pos yamlutil.Pos) (any, bool) {
	segments := strings.Split(path, ".")
	if len(segments) < 2 {
		i.report(pos, "invalid pattern used for interpolation. valid pattern is $[[ inputs.input ]]")

		return nil, false
	}
	indices := regexp.MustCompile(`\[\d+\]`)
	for _, segment := range segments {
		if len(indices.FindAllStringIndex(segment, -1)) > maxIndices {
			i.report(pos, "too many array indices in `%s` (maximum depth: %d)", path, maxIndices)

			return nil, false
		}
	}

	var current any = map[string]any{"inputs": i.values}
	for _, segment := range segments {
		holder, isMap := current.(map[string]any)
		if !isMap {
			i.unknown(pos, segment, path)

			return nil, false
		}
		value, found := holder[segment]
		if !found {
			i.unknown(pos, segment, path)

			return nil, false
		}
		current = value
	}

	return current, true
}

func (i *interp) apply(call string, value any, pos yamlutil.Pos, last bool) (any, bool) {
	for _, fn := range interpFunctions(i.vars, i.read) {
		if fn.gated && !i.target.Supports(fn.feature) {
			continue
		}
		args := fn.pattern.FindStringSubmatch(call)
		if args == nil {
			continue
		}

		text, isString := value.(string)
		if !isString {
			i.report(pos, "error in `%s` function: invalid input type: %s can only be used with string inputs", fn.name, fn.name)

			return nil, false
		}
		if fn.returnsList && !last {
			i.report(pos, "%s() must be the last function in a chain (it returns an array, not a string)", fn.name)

			return nil, false
		}

		if fn.size != nil && !i.builds(fn.size(text), pos) {
			return nil, false
		}
		out, err := fn.apply(text, args[1:])
		if err != nil {
			i.report(pos, "error in `%s` function: %s", fn.name, err)

			return nil, false
		}

		return out, true
	}

	i.noFunction(pos, call)

	return nil, false
}

type interpFunction struct {
	name        string
	pattern     *regexp.Regexp
	feature     gitlabver.Feature
	gated       bool // the zero Feature is a real feature
	returnsList bool
	size        func(in string) int // nil where the result shares the text of the input
	apply       func(in string, args []string) (any, error)
}

func interpFunctions(env ConfigVariables, read func(name string)) []interpFunction {
	return []interpFunction{
		{
			name:    "expand_vars",
			pattern: regexp.MustCompile(`^expand_vars$`),
			size:    func(in string) int { return expandedSize(in, env) },
			apply:   expandVars(env, read),
		},
		{
			name:    "truncate",
			pattern: regexp.MustCompile(`^truncate\(\s*(\d+)\s*,\s*(\d+)\s*\)?$`),
			apply:   truncate,
		},
		{
			name:    "posix_escape",
			pattern: regexp.MustCompile(`^posix_escape$`),
			feature: gitlabver.FeatInterpPosixEscape,
			gated:   true,
			size:    escapedSize,
			apply:   posixEscape,
		},
		{
			name:        "split",
			pattern:     regexp.MustCompile(`^split\('([^']*)'\)$`),
			feature:     gitlabver.FeatInterpSplit,
			gated:       true,
			returnsList: true,
			apply:       splitInput,
		},
	}
}

func expandVars(env ConfigVariables, read func(name string)) func(in string, _ []string) (any, error) {
	return func(in string, _ []string) (any, error) {
		refs := vars.Refs(in, vars.SidePattern)
		if len(refs) == 0 {
			return in, nil
		}
		c := env.get()
		for _, ref := range refs {
			read(ref.Name)
			if v, ok := c.Lookup(ref.Name); ok && v.Masked {
				return nil, errors.New("variable expansion error: masked variables cannot be expanded")
			}
		}
		lookup := func(name string) (string, bool) {
			read(name)

			return c.Value(name)
		}
		out, _, _ := vars.Expand(in, vars.SidePattern, lookup, vars.Options{})

		return out, nil
	}
}

func expandedSize(in string, env ConfigVariables) int {
	refs := vars.Refs(in, vars.SidePattern)
	if len(refs) == 0 {
		return 0
	}
	c := env.get()
	size := len(in)
	for _, ref := range refs {
		if value, ok := c.Value(ref.Name); ok {
			size += len(value) - len(ref.Text)
		}
	}

	return size
}

func truncate(in string, args []string) (any, error) {
	offset, err := strconv.Atoi(args[0])
	if err != nil {
		return nil, fmt.Errorf("invalid argument: %s is not a number", strconv.Quote(args[0]))
	}
	length, err := strconv.Atoi(args[1])
	if err != nil {
		return nil, fmt.Errorf("invalid argument: %s is not a number", strconv.Quote(args[1]))
	}

	from := characters(in, offset)

	return in[from : from+characters(in[from:], length)], nil
}

func characters(text string, count int) int {
	for at := range text {
		if count == 0 {
			return at
		}
		count--
	}

	return len(text)
}

func posixEscape(in string, _ []string) (any, error) {
	if in == "" {
		return "''", nil
	}
	var out strings.Builder
	for _, r := range in {
		switch {
		case r == '\n':
			out.WriteString("'\n'")
		case shellSafe(r):
			out.WriteRune(r)
		default:
			out.WriteByte('\\')
			out.WriteRune(r)
		}
	}

	return out.String(), nil
}

func escapedSize(in string) int {
	size := max(len(in), len("''"))
	for _, r := range in {
		switch {
		case r == '\n':
			size += len("''")
		case !shellSafe(r):
			size++
		}
	}

	return size
}

func shellSafe(r rune) bool {
	switch {
	case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		return true
	case strings.ContainsRune(`_-.,:+/@`, r):
		return true
	default:
		return false
	}
}

func splitInput(in string, args []string) (any, error) {
	if args[0] == "" {
		return nil, fmt.Errorf("invalid argument: separator cannot be empty")
	}
	out := make([]any, 0)
	for _, piece := range strings.Split(in, args[0]) {
		if trimmed := strings.TrimSpace(piece); trimmed != "" {
			out = append(out, trimmed)
		}
	}

	return out, nil
}

func toS(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int64, uint64, *big.Int:
		text, _ := yamlutil.IntegerText(v)

		return text
	case float64:
		return formatNumber(v)
	case []any:
		return inspectList(v)
	case map[string]any:
		return inspectHash(v)
	default:
		return fmt.Sprint(v)
	}
}

func inspectList(items []any) string {
	var out strings.Builder
	out.WriteByte('[')
	for at, item := range items {
		if at > 0 {
			out.WriteString(", ")
		}
		out.WriteString(inspectValue(item))
	}
	out.WriteByte(']')

	return out.String()
}

func inspectHash(pairs map[string]any) string {
	var out strings.Builder
	out.WriteByte('{')
	for at, key := range slices.Sorted(maps.Keys(pairs)) {
		if at > 0 {
			out.WriteString(", ")
		}
		out.WriteString(yamlutil.RubyInspect(key))
		out.WriteString("=>")
		out.WriteString(inspectValue(pairs[key]))
	}
	out.WriteByte('}')

	return out.String()
}

func inspectValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "nil"
	case string:
		return yamlutil.RubyInspect(v)
	default:
		return toS(v)
	}
}

func formatNumber(v float64) string {
	return yamlutil.RubyFloat(v)
}

func (i *interp) unknown(pos yamlutil.Pos, segment, path string) {
	i.report(pos, "unknown interpolation provided: `%s` in `%s`", segment, path)
}

func (i *interp) noFunction(pos yamlutil.Pos, call string) {
	diag := errs.Newf("cfg.interp", position(pos),
		"no function matching `%s`: check that the function name, arguments, and types are correct", call)

	name, _, _ := strings.Cut(call, "(")
	for _, fn := range interpFunctions(i.vars, i.read) {
		if fn.name != strings.TrimSpace(name) || !fn.gated || i.target.Supports(fn.feature) {
			continue
		}
		diag = diag.WithHint(fmt.Sprintf("the %s interpolation function is available since GitLab %s, target version is %s",
			fn.name, i.target.Since(fn.feature), i.target.Version))
	}

	i.diags.Add(diag)
}

func (i *interp) report(pos yamlutil.Pos, format string, args ...any) {
	i.diags.Addf("cfg.interp", position(pos), format, args...)
}
