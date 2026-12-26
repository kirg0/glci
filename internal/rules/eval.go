package rules

import (
	"errors"
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/yamlutil"
)

type Env interface {
	Variable(name string) any
	Input(name string) any
}

type MapEnv struct {
	Variables map[string]string
	Inputs    map[string]any
}

func (e MapEnv) Variable(name string) any {
	if v, ok := e.Variables[name]; ok {
		return v
	}
	return nil
}

func (e MapEnv) Input(name string) any {
	if v, ok := e.Inputs[name]; ok {
		return v
	}
	return nil
}

type Regexp struct {
	re *regexp.Regexp
}

type EvalError struct {
	Offset int
	Msg    string
}

func (e *EvalError) Error() string {
	return e.Msg + " at offset " + strconv.Itoa(e.Offset)
}

const msgInvalidRegexp = "Invalid regular expression!"

var rubySyntaxPattern = regexp.MustCompile(`(?m)^/(?P<regexp>.*)/(?P<flags>[ismU]*)$`)

func fabricate(text string) (*Regexp, bool) {
	m := rubySyntaxPattern.FindStringSubmatch(text)
	if m == nil {
		return nil, false
	}
	body, flags := m[1], m[2]
	if flags != "" {
		body = "(?" + flags + ")" + body
	}
	re, err := regexp.Compile(body)
	if err != nil {
		return nil, false
	}
	return &Regexp{re: re}, true
}

func patternSource(tok Token) string {
	return "/" + tok.Value + "/" + tok.Flags
}

func validPattern(tok Token) bool {
	_, ok := fabricate(patternSource(tok))
	return ok
}

func Eval(n *Node, env Env) (any, error) {
	if n == nil {
		return nil, nil
	}
	tok := n.Token
	switch tok.Kind {
	case KindVariable:
		return env.Variable(tok.Value), nil
	case KindInput:
		return env.Input(tok.Value), nil
	case KindString:
		return tok.Value, nil
	case KindNull:
		return nil, nil
	case KindBoolean:
		return tok.Value == "true", nil
	case KindPattern:
		re, ok := fabricate(patternSource(tok))
		if !ok {
			return nil, &SyntaxError{Offset: tok.Offset, Msg: msgInvalidRegexp}
		}
		return re, nil
	case KindEquals, KindNotEquals:
		return evalEquals(n, env)
	case KindMatches, KindNotMatches:
		return evalMatches(n, env)
	case KindAnd, KindOr:
		return evalLogical(n, env)
	case KindNot:
		v, err := Eval(n.Operand, env)
		if err != nil {
			return nil, err
		}
		return !Present(v), nil
	case KindParenOpen, KindParenClose:
	}
	return nil, &ParseError{Offset: tok.Offset, Msg: msgUnprocessable + string(rubyType(tok.Kind)), Class: ClassParse}
}

// ComparedVariables names the variables whose value, not only its presence, decides a comparison of the expression
func ComparedVariables(n *Node) []string {
	if n == nil {
		return nil
	}
	var out []string
	add := func(names []string) {
		for _, name := range names {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	switch n.Token.Kind {
	case KindEquals, KindNotEquals, KindMatches, KindNotMatches:
		if !presenceOperand(n.Right) {
			add(resultVariables(n.Left))
		}
		if !presenceOperand(n.Left) {
			add(resultVariables(n.Right))
		}
	default:
	}
	for _, child := range []*Node{n.Operand, n.Left, n.Right} {
		add(ComparedVariables(child))
	}
	return out
}

func presenceOperand(n *Node) bool {
	return n.Token.Kind == KindNull || (n.Token.Kind == KindString && n.Token.Value == "")
}

// && and || give one of their operands, not a boolean
func resultVariables(n *Node) []string {
	switch n.Token.Kind {
	case KindVariable:
		return []string{n.Token.Value}
	case KindAnd, KindOr:
		return append(resultVariables(n.Left), resultVariables(n.Right)...)
	default:
		return nil
	}
}

func evalBoth(n *Node, env Env) (left, right any, err error) {
	left, err = Eval(n.Left, env)
	if err != nil {
		return nil, nil, err
	}
	right, err = Eval(n.Right, env)
	if err != nil {
		return nil, nil, err
	}
	return left, right, nil
}

func evalEquals(n *Node, env Env) (any, error) {
	left, right, err := evalBoth(n, env)
	if err != nil {
		return nil, err
	}
	_, leftRegexp := left.(*Regexp)
	if _, rightRegexp := right.(*Regexp); leftRegexp && !rightRegexp {
		op := "=="
		if n.Token.Kind == KindNotEquals {
			op = "!="
		}
		return nil, &EvalError{
			Offset: minOffset(n.Right),
			Msg: "the left operand of " + op + " is a regular expression and the right one is " + rubyKind(right) +
				"; GitLab compares a regular expression only with another regular expression",
		}
	}
	eq := compareWithCoercion(left, right)
	if n.Token.Kind == KindNotEquals {
		return !eq, nil
	}
	return eq, nil
}

func compareWithCoercion(left, right any) bool {
	_, lb := left.(bool)
	_, ls := left.(string)
	_, rb := right.(bool)
	_, rs := right.(string)
	if (lb && rs) || (ls && rb) {
		return rubyToS(left) == rubyToS(right)
	}
	return rubyEqual(left, right)
}

func evalMatches(n *Node, env Env) (any, error) {
	text, right, err := evalBoth(n, env)
	if err != nil {
		return nil, err
	}
	negate := n.Token.Kind == KindNotMatches
	if !truthy(right) {
		return negate, nil
	}
	pattern, err := buildAndEvaluate(right, minOffset(n.Right))
	if err != nil {
		return nil, err
	}
	found := scanFound(pattern, rubyToS(text))
	if negate {
		return !found, nil
	}
	return found, nil
}

func buildAndEvaluate(data any, offset int) (any, error) {
	switch v := data.(type) {
	case *Regexp:
		return v, nil
	case string:
		if re, ok := fabricate(strings.ReplaceAll(v, `\/`, `/`)); ok {
			return re, nil
		}
		return v, nil
	}
	return nil, &EvalError{
		Offset: offset,
		Msg:    "the right operand of a match is " + rubyKind(data) + ", which is neither a string nor a regular expression",
	}
}

func scanFound(pattern any, text string) bool {
	switch p := pattern.(type) {
	case *Regexp:
		return p.re.MatchString(text)
	case string:
		return strings.Contains(p, text)
	}
	return false
}

func evalLogical(n *Node, env Env) (any, error) {
	left, err := Eval(n.Left, env)
	if err != nil {
		return nil, err
	}
	if truthy(left) == (n.Token.Kind == KindOr) {
		return left, nil
	}
	return Eval(n.Right, env)
}

func Truthful(n *Node, env Env) (bool, error) {
	v, err := Eval(n, env)
	if err != nil {
		var ee *EvalError
		if errors.As(err, &ee) {
			return false, err
		}
		return false, nil
	}
	return Present(v), nil
}

func Present(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return !yamlutil.RubyBlank(x)
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	}
	return true
}

func rubyEqual(left, right any) bool {
	if ln, ok := toNumber(left); ok {
		rn, ok := toNumber(right)
		return ok && ln.equal(rn)
	}
	switch l := left.(type) {
	case nil:
		return right == nil
	case string:
		r, ok := right.(string)
		return ok && l == r
	case bool:
		r, ok := right.(bool)
		return ok && l == r
	case []any:
		r, ok := right.([]any)
		return ok && slices.EqualFunc(l, r, rubyEqual)
	case map[string]any:
		r, ok := right.(map[string]any)
		if !ok || len(l) != len(r) {
			return false
		}
		for k, lv := range l {
			rv, has := r[k]
			if !has || !rubyEqual(lv, rv) {
				return false
			}
		}
		return true
	case *Regexp:
		r, ok := right.(*Regexp)
		return ok && l.re.String() == r.re.String()
	}
	return false
}

type number struct {
	isFloat bool
	i       *big.Int
	f       float64
}

func toNumber(v any) (number, bool) {
	switch x := v.(type) {
	case int:
		return number{i: big.NewInt(int64(x))}, true
	case int64:
		return number{i: big.NewInt(x)}, true
	case uint64:
		return number{i: new(big.Int).SetUint64(x)}, true
	case *big.Int:
		return number{i: x}, true
	case float64:
		return number{isFloat: true, f: x}, true
	}
	return number{}, false
}

func (a number) equal(b number) bool {
	switch {
	case a.isFloat && b.isFloat:
		return a.f == b.f
	case a.isFloat:
		return b.equalFloat(a.f)
	case b.isFloat:
		return a.equalFloat(b.f)
	}
	return a.i.Cmp(b.i) == 0
}

func (a number) equalFloat(f float64) bool {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return false
	}
	whole, _ := big.NewFloat(f).Int(nil)
	return whole.Cmp(a.i) == 0
}

func rubyKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case []any:
		return "an array"
	case map[string]any:
		return "a hash"
	}
	if n, ok := toNumber(v); ok {
		if n.isFloat {
			return "a float"
		}
		return "an integer"
	}
	return "a value of another type"
}

func rubyToS(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case *Regexp:
		return "#<Gitlab::UntrustedRegexp:0x0000000000000000>"
	}
	return rubyInspect(v)
}

func rubyInspect(v any) string {
	switch x := v.(type) {
	case nil:
		return "nil"
	case string:
		return yamlutil.RubyInspect(x)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			parts = append(parts, rubyInspect(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		parts := make([]string, 0, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			parts = append(parts, yamlutil.RubyInspect(k)+"=>"+rubyInspect(x[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	if n, ok := toNumber(v); ok {
		return n.rubyString()
	}
	return ""
}

func (a number) rubyString() string {
	if !a.isFloat {
		return a.i.String()
	}
	return yamlutil.RubyFloat(a.f)
}
