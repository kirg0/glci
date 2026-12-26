package yamlutil

import (
	"bytes"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"

	"github.com/kirg0/glci/internal/errs"
)

const specKey = "spec"

const maxDocuments = 2

const maxNesting = 1000

// GitLab's MULTI_DOC_DIVIDER: "---" divides only when whitespace follows it
var docDivider = regexp.MustCompile(`(?m)^---\s+`)

// ASCII whitespace only, on raw bytes: a BOM or a no-break space is content (SPEC §23 item 19)
func EmptySource(src []byte) bool {
	return len(bytes.Trim(src, " \t\n\v\f\r")) == 0
}

const newline = "\n"

type piece struct {
	text  []byte
	lines int
}

func splitPieces(src []byte) []piece {
	cuts := docDivider.FindAllIndex(src, maxDocuments)
	out := make([]piece, 0, len(cuts)+1)
	start := 0
	for _, cut := range cuts {
		out = append(out, piece{text: src[start:cut[0]], lines: bytes.Count(src[:start], []byte(newline))})
		start = cut[1]
	}

	return append(out, piece{text: src[start:], lines: bytes.Count(src[:start], []byte(newline))})
}

// Padded with newlines, never spaces: the loader parses a piece after its divider ate the indentation
func parsePiece(p piece, asWritten bool, budget *InputBudget) (*ast.File, *refusal, error) {
	padded := make([]byte, 0, p.lines+len(p.text))
	padded = append(padded, strings.Repeat(newline, p.lines)...)
	padded = append(padded, p.text...)

	tokens := lexer.Tokenize(string(padded))
	if at := nestingExcess(tokens); at != nil {
		return nil, nil, &yaml.SyntaxError{
			Message: "the YAML nests deeper than " + strconv.Itoa(maxNesting) + " levels",
			Token:   at,
		}
	}
	f, err := parser.Parse(tokens, 0, parser.AllowDuplicateMapKey())
	if err != nil {
		return nil, nil, err
	}

	var refused *refusal
	loaded := true
	for _, doc := range f.Docs {
		if doc == nil {
			continue
		}
		body, why := resolveScalars(doc.Body, asWritten, budget)
		doc.Body = body
		if loaded {
			refused = why
		}
		loaded = false
	}

	return f, refused, nil
}

func nestingExcess(tokens token.Tokens) *token.Token {
	var columns []int
	flow := 0
	line := 0
	var key, explicit *token.Token

	for _, tk := range tokens {
		if tk.Type == token.CommentType || tk.Position == nil {
			continue
		}
		if tk.Type == token.DocumentHeaderType {
			columns = columns[:0]
			key, explicit = nil, nil
			line = tk.Position.Line

			continue
		}

		col := tk.Position.Column
		newLine := tk.Position.Line != line
		line = tk.Position.Line

		if flow == 0 {
			if newLine {
				columns = popDeeper(columns, col)
				key, explicit = nil, nil
			}
			switch tk.Type {
			case token.SequenceEntryType:
				columns = enterColumn(columns, col)
				key, explicit = nil, nil
			case token.MappingKeyType:
				columns = enterColumn(columns, col)
				key, explicit = nil, tk
			case token.MappingValueType:
				switch {
				case explicit != nil:
					col = explicit.Position.Column
				case key != nil:
					col = key.Position.Column
				}
				columns = enterColumn(columns, col)
				key, explicit = nil, nil
			default:
				if key == nil {
					key = tk
				}
			}
		}

		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			flow++
		case token.SequenceEndType, token.MappingEndType:
			flow = max(flow-1, 0)
		}

		if len(columns)+flow > maxNesting {
			return tk
		}
	}

	return nil
}

func popDeeper(columns []int, col int) []int {
	for len(columns) > 0 && columns[len(columns)-1] > col {
		columns = columns[:len(columns)-1]
	}

	return columns
}

func enterColumn(columns []int, col int) []int {
	columns = popDeeper(columns, col)
	if len(columns) == 0 || columns[len(columns)-1] < col {
		columns = append(columns, col)
	}

	return columns
}

// ASCII whitespace only: a no-break space is not blank (SPEC §23 item 19)
func blank(n Node) bool {
	if n == nil {
		return true
	}
	if entries, isMapping := Mapping("", n); isMapping {
		return len(entries) == 0
	}
	if items, isSequence := Sequence(n); isSequence {
		return len(items) == 0
	}
	value, ok := Value(n)
	if !ok {
		return false
	}
	switch v := value.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return strings.Trim(v, " \t\n\v\f\r") == ""
	default:
		return false
	}
}

type Node = ast.Node

type ParseResult struct {
	File            string
	Body            ast.Node
	Specs           *SpecHeader
	Warnings        errs.List
	Refused         errs.List
	RefusedAsServer bool
}

type SpecHeader struct {
	Node     Node
	Position Pos
	Root     Node
}

func Parse(file string, src []byte) (*ParseResult, errs.List) {
	return ParseWithin(file, src, NewInputBudget())
}

func ParseWithin(file string, src []byte, budget *InputBudget) (*ParseResult, errs.List) {
	return parse(file, src, false, budget)
}

func ParseAsWritten(file string, src []byte) (*ParseResult, errs.List) {
	return parse(file, src, true, NewInputBudget())
}

func parse(file string, src []byte, asWritten bool, budget *InputBudget) (*ParseResult, errs.List) {
	raw := src
	src = normalize(src)

	var docs, glued []*ast.DocumentNode
	var syntax errs.List
	var firstRefusal *refusal
	for _, p := range splitPieces(src) {
		f, refused, err := parsePiece(p, asWritten, budget)
		if refused != nil && firstRefusal == nil {
			firstRefusal = refused
		}
		if err != nil {
			syn := &SyntaxError{Pos: Pos{File: file}}
			errors.As(asSyntaxError(file, err), &syn)
			syntax.Add(errs.New("cfg.yaml", errs.Position{File: syn.Pos.File, Line: syn.Pos.Line, Col: syn.Pos.Col},
				"YAML syntax error: "+syn.Msg))

			continue
		}
		loaded := filterDocs(f.Docs)
		if len(loaded) == 0 {
			continue
		}
		if !blank(loaded[0].Body) {
			docs = append(docs, loaded[0])
		}
		for _, doc := range loaded[1:] {
			if !blank(doc.Body) {
				glued = append(glued, doc)
			}
		}
	}
	if !syntax.IsEmpty() {
		return nil, syntax
	}

	r := &ParseResult{File: file}
	if firstRefusal != nil {
		r.Refused.Add(errs.New("cfg.yaml", position(tokenPos(file, firstRefusal.at)), firstRefusal.text))
		r.RefusedAsServer = firstRefusal.server
	}
	if len(docs) == 0 {
		if !EmptySource(raw) {
			r.Body = MappingNode(nil, Pos{File: file})
		}

		return r, errs.List{}
	}

	var found []errs.Error

	mode := collapseAsLoaded
	if asWritten {
		mode = collapseLast
	}
	head, dupes := collapseDupes(file, docs[0].Body, mode)
	docs[0].Body = head
	found = append(found, dupeErrors(dupes)...)

	body := 0
	if len(docs) > 1 && hasKey(file, head, specKey) {
		r.Specs = parseSpecHeader(file, head)
		body = len(docs) - 1
	}

	if body != 0 {
		collapsed, bodyDupes := collapseDupes(file, docs[body].Body, mode)
		docs[body].Body = collapsed
		found = append(found, dupeErrors(bodyDupes)...)
	}
	r.Body = docs[body].Body

	found = append(found, droppedDocs(file, docs, glued, body)...)

	slices.SortFunc(found, byErrPosition)
	r.Warnings.Errs = found

	return r, errs.List{}
}

func droppedDocs(file string, docs, glued []*ast.DocumentNode, body int) []errs.Error {
	const (
		noHeader = "YAML document dropped: the first document declares no spec:, so GitLab reads " +
			"it as the pipeline and ignores what follows"
		between = "YAML document dropped: GitLab reads the first document and the last one, " +
			"and nothing in between"
		stuck = "YAML document dropped: GitLab cuts the file into three pieces at most, so this " +
			"one stays glued to the pipeline above it and is never parsed"
	)

	var out []errs.Error
	for i, doc := range docs {
		if i == body || (body != 0 && i == 0) {
			continue
		}
		msg := between
		if body == 0 {
			msg = noHeader
		}
		out = append(out, errs.New("cfg.spec", position(docStart(file, doc)), msg))
	}
	for _, doc := range glued {
		msg := stuck
		if body == 0 {
			msg = noHeader
		}
		out = append(out, errs.New("cfg.spec", position(docStart(file, doc)), msg))
	}

	return out
}

func docStart(file string, doc *ast.DocumentNode) Pos {
	if entries, ok := Mapping(file, doc.Body); ok && len(entries) > 0 {
		return entries[0].Pos
	}

	return NodePos(file, doc.Body)
}

func dupeErrors(dupes []Diag) []errs.Error {
	out := make([]errs.Error, 0, len(dupes))
	for _, d := range dupes {
		out = append(out, errs.New("cfg.dupes", position(d.Pos), d.Msg))
	}

	return out
}

func entryOf(file string, n Node, key string) (Entry, bool) {
	entries, ok := Mapping(file, n)
	if !ok {
		return Entry{}, false
	}
	for _, entry := range entries {
		if entry.Key == key {
			return entry, true
		}
	}

	return Entry{}, false
}

func hasKey(file string, n Node, key string) bool {
	_, ok := entryOf(file, n, key)

	return ok
}

func position(p Pos) errs.Position {
	return errs.At(p.File, p.Line, p.Col)
}

func byErrPosition(a, b errs.Error) int {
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

func filterDocs(docs []*ast.DocumentNode) []*ast.DocumentNode {
	out := make([]*ast.DocumentNode, 0, len(docs))
	for _, d := range docs {
		if d != nil {
			out = append(out, d)
		}
	}
	return out
}

func parseSpecHeader(file string, bodyNode ast.Node) *SpecHeader {
	entry, ok := entryOf(file, bodyNode, specKey)
	if !ok {
		return nil
	}

	return &SpecHeader{Node: entry.Value, Position: entry.Pos, Root: bodyNode}
}

func normalize(src []byte) []byte {
	src = bytes.TrimPrefix(src, []byte(bom))
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	return src
}

const crlf = "\r\n"

func EncodingNotes(file string, src []byte) errs.List {
	var notes errs.List
	if bytes.HasPrefix(src, []byte(bom)) {
		notes.Add(errs.New("cfg.bom", errs.At(file, 1, 1),
			"the file starts with a UTF-8 byte order mark; it was removed before parsing").
			WithHint("Save the file as UTF-8 without a byte order mark"))
	}

	text := bytes.TrimPrefix(src, []byte(bom))
	n := bytes.Count(text, []byte(crlf))
	if n == 0 {
		return notes
	}
	at := bytes.Index(text, []byte(crlf))
	line := bytes.Count(text[:at], []byte(newline)) + 1
	start := bytes.LastIndex(text[:at], []byte(newline)) + 1
	col := utf8.RuneCount(text[start:at]) + 1
	lines := "1 line ends"
	if n > 1 {
		lines = strconv.Itoa(n) + " lines end"
	}
	notes.Add(errs.Newf("cfg.crlf", errs.At(file, line, col),
		"%s with CRLF; the line endings were read as LF", lines).
		WithHint("Convert the file to LF line endings, or let git do it with \"*.yml text eol=lf\" in .gitattributes"))

	return notes
}
