package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/fsguard"
)

type Snapshot struct {
	Found bool
	Sum   [sha256.Size]byte
}

func SnapshotOf(found bool, src []byte) Snapshot {
	if !found {
		return Snapshot{}
	}

	return Snapshot{Found: true, Sum: sha256.Sum256(src)}
}

type RuleWriter struct {
	Root         string
	KnownCheckID func(id string) bool
}

// The rule goes first, so that it wins over a rule that matched before; bytes outside the inserted lines stay as they were
func (w RuleWriter) Insert(seen Snapshot, rule Include) (Snapshot, error) {
	return w.write(seen, rule, false, nil)
}

// As Insert, and every other rule whose match is the same string goes; a glob that also matches stays
func (w RuleWriter) Replace(seen Snapshot, rule Include) (Snapshot, error) {
	return w.write(seen, rule, true, nil)
}

// Staged holds the bytes a pinned copy is about to take, when they are not yet in its file
func (w RuleWriter) write(seen Snapshot, rule Include, replace bool, staged []byte) (Snapshot, error) {
	target := ConfigPath(w.Root)
	file := configName()
	cur, found, err := w.read(seen)
	if err != nil {
		return seen, err
	}
	rule, err = w.settle(rule, staged)
	if err != nil {
		return seen, err
	}
	if err := checkRule(file, rule); err != nil {
		return seen, err
	}
	// goccy counts a CRLF after a comment line as two lines; the line count without CR is the one of the file's own bytes
	had, keys, d := ParseConfig(file, bytes.ReplaceAll(cur, []byte("\r\n"), []byte("\n")))
	if found && !d.Errors.IsEmpty() {
		return seen, fmt.Errorf("%s does not load: %s", file, d.Errors.Errs[0].Msg)
	}
	if rule.TokenSecret != "" && !slices.ContainsFunc(had.Secrets, func(s Secret) bool { return s.Name == rule.TokenSecret }) {
		return seen, errors.New("token_secret names a secret that is not declared under secrets: of config.yml: declare it there, then pick the strategy again")
	}
	var out []byte
	kept := had.Includes
	if keys.Has("includes") {
		src := cur
		if replace {
			src, kept, err = dropRules(cur, keys.Pos("includes").Line, had.Includes, rule.Match)
			if err != nil {
				return seen, err
			}
		}
		out, err = insertRule(src, keys.Pos("includes").Line, ruleLines(rule))
	} else {
		out = appendRule(cur, ruleLines(rule))
	}
	if err != nil {
		return seen, err
	}
	if err := w.verify(file, out, rule, kept); err != nil {
		return seen, err
	}
	if !found {
		err = CreateConfig(w.Root, out)
	} else {
		err = replaceConfig(target, out)
	}
	if err != nil {
		return seen, err
	}

	return SnapshotOf(true, out), nil
}

func configName() string {
	return path.Join(DefaultDir, ConfigFileName)
}

func (w RuleWriter) read(seen Snapshot) (src []byte, found bool, err error) {
	src, found, err = readFile(ConfigPath(w.Root))
	if err == nil && SnapshotOf(found, src) != seen {
		err = errors.New(configName() + " changed on disk since this run read it")
	}

	return src, found, err
}

func (w RuleWriter) settle(rule Include, staged []byte) (Include, error) {
	if rule.Path != "" {
		if _, err := fsguard.ResolveInRepo(w.Root, rule.Path); err != nil {
			return rule, fmt.Errorf("path %q is not a path inside the repository: %w", rule.Path, err)
		}
	}
	if rule.File == "" {
		return rule, nil
	}
	abs, err := fsguard.ResolveInRepo(w.Root, rule.File)
	if err != nil {
		return rule, fmt.Errorf("file %q is not a path inside the repository: %w", rule.File, err)
	}
	if rule.Strategy == StrategyPinned {
		src := staged
		if src == nil {
			if src, err = os.ReadFile(abs); err != nil {
				return rule, fmt.Errorf("pinned copy %q cannot be read: %w", rule.File, err)
			}
		}
		sum := sha256.Sum256(src)
		rule.SHA256 = hex.EncodeToString(sum[:])
	}

	return rule, nil
}

func checkRule(file string, rule Include) error {
	if len(rule.Headers) > 0 {
		return errors.New("headers are not written by this writer")
	}
	alone := []byte("includes:\n" + strings.Join(indented(ruleLines(rule), 2, "\n"), ""))
	var cfg Config
	keys, d := decode(file, alone, &cfg, nil)
	if d.Errors.IsEmpty() {
		validateIncludes(cfg, keys, &d)
	}
	if !d.Errors.IsEmpty() {
		return errors.New(d.Errors.Errs[0].Msg)
	}

	return nil
}

func (w RuleWriter) verify(file string, out []byte, rule Include, kept []Include) error {
	cfg, keys, d := ParseConfig(file, out)
	problems := d.Errors
	problems.Append(ValidatePaths(w.Root, cfg, keys))
	problems.Append(ValidateCheckIDs(cfg, keys, w.KnownCheckID))
	switch {
	case !problems.IsEmpty():
		return fmt.Errorf("%s would not load with the rule: %s", file, problems.Errs[0].Msg)
	case len(cfg.Includes) != len(kept)+1 || !sameRule(cfg.Includes[0], rule):
		return fmt.Errorf("%s does not read back the rule as its first include rule", file)
	case !slices.EqualFunc(cfg.Includes[1:], kept, keptRule):
		return fmt.Errorf("%s does not read back the include rules it keeps", file)
	}

	return nil
}

func sameRule(a, b Include) bool {
	return a.Match == b.Match && a.Strategy == b.Strategy && a.Path == b.Path && a.URL == b.URL &&
		a.TokenSecret == b.TokenSecret && a.TLS == b.TLS && a.Proxy == b.Proxy && a.File == b.File &&
		a.SHA256 == b.SHA256 && a.Reason == b.Reason && len(a.Headers) == 0 && len(b.Headers) == 0
}

func keptRule(a, b Include) bool {
	return a.Match == b.Match && a.Strategy == b.Strategy && a.Path == b.Path && a.URL == b.URL &&
		a.TokenSecret == b.TokenSecret && a.TLS == b.TLS && a.Proxy == b.Proxy && a.File == b.File &&
		a.SHA256 == b.SHA256 && a.Reason == b.Reason && maps.Equal(a.Headers, b.Headers)
}

func ruleLines(rule Include) []string {
	lines := []string{"- match: " + strconv.Quote(rule.Match), "  strategy: " + strconv.Quote(string(rule.Strategy))}
	for _, f := range []struct{ key, value string }{
		{"path", rule.Path}, {"url", rule.URL}, {"token_secret", rule.TokenSecret}, {"proxy", rule.Proxy},
	} {
		if f.value != "" {
			lines = append(lines, "  "+f.key+": "+strconv.Quote(f.value))
		}
	}
	if rule.TLS.CAFile != "" {
		lines = append(lines, "  tls:", "    ca_file: "+strconv.Quote(rule.TLS.CAFile))
	}
	for _, f := range []struct{ key, value string }{{"file", rule.File}, {"sha256", rule.SHA256}, {"reason", rule.Reason}} {
		if f.value != "" {
			lines = append(lines, "  "+f.key+": "+strconv.Quote(f.value))
		}
	}

	return lines
}

func indented(lines []string, indent int, nl string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.Repeat(" ", indent) + l + nl
	}

	return out
}

func newline(src []byte) string {
	if bytes.Contains(src, []byte("\r\n")) {
		return "\r\n"
	}

	return "\n"
}

func appendRule(src []byte, item []string) []byte {
	nl := newline(src)
	out := bytes.Clone(src)
	if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, nl...)
	}
	out = append(out, "includes:"+nl...)
	for _, l := range indented(item, 2, nl) {
		out = append(out, l...)
	}

	return out
}

func errIncludesForm() error {
	return errors.New("includes in " + configName() + " is not a block list the rule can be inserted into as text")
}

func insertRule(src []byte, keyLine int, item []string) ([]byte, error) {
	starts := lineStarts(src)
	if keyLine < 1 || keyLine > len(starts) {
		return nil, errIncludesForm()
	}
	text := lineText(src, starts, keyLine-1)
	if keyLine == 1 {
		text = strings.TrimPrefix(text, bom)
	}
	keyIndent := indentOf(text)
	if !blockKey(text[keyIndent:]) {
		return nil, errIncludesForm()
	}
	itemIndent := keyIndent + 2
	if next, found := firstContent(src, starts, keyLine); found {
		ind := indentOf(next)
		trimmed := strings.TrimSpace(next)
		isItem := trimmed == "-" || strings.HasPrefix(trimmed, "- ")
		switch {
		case strings.HasPrefix(next[ind:], "\t"), ind > keyIndent && !isItem:
			return nil, errIncludesForm()
		case ind >= keyIndent && isItem:
			itemIndent = ind
		}
	}
	nl := newline(src)
	at := len(src)
	if keyLine < len(starts) {
		at = starts[keyLine]
	}
	out := make([]byte, 0, len(src)+len(item)*64)
	out = append(out, src[:at]...)
	if at == len(src) && !bytes.HasSuffix(src, []byte("\n")) {
		out = append(out, nl...)
	}
	for _, l := range indented(item, itemIndent, nl) {
		out = append(out, l...)
	}

	return append(out, src[at:]...), nil
}

func blockKey(rest string) bool {
	for _, k := range []string{"includes", `"includes"`, "'includes'"} {
		after, ok := strings.CutPrefix(rest, k)
		if !ok {
			continue
		}
		value, ok := strings.CutPrefix(strings.TrimLeft(after, " \t"), ":")
		if !ok {
			return false
		}
		value = strings.TrimSpace(value)

		return value == "" || strings.HasPrefix(value, "#")
	}

	return false
}

func firstContent(src []byte, starts []int, from int) (string, bool) {
	for i := from; i < len(starts); i++ {
		l := lineText(src, starts, i)
		if trimmed := strings.TrimSpace(l); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			return l, true
		}
	}

	return "", false
}

func lineStarts(src []byte) []int {
	starts := []int{0}
	for i, c := range src {
		if c == '\n' && i+1 < len(src) {
			starts = append(starts, i+1)
		}
	}

	return starts
}

func lineText(src []byte, starts []int, i int) string {
	end := len(src)
	if i+1 < len(starts) {
		end = starts[i+1]
	}

	return strings.TrimRight(string(src[starts[i]:end]), "\r\n")
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func replaceConfig(target string, data []byte) error {
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	mode := info.Mode().Perm()

	return writeAtomic(filepath.Dir(target), "config-*.tmp", target, data, func(dir, pattern string) (*os.File, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		if err := f.Chmod(mode); err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())

			return nil, err
		}

		return f, nil
	})
}

func dropRules(src []byte, keyLine int, had []Include, match string) ([]byte, []Include, error) {
	var kept []Include
	var gone []int
	for i, inc := range had {
		if inc.Match == match {
			gone = append(gone, i)
		} else {
			kept = append(kept, inc)
		}
	}
	if len(gone) == 0 {
		return src, had, nil
	}
	spans, err := ruleSpans(src, keyLine)
	if err != nil {
		return nil, nil, err
	}
	if len(spans) != len(had) {
		return nil, nil, errIncludesForm()
	}
	out := make([]byte, 0, len(src))
	last := 0
	for _, i := range gone {
		out = append(out, src[last:spans[i][0]]...)
		last = spans[i][1]
	}

	return append(out, src[last:]...), kept, nil
}

// Byte ranges of the items of the block list under the key line, each up to its last content line: a comment
// after it stays with what follows
func ruleSpans(src []byte, keyLine int) ([][2]int, error) {
	starts := lineStarts(src)
	if keyLine < 1 || keyLine > len(starts) {
		return nil, errIncludesForm()
	}
	offset := func(line int) int {
		if line < len(starts) {
			return starts[line]
		}

		return len(src)
	}
	keyIndent := indentOf(strings.TrimPrefix(lineText(src, starts, keyLine-1), bom))
	var spans [][2]int
	itemIndent := -1
	end := keyLine
	for i := keyLine; i < len(starts); i++ {
		l := lineText(src, starts, i)
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		ind := indentOf(l)
		if strings.HasPrefix(l[ind:], "\t") {
			return nil, errIncludesForm()
		}
		isItem := trimmed == "-" || strings.HasPrefix(trimmed, "- ")
		if itemIndent < 0 {
			if !isItem || ind < keyIndent {
				break
			}
			itemIndent = ind
		}
		if ind < itemIndent || (ind == itemIndent && !isItem) {
			break
		}
		if ind == itemIndent {
			if len(spans) > 0 {
				spans[len(spans)-1][1] = offset(end)
			}
			spans = append(spans, [2]int{starts[i], 0})
		}
		end = i + 1
	}
	if len(spans) > 0 {
		spans[len(spans)-1][1] = offset(end)
	}

	return spans, nil
}
