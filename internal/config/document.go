package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
)

const (
	secretRefPrefix = "@secret:"
	bom             = "\uFEFF"
)

// Document is config.yml as its bytes and as what they decode to: an edit is made in the bytes, and decoding
// them again is what proves it touched nothing else
type Document struct {
	file   string
	src    []byte
	starts []int
	cfg    Config
	keys   Keys
}

func ReadDocument(file string, src []byte) (Document, error) {
	cfg, keys, d := ParseConfig(file, src)
	if d.Errors.IsEmpty() && bytes.Contains(src, []byte("\r\n")) {
		// goccy counts a CRLF after a comment line as two lines
		lf := bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
		_, keys, d = ParseConfig(file, lf)
		clear(lf)
	}
	if !d.Errors.IsEmpty() {
		return Document{}, errors.New(file + " does not load")
	}

	return Document{file: file, src: src, starts: lineStarts(src), cfg: cfg, keys: keys}, nil
}

func (d Document) Source() []byte { return d.src }

func (d Document) Wipe() { clear(d.src) }

func (d Document) DeclaresSecret(name string) bool {
	return slices.ContainsFunc(d.cfg.Secrets, func(s Secret) bool { return s.Name == name })
}

type Header struct {
	Key  string
	Name string
	Host string
	Addr string
	Line int

	include  int
	from, to int
	scheme   string
	secret   string
}

func (h Header) Holds(line, column int) bool {
	return line == h.Line && h.from < column && column <= h.to
}

func (h Header) Secret() []byte { return []byte(h.secret) }

func headerKey(include int, name string) string {
	return fmt.Sprintf("includes[%d].headers.%s", include, name)
}

func ParseHeaderKey(key string) (include int, name string, ok bool) {
	rest, ok := strings.CutPrefix(key, "includes[")
	if !ok {
		return 0, "", false
	}
	index, name, ok := strings.Cut(rest, "].headers.")
	include, err := strconv.Atoi(index)
	if !ok || err != nil || include < 0 || !headerToken(name) || headerKey(include, name) != key {
		return 0, "", false
	}

	return include, name, true
}

func headerToken(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(c rune) bool {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			return false
		default:
			return !strings.ContainsRune("!#$%&'*+-.^_`|~", c)
		}
	})
}

func (inc Include) sendsHeaders() bool {
	_, read := inc.Strategy.fields()

	return slices.Contains(read, "headers")
}

func (d Document) Headers() []Header {
	var out []Header
	for i, inc := range d.cfg.Includes {
		for _, name := range slices.Sorted(maps.Keys(inc.Headers)) {
			if h, ok := d.Header(headerKey(i, name)); ok {
				out = append(out, h)
			}
		}
	}

	return out
}

func (d Document) Header(key string) (Header, bool) {
	i, name, ok := ParseHeaderKey(key)
	if !ok || i >= len(d.cfg.Includes) || !d.cfg.Includes[i].sendsHeaders() || !d.keys.Has(key) {
		return Header{}, false
	}
	inc := d.cfg.Includes[i]
	value := inc.Headers[name]
	if strings.ContainsAny(value, "\r\n\x00") || strings.Contains(value, secretRefPrefix) {
		return Header{}, false
	}
	pos := d.keys.Pos(key)
	line, at, ok := d.place(pos)
	if !ok {
		return Header{}, false
	}
	from, to, ok := valueSpan(line[at:], name, value)
	if !ok {
		return Header{}, false
	}
	_, addr, _ := inc.egressAddrs()
	h := Header{Key: key, Name: name, Host: addr.host(), Addr: addr.text, Line: pos.Line, include: i, from: at + from, to: at + to}
	h.scheme, h.secret = splitScheme(value)

	return h, true
}

// The position counts runes and leaves the BOM out; the result counts bytes of the line without its BOM
func (d Document) place(pos errs.Position) (line string, at int, ok bool) {
	if pos.Line < 1 || pos.Line > len(d.starts) {
		return "", 0, false
	}
	line = lineText(d.src, d.starts, pos.Line-1)
	if pos.Line == 1 {
		line = strings.TrimPrefix(line, bom)
	}
	n := 0
	for i := range line {
		if n++; n == pos.Col {
			return line, i, true
		}
	}

	return "", 0, false
}

func (d Document) offset(line, at int) int {
	if line == 1 && bytes.HasPrefix(d.src, []byte(bom)) {
		at += len(bom)
	}

	return d.starts[line-1] + at
}

func valueSpan(rest, name, value string) (from, to int, ok bool) {
	for _, key := range []string{name, `"` + name + `"`, "'" + name + "'"} {
		after, found := strings.CutPrefix(rest, key)
		if !found {
			continue
		}
		after, found = strings.CutPrefix(strings.TrimLeft(after, " \t"), ":")
		text := strings.TrimLeft(after, " \t")
		from = len(rest) - len(text)
		size := scalarSize(text, value)

		return from, from + size, found && size > 0
	}

	return 0, 0, false
}

// A plain scalar on one line is its own text, so what does not start with the value is an anchor, a tag, an alias or a block
func scalarSize(text, value string) int {
	switch {
	case strings.HasPrefix(text, `"`):
		for i := 1; i < len(text); i++ {
			switch text[i] {
			case '\\':
				i++
			case '"':
				return i + 1
			}
		}
	case strings.HasPrefix(text, "'"):
		for i := 1; i < len(text); i++ {
			switch {
			case text[i] != '\'':
			case strings.HasPrefix(text[i:], "''"):
				i++
			default:
				return i + 1
			}
		}
	case strings.HasPrefix(text, value):
		return len(value)
	}

	return 0
}

func splitScheme(value string) (scheme, secret string) {
	for _, s := range []string{"Basic", "Bearer", "Token"} {
		if len(value) <= len(s) || !strings.EqualFold(value[:len(s)], s) {
			continue
		}
		secret = strings.TrimLeft(value[len(s):], " ")
		if n := len(value) - len(secret); secret != "" && n > len(s) {
			return value[:n], secret
		}
	}

	return "", value
}

func (d Document) InHeaders(line, column int) bool {
	if line < 1 || line > len(d.starts) {
		return false
	}
	at := d.offset(line, column-1)
	for i, inc := range d.cfg.Includes {
		if !inc.sendsHeaders() {
			continue
		}
		if from, to, ok := d.headersRegion(i); ok && from <= at && at < to {
			return true
		}
	}

	return false
}

func (d Document) headersRegion(include int) (from, to int, ok bool) {
	at := fmt.Sprintf("includes[%d]", include)
	pos := d.keys.Pos(at + ".headers")
	_, col, ok := d.place(pos)
	if !ok {
		return 0, 0, false
	}
	from, to = d.offset(pos.Line, col), len(d.src)
	for i := pos.Line; i < len(d.starts); i++ {
		l := lineText(d.src, d.starts, i)
		if strings.TrimSpace(l) != "" && indentOf(l) < pos.Col {
			to = d.starts[i]

			break
		}
	}
	for _, key := range []string{
		at + ".match", at + ".strategy", at + ".url", at + ".token_secret", at + ".tls", fmt.Sprintf("includes[%d]", include+1),
	} {
		next := d.keys.Pos(key)
		if _, col, ok := d.place(next); ok && d.offset(next.Line, col) > from {
			to = min(to, d.offset(next.Line, col))
		}
	}

	return from, to, true
}

// MoveHeader leaves d as it is. What the parser says about the edited text is not passed on: it could quote the value
func (d Document) MoveHeader(key, secret string) (Document, error) {
	h, ok := d.Header(key)
	if !ok {
		return Document{}, errors.New(d.file + " holds no value to move there")
	}
	ref := h.scheme + secretRefPrefix + secret
	want := d.cfg
	want.Includes = slices.Clone(want.Includes)
	want.Includes[h.include].Headers = maps.Clone(want.Includes[h.include].Headers)
	want.Includes[h.include].Headers[h.Name] = ref

	out := slices.Concat(d.src[:d.offset(h.Line, h.from)], []byte(strconv.Quote(ref)), d.src[d.offset(h.Line, h.to):])
	next, err := ReadDocument(d.file, out)
	if err != nil || !reflect.DeepEqual(next.cfg, want) {
		clear(out)

		return Document{}, errors.New("the edited file does not read back as the same configuration")
	}

	return next, nil
}

// Open returns the document of a file that changed since it was seen along with the error
func (w RuleWriter) Open(seen Snapshot) (Document, error) {
	src, _, changed := w.read(seen)
	d, err := ReadDocument(configName(), src)
	if err != nil {
		clear(src)
	}
	if err = cmp.Or(w.linked(), changed, err); err != nil {
		return d, err
	}
	problems := ValidatePaths(w.Root, d.cfg, d.keys)
	problems.Append(ValidateCheckIDs(d.cfg, d.keys, w.KnownCheckID))
	if !problems.IsEmpty() {
		return d, errors.New(d.file + " does not load")
	}

	return d, nil
}

// The rename of Save would put a file in place of the link and leave the value in its target
func (w RuleWriter) linked() error {
	fi, err := os.Lstat(ConfigPath(w.Root))
	if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return errors.New(ConfigFileName + " is a symbolic link; edit its target by hand")
	}

	return nil
}

func (w RuleWriter) Save(seen Snapshot, d Document) (Snapshot, error) {
	cur, _, err := w.read(seen)
	clear(cur)
	if err != nil {
		return seen, err
	}
	if err := replaceConfig(ConfigPath(w.Root), d.src); err != nil {
		return seen, err
	}

	return SnapshotOf(true, d.src), nil
}
