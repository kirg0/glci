package yamlutil

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

const bom = "\ufeff"

const maxUnknownKeys = 1000

type Pos struct {
	File string
	Line int
	Col  int
}

func (p Pos) String() string {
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

type Diag struct {
	Pos  Pos
	Msg  string
	Path string
}

type SyntaxError struct {
	Pos Pos
	Msg string
}

func (e *SyntaxError) Error() string {
	if pos := e.Pos.String(); pos != "" {
		return pos + ": " + e.Msg
	}
	return e.Msg
}

type Decoded struct {
	Dupes   []Diag
	Unknown []Diag

	keys   map[string]Pos
	values map[Pos]string
}

func (d *Decoded) Pos(path string) Pos {
	if d == nil {
		return Pos{}
	}
	return d.keys[path]
}

func Decode(file string, src []byte, out any) (*Decoded, error) {
	return decode(file, src, out, false)
}

// A plain date is not refused here, it stays a string: Psych's to_yaml never writes one plain
func DecodeLoaded(file string, src []byte, out any) (*Decoded, error) {
	return decode(file, src, out, true)
}

func decode(file string, src []byte, out any, loaded bool) (*Decoded, error) {
	f, err := parser.ParseBytes(trimBOM(src), 0, parser.AllowDuplicateMapKey())
	if err != nil {
		return nil, asSyntaxError(file, err)
	}
	body, err := singleBody(file, f)
	if err != nil {
		return nil, err
	}
	if at, found := collectionKeyIn(body); found {
		return nil, &SyntaxError{Pos: tokenPos(file, at), Msg: "found an invalid key for this map"}
	}
	if loaded {
		body, _ = resolveScalars(body, false, NewInputBudget())
	}
	d := &Decoded{keys: make(map[string]Pos), values: make(map[Pos]string)}
	if body == nil {
		return d, nil
	}
	body, d.Dupes = collapseDupes(file, body, collapseInOwnSlot)
	d.index(file, "", body)
	body, err = d.retype(file, body, reflect.TypeOf(out))
	if err != nil {
		return nil, err
	}
	if err := d.decodeInto(file, body, out); err != nil {
		return nil, err
	}
	slices.SortFunc(d.Unknown, byPosition)
	return d, nil
}

func trimBOM(src []byte) []byte {
	return bytes.TrimPrefix(src, []byte(bom))
}

func singleBody(file string, f *ast.File) (ast.Node, error) {
	var body ast.Node
	for _, doc := range f.Docs {
		if doc == nil || doc.Body == nil {
			continue
		}
		if body != nil {
			return nil, &SyntaxError{
				Pos: tokenPos(file, doc.Body.GetToken()),
				Msg: "the file holds more than one YAML document, and this one takes a single document",
			}
		}
		body = doc.Body
	}
	return body, nil
}

func (d *Decoded) decodeInto(file string, body ast.Node, out any) error {
	for range maxUnknownKeys {
		err := yaml.NodeToValue(body, out, yaml.DisallowUnknownField(), yaml.AllowDuplicateMapKey())
		if err == nil {
			return nil
		}
		if typed := d.typeError(file, err); typed != nil {
			return typed
		}
		var unknown *yaml.UnknownFieldError
		if !errors.As(err, &unknown) {
			return asSyntaxError(file, err)
		}
		tk := unknown.GetToken()
		name, removed := removeKey(body, tk)
		if !removed {
			return asSyntaxError(file, err)
		}
		diag := Diag{Pos: tokenPos(file, tk), Msg: fmt.Sprintf("unknown key %q", name)}
		if !slices.Contains(d.Unknown, diag) {
			d.Unknown = append(d.Unknown, diag)
		}
	}
	return &SyntaxError{Pos: Pos{File: file}, Msg: "too many unknown keys"}
}

// The library names the Go field ("Config.Version of type int"); the reader wrote a key
func (d *Decoded) typeError(file string, err error) *SyntaxError {
	var (
		mismatch   *yaml.TypeError
		overflow   *yaml.OverflowError
		unexpected *yaml.UnexpectedNodeTypeError
		tk         *token.Token
		msg        string
	)
	switch {
	case errors.As(err, &mismatch):
		tk, msg = mismatch.Token, "must be "+kindName(mismatch.DstType)
	case errors.As(err, &overflow):
		tk, msg = overflow.Token, "is out of range for "+kindName(overflow.DstType)
	case errors.As(err, &unexpected):
		tk, msg = unexpected.Token, "must be "+nodeTypeName(unexpected.Expected)
	default:
		return nil
	}
	at := tokenPos(file, tk)
	path, ok := d.values[at]
	if !ok {
		return nil
	}
	return &SyntaxError{Pos: at, Msg: path + " " + msg}
}

func kindName(t reflect.Type) string {
	if t == nil {
		return "a value of another type"
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "an integer"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a non-negative integer"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Bool:
		return "a boolean"
	case reflect.String:
		return "a string"
	case reflect.Slice, reflect.Array:
		return "a list"
	case reflect.Map, reflect.Struct:
		return "a mapping"
	case reflect.Pointer:
		return kindName(t.Elem())
	default:
		return "a value of another type"
	}
}

func nodeTypeName(t ast.NodeType) string {
	switch t {
	case ast.MappingType:
		return "a mapping"
	case ast.SequenceType:
		return "a list"
	default:
		return "a " + t.String()
	}
}

func asSyntaxError(file string, err error) error {
	var yerr yaml.Error
	if errors.As(err, &yerr) {
		return &SyntaxError{Pos: tokenPos(file, yerr.GetToken()), Msg: oneLine(yerr.GetMessage())}
	}
	return &SyntaxError{Pos: Pos{File: file}, Msg: oneLine(err.Error())}
}

func tokenPos(file string, tk *token.Token) Pos {
	if tk == nil || tk.Position == nil {
		return Pos{File: file}
	}
	return Pos{File: file, Line: tk.Position.Line, Col: tk.Position.Column}
}

func oneLine(msg string) string {
	return strings.Join(strings.Fields(msg), " ")
}

func byPosition(a, b Diag) int {
	if c := strings.Compare(a.Pos.File, b.Pos.File); c != 0 {
		return c
	}
	if c := a.Pos.Line - b.Pos.Line; c != 0 {
		return c
	}
	if c := a.Pos.Col - b.Pos.Col; c != 0 {
		return c
	}
	return strings.Compare(a.Msg, b.Msg)
}
