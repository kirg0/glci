package transfer

import (
	"compress/gzip"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/fsguard"
)

type DotenvError struct {
	Msg string
}

func (e *DotenvError) Error() string {
	return e.Msg
}

func dotenvErrorf(format string, args ...any) error {
	return &DotenvError{Msg: fmt.Sprintf(format, args...)}
}

const (
	dotenvKeyMaxLen = 255
	dotenvBOM       = "\uFEFF"
	dotenvStripSet  = "\x00\t\n\v\f\r "
)

type DotenvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type DotenvLimits struct {
	Variables int
	Size      int64
}

func CollectDotenv(root string, patterns []string) (Collected, error) {
	return collectReport("dotenv", root, patterns)
}

func collectReport(kind, root string, patterns []string) (Collected, error) {
	var c Collected
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return c, fmt.Errorf("%s: %w", kind, err)
	}
	r, err := os.OpenRoot(absRoot)
	if err != nil {
		return c, fmt.Errorf("%s: %w", kind, err)
	}
	defer func() { _ = r.Close() }()

	seen := make(map[string]bool)
	for _, pattern := range patterns {
		names, err := fsguard.ArtifactGlob(root, pattern)
		if err != nil {
			warning, ok := patternWarning(pattern, err)
			if !ok {
				return c, fmt.Errorf("%s: %w", kind, err)
			}
			c.Warnings = append(c.Warnings, warning)

			continue
		}
		if len(names) == 0 {
			c.Warnings = append(c.Warnings, pattern+": no matching files")
		}
		for _, name := range names {
			if seen[name] {
				continue
			}
			escapes, err := escapesRoot(absRoot, name)
			if err != nil {
				return c, fmt.Errorf("%s %q: %w", kind, name, err)
			}
			if escapes {
				c.Warnings = append(c.Warnings, name+": symlink target escapes the project directory, skipped")

				continue
			}
			fi, err := r.Stat(filepath.FromSlash(name))
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			seen[name] = true
			c.Names = append(c.Names, name)
		}
	}

	return c, nil
}

func ReadDotenv(root string, names []string, limits DotenvLimits) ([]DotenvVar, error) {
	if len(names) == 0 {
		return nil, nil
	}
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return nil, fmt.Errorf("dotenv: %w", err)
	}
	r, err := os.OpenRoot(absRoot)
	if err != nil {
		return nil, fmt.Errorf("dotenv: %w", err)
	}
	defer func() { _ = r.Close() }()

	contents := make([][]byte, len(names))
	for i, name := range names {
		data, err := r.ReadFile(filepath.FromSlash(name))
		if err != nil {
			return nil, fmt.Errorf("dotenv %q: %w", name, err)
		}
		contents[i] = data
	}
	size, err := dotenvArchiveSize(names, contents)
	if err != nil {
		return nil, fmt.Errorf("dotenv: %w", err)
	}
	if size >= limits.Size {
		return nil, dotenvErrorf("dotenv artifact too big: maximum allowable size: %d", limits.Size)
	}

	set := dotenvSet{values: make(map[string]string)}
	for i, name := range names {
		if err := set.parse(name, contents[i]); err != nil {
			return nil, err
		}
	}
	if len(set.order) > limits.Variables {
		return nil, dotenvErrorf("dotenv files cannot have more than %d variables", limits.Variables)
	}

	out := make([]DotenvVar, len(set.order))
	for i, key := range set.order {
		out[i] = DotenvVar{Key: key, Value: set.values[key]}
	}

	return out, nil
}

// GitLab measures the stored archive, which the runner writes as one gzip member per file
func dotenvArchiveSize(names []string, contents [][]byte) (int64, error) {
	var n countingWriter
	for i, name := range names {
		gz := gzip.NewWriter(&n)
		if latin1(name) {
			gz.Name, gz.Comment = path.Base(name), name
		}
		if _, err := gz.Write(contents[i]); err != nil {
			return 0, err
		}
		if err := gz.Close(); err != nil {
			return 0, err
		}
	}

	return int64(n), nil
}

type countingWriter int64

func (w *countingWriter) Write(p []byte) (int, error) {
	*w += countingWriter(len(p))

	return len(p), nil
}

func latin1(s string) bool {
	for _, r := range s {
		if r > 0xFF {
			return false
		}
	}

	return true
}

type dotenvSet struct {
	order  []string
	values map[string]string
}

func validDotenvKey(key string) bool {
	if key == "" {
		return false
	}
	for _, c := range []byte(key) {
		if c != '_' && (c < '0' || c > '9') && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
			return false
		}
	}

	return true
}

// Ci::ParseDotenvArtifactService: lines keep their "\n" as Ruby's each_line does, so a final newline ends no extra line
func (s *dotenvSet) parse(name string, data []byte) error {
	text := strings.TrimPrefix(scrubUTF8(data), dotenvBOM)
	for n := 1; text != ""; n++ {
		line := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = ""
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return dotenvErrorf("%s:%d: invalid format", name, n)
		}
		key, value = strings.Trim(key, dotenvStripSet), strings.Trim(value, dotenvStripSet)
		if !validDotenvKey(key) {
			return dotenvErrorf("%s:%d: key %q can contain only letters, digits and '_'", name, n, key)
		}
		if len(key) > dotenvKeyMaxLen {
			return dotenvErrorf("%s:%d: key %q is too long (maximum is %d characters)", name, n, key, dotenvKeyMaxLen)
		}
		if _, ok := s.values[key]; !ok {
			s.order = append(s.order, key)
		}
		s.values[key] = value
	}

	return nil
}

// Ruby's String#scrub: one U+FFFD for each maximal invalid subpart, not for each byte
func scrubUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r != utf8.RuneError || n > 1 {
			sb.Write(b[:n])
			b = b[n:]

			continue
		}
		sb.WriteRune(utf8.RuneError)
		b = b[invalidPrefix(b):]
	}

	return sb.String()
}

func invalidPrefix(b []byte) int {
	lo, hi, need := byte(0x80), byte(0xBF), 0
	switch c := b[0]; {
	case c >= 0xC2 && c <= 0xDF:
		need = 2
	case c == 0xE0:
		lo, need = 0xA0, 3
	case c == 0xED:
		hi, need = 0x9F, 3
	case c >= 0xE1 && c <= 0xEF:
		need = 3
	case c == 0xF0:
		lo, need = 0x90, 4
	case c == 0xF4:
		hi, need = 0x8F, 4
	case c >= 0xF1 && c <= 0xF3:
		need = 4
	default:
		return 1
	}
	i := 1
	for i < need && i < len(b) && b[i] >= lo && b[i] <= hi {
		lo, hi = 0x80, 0xBF
		i++
	}

	return i
}
