package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

const (
	keysSectionHeading = "### 8.4"
	minSpecKeyRows     = 10
)

var (
	errKeysNoSection    = errors.New("section not found")
	errKeysSectionTwice = errors.New("section heading appears twice")
	errKeysNoTable      = errors.New("section holds no table")
	errKeysBadSeparator = errors.New("table header is not followed by a separator row")
	errKeysBadRow       = errors.New("row has a shape the parser does not read")
	errKeysDuplicate    = errors.New("label listed twice")
	errKeysEmptyTable   = errors.New("table holds no rows")
)

type specKeyRow struct {
	Label string
	Line  int
}

func isKeysHeading(l string) bool {
	return strings.TrimRight(l, " \t") == keysSectionHeading || strings.HasPrefix(l, keysSectionHeading+" ")
}

func parseSpecKeys(src []byte) ([]specKeyRow, error) {
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	start, fenced := -1, false
	for i, l := range lines {
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fenced = !fenced

			continue
		}
		if fenced || !isKeysHeading(l) {
			continue
		}
		if start >= 0 {
			return nil, errKeysSectionTwice
		}
		start = i
	}
	if start < 0 {
		return nil, errKeysNoSection
	}

	var table []int
	fenced = false
	for i := start + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fenced = !fenced

			continue
		}
		if fenced {
			continue
		}
		if strings.HasPrefix(l, "#") {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(l), "|") {
			table = append(table, i)
		}
	}
	if len(table) == 0 {
		return nil, errKeysNoTable
	}
	if len(table) < 2 || !isSeparatorRow(lines[table[1]]) {
		return nil, errKeysBadSeparator
	}
	if len(table) == 2 {
		return nil, errKeysEmptyTable
	}

	var rows []specKeyRow
	seen := map[string]bool{}
	for _, i := range table[2:] {
		cells := splitRow(lines[i])
		if len(cells) != 2 {
			return nil, errKeysBadRow
		}
		first := strings.TrimSpace(cells[0])
		if len(first) < 2 || !strings.HasPrefix(first, "`") || !strings.HasSuffix(first, "`") || strings.Count(first, "`") != 2 {
			return nil, errKeysBadRow
		}
		label := first[1 : len(first)-1]
		if strings.TrimSpace(label) == "" || strings.TrimSpace(cells[1]) == "" {
			return nil, errKeysBadRow
		}
		if seen[label] {
			return nil, errKeysDuplicate
		}
		seen[label] = true
		rows = append(rows, specKeyRow{Label: label, Line: i + 1})
	}

	return rows, nil
}

func splitRow(line string) []string {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")

	return strings.Split(trimmed, "|")
}

func isSeparatorRow(line string) bool {
	cells := splitRow(line)
	if len(cells) != 2 {
		return false
	}
	for _, c := range cells {
		if strings.Trim(strings.TrimSpace(c), "-") != "" || !strings.Contains(c, "---") {
			return false
		}
	}

	return true
}

func code(s string) string { return "`" + s + "`" }

func keysDoc(rows ...string) string {
	return "### 8.4 Keys\n\n| Keys | Action |\n|---|---|\n" + strings.Join(rows, "\n") + "\n"
}

func TestParseSpecKeysAccepts(t *testing.T) {
	t.Parallel()

	src := []byte("# Spec\n\n" +
		"### 8.3 Before\n\n| Keys | Action |\n|---|---|\n| " + code("zzz before") + " | must not be read |\n\n" +
		"### 8.4 Keys\n\nIntro text with a | pipe that is no table row.\n\n" +
		"```\n### 8.4 Keys\n| a | b |\n```\n\n" +
		"| Keys | Action |\n|---|---|\n" +
		"| " + code("Tab / Shift-Tab") + " | next / previous |\n" +
		"| " + code("[ / ]") + " | instance |\n" +
		"| " + code("/") + " | search |\n" +
		"| " + code("?") + " | help |\n\n" +
		"Trailing prose.\n\n" +
		"### 8.5 After\n\n| Keys | Action |\n|---|---|\n| " + code("zzz after") + " | must not be read |\n")

	got, err := parseSpecKeys(src)
	if err != nil {
		t.Fatalf("parseSpecKeys: %v", err)
	}

	labels := make([]string, 0, len(got))
	for _, r := range got {
		labels = append(labels, r.Label)
	}
	if diff := cmp.Diff([]string{"Tab / Shift-Tab", "[ / ]", "/", "?"}, labels); diff != "" {
		t.Errorf("labels (-want +got):\n%s", diff)
	}

	lines := strings.Split(string(src), "\n")
	for _, r := range got {
		if r.Line < 1 || r.Line > len(lines) || !strings.Contains(lines[r.Line-1], code(r.Label)) {
			t.Errorf("label %q points at line %d, which does not hold it", r.Label, r.Line)
		}
	}

	again, err := parseSpecKeys(src)
	if err != nil {
		t.Fatalf("second parseSpecKeys: %v", err)
	}
	if diff := cmp.Diff(got, again); diff != "" {
		t.Errorf("two parses of one document differ (-first +second):\n%s", diff)
	}

	crlf, err := parseSpecKeys([]byte(strings.ReplaceAll(string(src), "\n", "\r\n")))
	if err != nil {
		t.Fatalf("parseSpecKeys on CRLF: %v", err)
	}
	if diff := cmp.Diff(got, crlf); diff != "" {
		t.Errorf("CRLF changes the parse (-lf +crlf):\n%s", diff)
	}
}

func TestParseSpecKeysRefuses(t *testing.T) {
	t.Parallel()

	ok := "| " + code("x") + " | y |"
	cases := []struct {
		name string
		why  string
		doc  string
		want error
	}{
		{"no section", "a document without the heading has no key table", "### 8.3 Other\n\n| a | b |\n|---|---|\n" + ok + "\n", errKeysNoSection},
		{"heading only inside a fence", "a fenced heading is no heading", "```\n### 8.4 Keys\n```\n| a | b |\n", errKeysNoSection},
		{"section twice", "two sections leave it open which one is read", keysDoc(ok) + "\n" + keysDoc(ok), errKeysSectionTwice},
		{"no table", "prose without a table lists no keys", "### 8.4 Keys\n\nText only.\n", errKeysNoTable},
		{"table past next heading", "the next heading ends the section", "### 8.4 Keys\n\n### 8.5 Next\n\n| a | b |\n|---|---|\n" + ok + "\n", errKeysNoTable},
		{"no separator", "header without a separator is not a table", "### 8.4 Keys\n\n| Keys | Action |\n" + ok + "\n", errKeysBadSeparator},
		{"separator with text", "a data row in the separator slot is not a separator", "### 8.4 Keys\n\n| Keys | Action |\n| ab | cd |\n" + ok + "\n", errKeysBadSeparator},
		{"header only", "a table without rows lists no keys", keysDoc(), errKeysEmptyTable},
		{"label without backticks", "labels are code spans", keysDoc("| x | y |"), errKeysBadRow},
		{"empty label", "an empty code span names no key", keysDoc("| `` | y |"), errKeysBadRow},
		{"blank label", "a blank code span names no key", keysDoc("| ` ` | y |"), errKeysBadRow},
		{"empty action", "a binding without an action is not a row", keysDoc("| " + code("x") + " |  |"), errKeysBadRow},
		{"three columns", "the table has two columns", keysDoc("| " + code("x") + " | y | z |"), errKeysBadRow},
		{"one column", "the table has two columns", keysDoc("| " + code("x") + " |"), errKeysBadRow},
		{"two code spans in a cell", "a label is one code span", keysDoc("| " + code("x") + " " + code("y") + " | z |"), errKeysBadRow},
		{"label twice", "one binding per row", keysDoc(ok, ok), errKeysDuplicate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rows, err := parseSpecKeys([]byte(tc.doc))
			if !errors.Is(err, tc.want) {
				t.Errorf("why: %s\nparseSpecKeys error = %v, want %v", tc.why, err, tc.want)
			}
			if rows != nil {
				t.Errorf("why: %s\nparseSpecKeys returned rows %v along with an error", tc.why, rows)
			}
		})
	}
}

func specRoot(t *testing.T) string {
	t.Helper()

	start, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for dir := start; ; {
		_, specErr := os.Stat(filepath.Join(dir, "SPEC.md"))
		_, modErr := os.Stat(filepath.Join(dir, "go.mod"))
		if specErr == nil && modErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Skipf("SPEC.md next to go.mod was not found in %s or in any parent directory; the key map gate reads SPEC §8.4", start)

	return ""
}

func specKeyRows(t *testing.T) []specKeyRow {
	t.Helper()

	path := filepath.Join(specRoot(t), "SPEC.md")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	rows, err := parseSpecKeys(src)
	if err != nil {
		t.Fatalf("SPEC.md §8.4: %v", err)
	}
	if len(rows) < minSpecKeyRows {
		t.Fatalf("SPEC.md §8.4 parsed to %d rows, fewer than %d: the parser scanned nothing useful", len(rows), minSpecKeyRows)
	}

	return rows
}

var glyphNames = map[string]string{
	"↑":         "up",
	"↓":         "down",
	"→":         "right",
	"←":         "left",
	"Tab":       "tab",
	"Shift-Tab": "shift+tab",
	"Enter":     "enter",
	"Esc":       "esc",
	"Ctrl-C":    "ctrl+c",
}

var errGlyph = errors.New("token is neither a glyph of the table nor a single character")

func labelKeyNames(label string) ([]string, error) {
	tokens := strings.Fields(label)
	var names []string
	for _, tok := range tokens {
		if tok == "/" && len(tokens) > 1 {
			continue
		}
		if name, ok := glyphNames[tok]; ok {
			names = append(names, name)

			continue
		}
		if len([]rune(tok)) != 1 {
			return nil, errGlyph
		}
		names = append(names, tok)
	}

	return names, nil
}

func TestLabelKeyNamesAccepts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		label string
		want  []string
	}{
		{"Tab / Shift-Tab", []string{"tab", "shift+tab"}},
		{"↑ ↓ / j k", []string{"up", "down", "j", "k"}},
		{"→ ← / h l", []string{"right", "left", "h", "l"}},
		{"[ / ]", []string{"[", "]"}},
		{"/", []string{"/"}},
		{"?", []string{"?"}},
		{"R", []string{"R"}},
		{"Enter", []string{"enter"}},
		{"Esc", []string{"esc"}},
		{"q / Ctrl-C", []string{"q", "ctrl+c"}},
	}
	for _, tc := range cases {
		got, err := labelKeyNames(tc.label)
		if err != nil {
			t.Errorf("labelKeyNames(%q): %v", tc.label, err)

			continue
		}
		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("labelKeyNames(%q) (-want +got):\n%s", tc.label, diff)
		}
	}
}

func TestLabelKeyNamesRefuses(t *testing.T) {
	t.Parallel()

	for _, label := range []string{"Ctrl-X", "PgUp", "tab", "F1"} {
		if names, err := labelKeyNames(label); !errors.Is(err, errGlyph) {
			t.Errorf("labelKeyNames(%q) = %v, %v; want %v", label, names, err, errGlyph)
		}
	}
}

func TestKeyTableMatchesSpec84(t *testing.T) {
	t.Parallel()

	spec := specKeyRows(t)
	table := keyTable()

	var want, got []string
	for _, r := range spec {
		want = append(want, r.Label)
	}
	for _, r := range table {
		got = append(got, r.label)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("why: SPEC §8.4 gives one row per binding, in this order\nlabels of the registry against SPEC.md:%d.. (-spec +registry):\n%s", spec[0].Line, diff)
	}

	for _, r := range table {
		names, err := labelKeyNames(r.label)
		if err != nil {
			t.Errorf("label %q: %v", r.label, err)

			continue
		}
		var have []string
		for _, c := range r.chords {
			have = append(have, c.names...)
		}
		slices.Sort(names)
		slices.Sort(have)
		if diff := cmp.Diff(names, have); diff != "" {
			t.Errorf("why: the chords of a row name the keys its SPEC label shows\nrow %q (-label +chords):\n%s", r.label, diff)
		}
		if r.help == "" {
			t.Errorf("row %q has no help text", r.label)
		}
	}
	t.Logf("keys: %d rows in SPEC §8.4, %d in the registry", len(spec), len(table))
}

func TestKeyTableRoles(t *testing.T) {
	t.Parallel()

	var global, pending []string
	for _, r := range keyTable() {
		if r.global {
			global = append(global, r.label)
		}
		if r.pending {
			pending = append(pending, r.label)
		}
		if r.global && r.pending {
			t.Errorf("row %q is both global and pending", r.label)
		}
	}
	if diff := cmp.Diff([]string{"Tab / Shift-Tab", "i", "?", "q / Ctrl-C"}, global); diff != "" {
		t.Errorf("global rows (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"r", "R"}, pending); diff != "" {
		t.Errorf("why: the rows without a screen behind them in this release\npending rows (-want +got):\n%s", diff)
	}
}

func TestKeyTableIdentifiersAndNamesAreUnique(t *testing.T) {
	t.Parallel()

	ids := map[chordID]string{}
	names := map[string]string{}
	for _, r := range keyTable() {
		if len(r.chords) == 0 {
			t.Errorf("row %q has no chords", r.label)
		}
		for _, c := range r.chords {
			if prev, ok := ids[c.id]; ok {
				t.Errorf("why: findChord returns the first match\nchord id %d is in rows %q and %q", c.id, prev, r.label)
			}
			ids[c.id] = r.label
			if len(c.names) == 0 || c.hint == "" {
				t.Errorf("row %q has a chord without names or hint", r.label)
			}
			for _, n := range c.names {
				if prev, ok := names[n]; ok {
					t.Errorf("why: SPEC §8.4 binds a key once\nkey %q is in rows %q and %q", n, prev, r.label)
				}
				names[n] = r.label
			}
		}
	}
}

type bindingSet struct {
	where    string
	bindings []key.Binding
}

func allBindingSets(t *testing.T) []bindingSet {
	t.Helper()

	var sets []bindingSet
	for _, start := range []ScreenID{ScreenChecks, ScreenInput} {
		a := newApp(Options{Start: start})
		sets = append(sets, bindingSet{"globalKeys with active " + wantTitles[start], a.globalKeys()})
	}
	a := newApp(Options{})
	sets = append(sets, bindingSet{"helpKeys", a.helpKeys()})
	if len(a.screens) != len(wantTitles) {
		t.Fatalf("newApp builds %d screens, want %d", len(a.screens), len(wantTitles))
	}
	for _, s := range a.screens {
		sets = append(sets, bindingSet{"Keys of " + s.Title(), s.Keys()})
	}

	form := newApp(Options{Start: ScreenInput})
	form, _ = send(t, form, eventMsg{valueField("A", "zzz.a1", "block", "zzz-label")})
	sets = append(sets, bindingSet{"Keys of Input with a focused row", form.screens[ScreenInput].Keys()})
	form, _ = send(t, form, keyEnter)
	sets = append(sets, bindingSet{"Keys of Input while editing", form.screens[ScreenInput].Keys()})

	rerun := newApp(Options{Recheck: func([]Answer) <-chan events.Event { return nil }})
	sets = append(sets, bindingSet{"Keys of Checks with Recheck", rerun.screens[ScreenChecks].Keys()})

	menu := newApp(Options{Start: ScreenInput})
	menu, _ = send(t, menu, eventMsg{choiceEvent("zzz.c1", choiceFixOf(choiceField, "zzz failure"))})
	menu, _ = send(t, menu, keyEnter)
	sets = append(sets, bindingSet{"Keys of Input on a menu row", menu.screens[ScreenInput].Keys()})

	found := newApp(Options{Start: ScreenJob})
	for _, ev := range []events.Event{jobShownEvent(jobFixture("build", 0)), jobLogEvent("build", "zzz-hit\n")} {
		found, _ = send(t, found, eventMsg{ev})
	}
	for _, m := range []tea.Msg{keyO, keySlash} {
		found, _ = send(t, found, m)
	}
	sets = append(sets, bindingSet{"Keys of Job while typing a search", found.screens[ScreenJob].Keys()})
	for _, m := range append(typedText("zzz"), keyEnter) {
		found, _ = send(t, found, m)
	}
	sets = append(sets, bindingSet{"Keys of Job on Log with matches", found.screens[ScreenJob].Keys()})

	return sets
}

func registryNames() map[string]bool {
	out := map[string]bool{}
	for _, r := range keyTable() {
		for _, c := range r.chords {
			for _, n := range c.names {
				out[n] = true
			}
		}
	}

	return out
}

func TestEveryBoundKeyIsInRegistry(t *testing.T) {
	t.Parallel()

	known := registryNames()
	bound := 0
	for _, set := range allBindingSets(t) {
		for _, b := range set.bindings {
			for _, k := range b.Keys() {
				bound++
				if !known[k] {
					t.Errorf("why: every binding is built from the registry of SPEC §8.4 (ADR-0287)\n%s binds %q, which is no key of the registry", set.where, k)
				}
			}
		}
	}
	if bound == 0 {
		t.Fatal("no binding was inspected")
	}
}

func TestPendingRowsAreExactlyTheUnboundOnes(t *testing.T) {
	t.Parallel()

	used := map[string]bool{}
	for _, set := range allBindingSets(t) {
		for _, b := range set.bindings {
			for _, k := range b.Keys() {
				used[k] = true
			}
		}
	}
	for _, r := range keyTable() {
		for _, c := range r.chords {
			for _, n := range c.names {
				switch {
				case r.pending && used[n]:
					t.Errorf("why: a bound key must stop being pending, or the app swallows it with a notice\nrow %q is pending, yet %q is bound", r.label, n)
				case !r.pending && !used[n]:
					t.Errorf("why: a row without a binding is pending, not silently dead\nrow %q is not pending, yet %q is bound nowhere", r.label, n)
				}
			}
		}
	}
}

func TestKeybindingsUniqueInEveryState(t *testing.T) {
	t.Parallel()

	a := newApp(Options{})
	if got, want := len(a.screens), len(wantTitles); got != want {
		t.Fatalf("newApp builds %d screens, want %d", got, want)
	}
	for i, s := range a.screens {
		if s.Title() != wantTitles[i] {
			t.Errorf("screen %d is %q, want %q", i, s.Title(), wantTitles[i])
		}
		active := newApp(Options{Start: ScreenID(i)})
		if dup := duplicateKeys(active.globalKeys(), s.Keys()); len(dup) != 0 {
			t.Errorf("why: no keybinding is declared twice within a screen (SPEC §8.4)\n%s declares %v twice", s.Title(), dup)
		}
	}
	if dup := duplicateKeys(nil, a.helpKeys()); len(dup) != 0 {
		t.Errorf("why: no keybinding is declared twice within the help screen (SPEC §8.4)\nhelpKeys declares %v twice", dup)
	}

	form := newApp(Options{Start: ScreenInput})
	form, _ = send(t, form, eventMsg{valueField("A", "zzz.a1", "block", "zzz-label")})
	if dup := duplicateKeys(form.globalKeys(), form.screens[ScreenInput].Keys()); len(dup) != 0 {
		t.Errorf("why: no keybinding is declared twice within a screen (SPEC §8.4)\nInput with a focused row declares %v twice", dup)
	}
	form, _ = send(t, form, keyEnter)
	if dup := duplicateKeys(nil, form.screens[ScreenInput].Keys()); len(dup) != 0 {
		t.Errorf("why: no keybinding is declared twice within a screen (SPEC §8.4)\nInput while editing declares %v twice", dup)
	}
	for _, set := range allBindingSets(t) {
		if dup := duplicateKeys(nil, set.bindings); len(dup) != 0 {
			t.Errorf("why: no keybinding is declared twice (SPEC §8.4)\n%s declares %v twice", set.where, dup)
		}
	}
}
