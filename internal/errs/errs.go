package errs

import (
	"fmt"
	"strconv"
	"strings"
)

// No document index: SPEC §9.1
type Position struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
}

func At(file string, line, col int) Position {
	return Position{File: file, Line: line, Col: col}
}

func (p Position) IsZero() bool {
	return p.File == "" && p.Line == 0 && p.Col == 0
}

func (p Position) String() string {
	if p.File == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(p.File)
	if p.Line > 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(p.Line))
		if p.Col > 0 {
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(p.Col))
		}
	}
	return b.String()
}

type Error struct {
	Code string   `json:"code"`
	Msg  string   `json:"message"`
	Pos  Position `json:"pos"`
	Hint string   `json:"-"`
}

func New(code string, pos Position, msg string) Error {
	return Error{Code: code, Msg: msg, Pos: pos}
}

func Newf(code string, pos Position, format string, args ...any) Error {
	return Error{Code: code, Msg: fmt.Sprintf(format, args...), Pos: pos}
}

func (e Error) WithHint(hint string) Error {
	e.Hint = hint
	return e
}

func (e Error) Error() string {
	var b strings.Builder
	if pos := e.Pos.String(); pos != "" {
		b.WriteString(pos)
		b.WriteString(": ")
	}
	if e.Code != "" {
		b.WriteString(e.Code)
		b.WriteString(": ")
	}
	b.WriteString(e.Msg)
	return b.String()
}
