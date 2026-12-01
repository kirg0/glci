package rules

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/gitlabver"
)

type Kind int

const (
	KindParenOpen Kind = iota
	KindParenClose
	KindInput
	KindVariable
	KindString
	KindPattern
	KindNull
	KindBoolean
	KindEquals
	KindMatches
	KindNotEquals
	KindNotMatches
	KindAnd
	KindOr
	KindNot
)

func (k Kind) String() string {
	switch k {
	case KindParenOpen:
		return "parenthesis_open"
	case KindParenClose:
		return "parenthesis_close"
	case KindInput:
		return "input"
	case KindVariable:
		return "variable"
	case KindString:
		return "string"
	case KindPattern:
		return "pattern"
	case KindNull:
		return "null"
	case KindBoolean:
		return "boolean"
	case KindEquals:
		return "equals"
	case KindMatches:
		return "matches"
	case KindNotEquals:
		return "not_equals"
	case KindNotMatches:
		return "not_matches"
	case KindAnd:
		return "and"
	case KindOr:
		return "or"
	case KindNot:
		return "not"
	}
	return "kind(" + strconv.Itoa(int(k)) + ")"
}

type Token struct {
	Kind   Kind
	Offset int
	Text   string
	Value  string
	Flags  string
}

const MaxTokens = 100

const (
	msgUnknownLexeme = "Unknown lexeme found!"
	msgTooManyTokens = "Too many tokens!"
)

type SyntaxError struct {
	Offset int
	Msg    string
	Gate   *gitlabver.GateError
	Hint   Hint
}

func (e *SyntaxError) Error() string {
	s := e.Msg + " at offset " + strconv.Itoa(e.Offset)
	switch {
	case e.Gate != nil:
		s += ": " + e.Gate.Error()
	case e.Hint != HintNone:
		s += ": " + e.Hint.text()
	}
	return s
}

func IsTooManyTokens(err error) bool {
	se, ok := errors.AsType[*SyntaxError](err)
	return ok && se.Msg == msgTooManyTokens
}

var (
	inputPattern    = regexp.MustCompile(`^\$\[\[[ \t\r\n\f\v]*inputs\.(?P<name>[\w-]+)[ \t\r\n\f\v]*\]\]`)
	variablePattern = regexp.MustCompile(`^\$(?P<name>\w+)`)
	stringPattern   = regexp.MustCompile(`^(?:"(?P<s1>.*?)")|^(?:'(?P<s2>.*?)')`)
	regexPattern    = regexp.MustCompile(`^/(?:[^/]|\\/)+[^\\]/[ismU]*`)
	booleanPattern  = regexp.MustCompile(`^\b(?:true|false)\b`)
)

type lexeme struct {
	kind    Kind
	literal string
	re      *regexp.Regexp
}

func lexemes(t gitlabver.Target) []lexeme {
	table := []lexeme{
		{kind: KindParenOpen, literal: "("},
		{kind: KindParenClose, literal: ")"},
		{kind: KindInput, re: inputPattern},
		{kind: KindVariable, re: variablePattern},
		{kind: KindString, re: stringPattern},
		{kind: KindPattern, re: regexPattern},
		{kind: KindNull, literal: "null"},
		{kind: KindBoolean, re: booleanPattern},
		{kind: KindEquals, literal: "=="},
		{kind: KindMatches, literal: "=~"},
		{kind: KindNotEquals, literal: "!="},
		{kind: KindNotMatches, literal: "!~"},
		{kind: KindAnd, literal: "&&"},
		{kind: KindOr, literal: "||"},
	}
	if t.Supports(gitlabver.FeatUnaryNot) {
		table = append(table, lexeme{kind: KindNot, literal: "!"})
	}
	return table
}

func Lex(expr string, t gitlabver.Target) ([]Token, error) {
	return lex(lexemes(t), expr, t)
}

func lex(table []lexeme, expr string, t gitlabver.Target) ([]Token, error) {
	var tokens []Token
	pos := 0
	for range MaxTokens {
		pos = skipSpace(expr, pos)
		if pos == len(expr) {
			return tokens, nil
		}
		tok, ok := scan(table, expr, pos)
		if !ok {
			err := &SyntaxError{Offset: pos, Msg: msgUnknownLexeme}
			if expr[pos] == '!' {
				err.Gate = t.Require(gitlabver.FeatUnaryNot)
			} else {
				err.Hint = classify(expr, pos)
			}
			return nil, err
		}
		tokens = append(tokens, tok)
		pos += len(tok.Text)
	}
	return nil, &SyntaxError{Offset: pos, Msg: msgTooManyTokens}
}

func skipSpace(expr string, pos int) int {
	for pos < len(expr) {
		switch expr[pos] {
		case ' ', '\t', '\r', '\n', '\f', '\v':
			pos++
		default:
			return pos
		}
	}
	return pos
}

func scan(table []lexeme, expr string, pos int) (Token, bool) {
	rest := expr[pos:]
	for _, lx := range table {
		if lx.re == nil {
			if strings.HasPrefix(rest, lx.literal) {
				return Token{Kind: lx.kind, Offset: pos, Text: lx.literal}, true
			}
			continue
		}
		m := lx.re.FindStringSubmatchIndex(rest)
		if m == nil {
			continue
		}
		tok := Token{Kind: lx.kind, Offset: pos, Text: rest[:m[1]]}
		tok.Value, tok.Flags = value(lx.kind, rest, m)
		return tok, true
	}
	return Token{}, false
}

func value(k Kind, rest string, m []int) (val, flags string) {
	switch k {
	case KindInput, KindVariable:
		return rest[m[2]:m[3]], ""
	case KindString:
		if m[2] >= 0 {
			return rest[m[2]:m[3]], ""
		}
		return rest[m[4]:m[5]], ""
	case KindPattern:
		text := rest[:m[1]]
		closing := strings.LastIndexByte(text, '/')
		return strings.ReplaceAll(text[1:closing], `\/`, `/`), text[closing+1:]
	case KindBoolean:
		return rest[:m[1]], ""
	}
	return "", ""
}
