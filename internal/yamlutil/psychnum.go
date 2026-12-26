package yamlutil

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

var (
	psychTime              = regexp.MustCompile(`^-?\d{4}-\d{1,2}-\d{1,2}(?:[Tt]|[ \t\r\n\f\v]+)\d{1,2}:\d\d:\d\d(?:\.\d*)?(?:[ \t\r\n\f\v]*(?:Z|[-+]\d{1,2}:?(?:\d\d)?))?$`)
	psychDate              = regexp.MustCompile(`^\d{4}-(?:1[012]|0\d|\d)-(?:[12]\d|3[01]|0\d|\d)$`)
	psychPlusInf           = regexp.MustCompile(`(?i)^\+?\.inf$`)
	psychMinusInf          = regexp.MustCompile(`(?i)^-\.inf$`)
	psychNaN               = regexp.MustCompile(`(?i)^\.nan$`)
	psychSymbol            = regexp.MustCompile(`^:.`)
	psychBase60            = regexp.MustCompile(`^[-+]?[0-9][0-9_]*(:[0-5]?[0-9]){1,2}$`)
	psychBase60Float       = regexp.MustCompile(`^[-+]?[0-9][0-9_]*(:[0-5]?[0-9]){1,2}\.[0-9_]*$`)
	psychFloat             = regexp.MustCompile(`^(?:[-+]?([0-9][0-9_,]*)?\.[0-9]*([eE][-+][0-9]+)?)$`)
	psychLoneDot           = regexp.MustCompile(`^[-+]?\.$`)
	psychDotBeforeExponent = regexp.MustCompile(`\.([Ee]|$)`)
	psychInteger           = regexp.MustCompile(`^(?:[-+]?0b[_,]*[0-1][0-1_,]*` +
		`|[-+]?0[_,]*[0-7][0-7_,]*` +
		`|[-+]?(?:0|[1-9](?:[0-9]|,[0-9]|_[0-9])*)` +
		`|[-+]?0x[_,]*[0-9a-fA-F][0-9a-fA-F_,]*)$`)
)

const (
	classDate = "Date"
	classTime = "Time"
)

func psychNumber(n ast.Node) (ast.Node, string) {
	text, tk, plain := plainText(n)
	if !plain || text == "" || strings.Contains(text, "\n") {
		return n, ""
	}

	switch {
	case psychTime.MatchString(text):
		return n, classTime
	case psychDate.MatchString(text):
		return n, classDate
	case psychPlusInf.MatchString(text):
		return infinityNode(tk, math.Inf(1)), ""
	case psychMinusInf.MatchString(text):
		return infinityNode(tk, math.Inf(-1)), ""
	case psychNaN.MatchString(text):
		return &ast.NanNode{BaseNode: &ast.BaseNode{}, Token: restate(tk, token.NanType, RubyFloat(math.NaN()))}, ""
	case psychSymbol.MatchString(text):
		return n, ""
	case psychBase60.MatchString(text):
		if i, ok := base60Int(text); ok {
			return integerNode(tk, i), ""
		}
	case psychBase60Float.MatchString(text):
		if f, ok := base60Float(text); ok {
			return doubleNode(tk, f), ""
		}
	case psychFloat.MatchString(text) && !psychLoneDot.MatchString(text):
		digits := strings.NewReplacer(",", "", "_", "").Replace(text)
		digits = psychDotBeforeExponent.ReplaceAllString(digits, "$1")
		if f, err := strconv.ParseFloat(digits, 64); err == nil || errors.Is(err, strconv.ErrRange) {
			return doubleNode(tk, f), ""
		}
	case psychInteger.MatchString(text):
		if i, ok := parseInteger(text); ok {
			return integerNode(tk, i), ""
		}
	default:
		switch n.(type) {
		case *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
			return ast.String(restate(tk, token.StringType, text)), ""
		}
	}

	return n, ""
}

func plainText(n ast.Node) (string, *token.Token, bool) {
	tk := n.GetToken()
	if tk == nil {
		return "", nil, false
	}
	switch v := n.(type) {
	case *ast.StringNode:
		if tk.Type != token.StringType {
			return "", nil, false
		}

		return v.Value, tk, true
	case *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		return tk.Value, tk, true
	default:
		return "", nil, false
	}
}

func restate(tk *token.Token, typ token.Type, text string) *token.Token {
	var pos *token.Position
	if tk.Position != nil {
		at := *tk.Position
		pos = &at
	}
	out := token.New(text, tk.Origin, pos)
	out.Type = typ

	return out
}

func floatNode(tk *token.Token, f float64) *ast.FloatNode {
	return &ast.FloatNode{BaseNode: &ast.BaseNode{}, Token: restate(tk, token.FloatType, RubyFloat(f)), Value: f}
}

func infinityNode(tk *token.Token, f float64) *ast.InfinityNode {
	return &ast.InfinityNode{BaseNode: &ast.BaseNode{}, Token: restate(tk, token.InfinityType, RubyFloat(f)), Value: f}
}

func integerNode(tk *token.Token, i *big.Int) *ast.IntegerNode {
	var value any = i
	switch {
	case i.IsUint64():
		value = i.Uint64()
	case i.IsInt64():
		value = i.Int64()
	}
	text, _ := IntegerText(value)

	return &ast.IntegerNode{BaseNode: &ast.BaseNode{}, Token: restate(tk, token.IntegerType, text), Value: value}
}

func parseInteger(text string) (*big.Int, bool) {
	return new(big.Int).SetString(strings.NewReplacer(",", "", "_", "").Replace(text), 0)
}

func base60Int(text string) (*big.Int, bool) {
	sum, sixty := new(big.Int), big.NewInt(60)
	for e, part := range strings.Split(text, ":") {
		n, ok := new(big.Int).SetString(strings.ReplaceAll(part, "_", ""), 10)
		if !ok {
			return nil, false
		}
		for range max(e-2, 2-e) {
			n.Mul(n, sixty)
		}
		sum.Add(sum, n)
	}

	return sum, true
}

func base60Float(text string) (float64, bool) {
	var sum float64
	for e, part := range strings.Split(text, ":") {
		f, err := strconv.ParseFloat(strings.ReplaceAll(part, "_", ""), 64)
		if err != nil {
			return 0, false
		}
		sum += f * math.Pow(60, math.Abs(float64(e-2)))
	}

	return sum, true
}

var psychNull = regexp.MustCompile(`(?i)^(?:~|null)$`)

func psychReadsAsText(text string) bool {
	if text == "" || strings.Contains(text, "\n") {
		return text != ""
	}
	if trueLiteral.MatchString(text) || falseLiteral.MatchString(text) || psychNull.MatchString(text) {
		return false
	}
	for _, re := range []*regexp.Regexp{
		psychTime, psychDate, psychPlusInf, psychMinusInf, psychNaN, psychSymbol,
		psychBase60, psychBase60Float, psychInteger,
	} {
		if re.MatchString(text) {
			return false
		}
	}

	return !psychFloat.MatchString(text) || psychLoneDot.MatchString(text)
}
