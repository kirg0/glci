package rules

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/gitlabver"
)

const (
	precNot        = 1
	precComparison = 10
	precAnd        = 11
	precOr         = 12
	precParenClose = 900
	precParenOpen  = 901
)

const (
	msgUnmatchedParen   = "Unmatched parenthesis"
	msgUnprocessable    = "Unprocessable token found in parse tree: "
	msgUnreachableNodes = "Unreachable nodes in parse tree"
	msgEmptyParseTree   = "Empty parse tree"
	msgInvalidOperand   = "Invalid operand"
	msgInvalidLeft      = "Invalid left operand"
	msgInvalidRight     = "Invalid right operand"
)

type ErrorClass int

const (
	ClassParse ErrorClass = iota
	ClassOperator
	ClassStatement
)

func (c ErrorClass) String() string {
	switch c {
	case ClassParse:
		return "parse"
	case ClassOperator:
		return "operator"
	case ClassStatement:
		return "statement"
	}
	return "class(" + strconv.Itoa(int(c)) + ")"
}

type ParseError struct {
	Offset int
	Msg    string
	Class  ErrorClass
}

func (e *ParseError) Error() string {
	msg := e.Msg
	if msg == "" {
		msg = e.Class.String() + " error"
	}
	return msg + " at offset " + strconv.Itoa(e.Offset)
}

type Node struct {
	Token       Token
	Operand     *Node
	Left, Right *Node
}

func (n *Node) String() string {
	var b strings.Builder
	n.write(&b)
	return b.String()
}

func (n *Node) write(b *strings.Builder) {
	if n == nil {
		return
	}
	switch {
	case n.Operand != nil:
		b.WriteByte('(')
		b.WriteString(n.Token.Text)
		b.WriteByte(' ')
		n.Operand.write(b)
		b.WriteByte(')')
	case n.Left != nil || n.Right != nil:
		b.WriteByte('(')
		b.WriteString(n.Token.Text)
		b.WriteByte(' ')
		n.Left.write(b)
		b.WriteByte(' ')
		n.Right.write(b)
		b.WriteByte(')')
	default:
		b.WriteString(n.Token.Text)
	}
}

func ParseExpr(expr string, t gitlabver.Target) (*Node, error) {
	tokens, err := Lex(expr, t)

	return parseLexed(tokens, err)
}

func parseLexed(tokens []Token, err error) (*Node, error) {
	if err != nil {
		var se *SyntaxError
		if errors.As(err, &se) && se.Gate != nil {
			return nil, se.Gate
		}
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, &ParseError{Class: ClassStatement}
	}
	return Parse(tokens)
}

func Parse(tokens []Token) (*Node, error) {
	rpn, err := tokensRPN(tokens)
	if err != nil {
		return nil, err
	}

	var results []*Node
	pop := func() *Node {
		if len(results) == 0 {
			return nil
		}
		n := results[len(results)-1]
		results = results[:len(results)-1]
		return n
	}
	for _, tok := range rpn {
		switch rubyType(tok.Kind) {
		case typeValue:
			if tok.Kind == KindPattern && !validPattern(tok) {
				return nil, &SyntaxError{Offset: tok.Offset, Msg: msgInvalidRegexp}
			}
			results = append(results, &Node{Token: tok})
		case typeUnary:
			operand := pop()
			if operand == nil {
				return nil, &ParseError{Offset: tok.Offset, Msg: msgInvalidOperand, Class: ClassOperator}
			}
			results = append(results, &Node{Token: tok, Operand: operand})
		case typeLogical:
			right := pop()
			left := pop()
			if left == nil {
				return nil, &ParseError{Offset: tok.Offset, Msg: msgInvalidLeft, Class: ClassOperator}
			}
			if right == nil {
				return nil, &ParseError{Offset: tok.Offset, Msg: msgInvalidRight, Class: ClassOperator}
			}
			results = append(results, &Node{Token: tok, Left: left, Right: right})
		case typeParenOpen, typeParenClose, typeUnknown:
			return nil, &ParseError{Offset: tok.Offset, Msg: msgUnprocessable + string(rubyType(tok.Kind)), Class: ClassParse}
		}
	}

	switch {
	case len(results) > 1:
		return nil, &ParseError{Offset: minOffset(results[1]), Msg: msgUnreachableNodes, Class: ClassParse}
	case len(results) < 1:
		offset := 0
		if len(tokens) > 0 {
			offset = tokens[0].Offset
		}
		return nil, &ParseError{Offset: offset, Msg: msgEmptyParseTree, Class: ClassParse}
	}
	return results[0], nil
}

func tokensRPN(tokens []Token) ([]Token, error) {
	var output, operators []Token
	consume := func(incoming Token) bool {
		return len(operators) > 0 && precedence(incoming.Kind) >= precedence(operators[len(operators)-1].Kind)
	}
	popTo := func() {
		output = append(output, operators[len(operators)-1])
		operators = operators[:len(operators)-1]
	}

	for _, tok := range tokens {
		switch rubyType(tok.Kind) {
		case typeValue:
			output = append(output, tok)
		case typeLogical:
			for consume(tok) {
				popTo()
			}
			operators = append(operators, tok)
		case typeParenOpen, typeUnary:
			operators = append(operators, tok)
		case typeParenClose:
			for consume(tok) {
				popTo()
			}
			if len(operators) == 0 {
				return nil, &ParseError{Offset: tok.Offset, Msg: msgUnmatchedParen, Class: ClassParse}
			}
			if rubyType(operators[len(operators)-1].Kind) == typeParenOpen {
				operators = operators[:len(operators)-1]
			}
		case typeUnknown:
		}
	}

	for _, op := range slices.Backward(operators) {
		output = append(output, op)
	}
	return output, nil
}

type lexemeType string

const (
	typeValue      lexemeType = "value"
	typeUnary      lexemeType = "unary_operator"
	typeLogical    lexemeType = "logical_operator"
	typeParenOpen  lexemeType = "parenthesis_open"
	typeParenClose lexemeType = "parenthesis_close"
	typeUnknown    lexemeType = "unknown"
)

func rubyType(k Kind) lexemeType {
	switch k {
	case KindInput, KindVariable, KindString, KindPattern, KindNull, KindBoolean:
		return typeValue
	case KindNot:
		return typeUnary
	case KindEquals, KindMatches, KindNotEquals, KindNotMatches, KindAnd, KindOr:
		return typeLogical
	case KindParenOpen:
		return typeParenOpen
	case KindParenClose:
		return typeParenClose
	}
	return typeUnknown
}

func precedence(k Kind) int {
	switch k {
	case KindNot:
		return precNot
	case KindEquals, KindMatches, KindNotEquals, KindNotMatches:
		return precComparison
	case KindAnd:
		return precAnd
	case KindOr:
		return precOr
	case KindParenClose:
		return precParenClose
	case KindParenOpen:
		return precParenOpen
	case KindInput, KindVariable, KindString, KindPattern, KindNull, KindBoolean:
	}
	return 0
}

func minOffset(n *Node) int {
	m := n.Token.Offset
	for _, c := range []*Node{n.Operand, n.Left, n.Right} {
		if c != nil {
			m = min(m, minOffset(c))
		}
	}
	return m
}
