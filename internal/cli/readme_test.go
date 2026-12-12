package cli_test

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
)

const readmeFile = "../../README.md"

func readReadme(t *testing.T) string {
	t.Helper()

	src, err := os.ReadFile(readmeFile)
	if err != nil {
		t.Fatalf("reading the README: %v", err)
	}

	return string(src)
}

var (
	commandWordPattern = regexp.MustCompile(`^[a-z][a-z-]*$`)
	cancelNotePattern  = regexp.MustCompile(`(?m)^- (.+?) cancel any command with code (\d)\.`)
)

func referenceCommandOf(cell string) string {
	for _, span := range codeSpans(cell) {
		rest, ok := strings.CutPrefix(span, "glci ")
		if !ok {
			continue
		}
		var words []string
		for _, w := range strings.Fields(rest) {
			if !commandWordPattern.MatchString(w) {
				break
			}
			words = append(words, w)
		}

		return strings.Join(words, " ")
	}

	return ""
}

func referenceCodesOf(cell string) []int {
	var out []int
	for _, s := range strings.Split(cell, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return nil
		}
		out = append(out, n)
	}

	return out
}

func readmeExitCodeProblems(readme, reference []string, cancel map[string][]string) []string {
	var out []string

	byCommand := map[string]bool{}
	byCode := map[string]map[string]bool{}
	var union []string
	for _, row := range reference {
		cells := tableCells(row)
		cmd := referenceCommandOf(cells[0])
		byCommand[cmd] = true
		for _, c := range strings.Split(cells[2], ",") {
			c = strings.TrimSpace(c)
			if byCode[c] == nil {
				byCode[c] = map[string]bool{}
				union = append(union, c)
			}
			byCode[c][cmd] = true
		}
	}
	sort.Strings(union)

	var first []string
	meaning := map[string]string{}
	for _, row := range readme {
		cells := tableCells(row)
		first = append(first, cells[0])
		meaning[cells[0]] = row
	}
	if !slices.Equal(first, union) {
		out = append(out, fmt.Sprintf("README lists codes %v, REFERENCE has %v", first, union))
	}

	for _, row := range readme {
		cells := tableCells(row)
		code := cells[0]
		named := map[string]bool{}
		unnamed := false
		for _, span := range codeSpans(cells[1]) {
			rest, ok := strings.CutPrefix(span, "glci ")
			if !ok {
				continue
			}
			words := strings.Fields(rest)
			found := false
			for n := len(words); n > 0 && !found; n-- {
				if cmd := strings.Join(words[:n], " "); byCommand[cmd] {
					named[cmd] = true
					found = true
				}
			}
			if !found {
				unnamed = true
				out = append(out, fmt.Sprintf("code %s: `%s` names no command of REFERENCE", code, span))
			}
		}
		if unnamed {
			continue
		}

		want := byCode[code]
		minority := 2*len(want) < len(reference)
		if !minority && len(named) == 0 {
			continue
		}
		var missing, extra []string
		for cmd := range want {
			if !named[cmd] {
				missing = append(missing, cmd)
			}
		}
		for cmd := range named {
			if !want[cmd] {
				extra = append(extra, cmd)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		if len(missing) > 0 || len(extra) > 0 {
			out = append(out, fmt.Sprintf("code %s: README misses %v and names %v that REFERENCE does not give it", code, missing, extra))
		}
	}

	var codes []string
	for code := range cancel {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		row, ok := meaning[code]
		if !ok {
			continue
		}
		for _, reason := range cancel[code] {
			if !strings.Contains(row, reason) {
				out = append(out, fmt.Sprintf("code %s: README row does not mention %s, which cancels with it", code, reason))
			}
		}
	}

	return out
}

func readmeExitCodeRows(t *testing.T, readme string) []string {
	t.Helper()

	var found []rawTable
	for _, tb := range rawTablesOf(readme, regexp.MustCompile(`^### Exit codes$`)) {
		if tb.heading != "" {
			found = append(found, tb)
		}
	}
	if len(found) != 1 || found[0].header != "| Code | Meaning |" {
		t.Fatalf("%s holds %d tables under \"### Exit codes\", want exactly one | Code | Meaning |", readmeFile, len(found))
	}

	return found[0].rows[1:]
}

func referenceCommandRows(t *testing.T, reference string) []string {
	t.Helper()

	for _, tb := range rawTablesOf(reference, regexp.MustCompile(`^## Commands$`)) {
		if tb.heading != "" && tb.header == "| Command | What it does | Exit codes |" {
			return tb.rows[1:]
		}
	}
	t.Fatalf("%s has no command table", referenceFile)

	return nil
}

func cancelReasonsOf(t *testing.T, reference string) map[string][]string {
	t.Helper()

	out := map[string][]string{}
	list := strings.NewReplacer(" and ", ", ")
	for _, m := range cancelNotePattern.FindAllStringSubmatch(referenceSection(t, reference, "Commands"), -1) {
		out[m[2]] = append(out[m[2]], strings.Split(list.Replace(m[1]), ", ")...)
	}
	if len(out) == 0 {
		t.Fatalf("%s has no note on what cancels a command", referenceFile)
	}

	return out
}

func TestReadmeExitCodesFollowTheReference(t *testing.T) {
	t.Parallel()

	reference := readReference(t)
	rows := referenceCommandRows(t, reference)

	problems := readmeExitCodeProblems(readmeExitCodeRows(t, readReadme(t)), rows, cancelReasonsOf(t, reference))
	if len(problems) > 0 {
		t.Errorf("%d differences between the README and the reference:\n%s", len(problems), strings.Join(problems, "\n"))
	}

	registry := map[string][]int{}
	for _, spec := range cli.Commands() {
		registry[spec.Name] = spec.Codes
	}
	for _, row := range rows {
		cmd := referenceCommandOf(tableCells(row)[0])
		want, ok := registry[cmd]
		if !ok {
			t.Errorf("the reference row of %q names a command the registry lacks", cmd)

			continue
		}
		got := referenceCodesOf(tableCells(row)[2])
		if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
			t.Errorf("the reference gives %q codes %v, the registry %v", cmd, got, want)
		}
	}
}

func TestReadmeExitCodeRule(t *testing.T) {
	t.Parallel()

	reference := []string{
		"|---|---|---|",
		"| `glci a` | x | 0, 1, 2, 3 |",
		"| `glci b <job>` | x | 0, 3, 6 |",
		"| `glci c [x...]` | x | 0, 3, 6 |",
		"| `glci d` | x | 0, 2, 3 |",
		"| `glci e` | x | 0, 2, 3 |",
	}[1:]
	cancel := map[string][]string{"3": {"Ctrl-C", "SIGTERM", "`q`"}}
	good := map[string]string{
		"0": "success",
		"1": "`glci a`: failed",
		"2": "does not resolve",
		"3": "usage error, cancelled with Ctrl-C, SIGTERM or `q`",
		"6": "`glci b`, `glci c`: differs",
	}
	build := func(over map[string]string, drop string) []string {
		var rows []string
		for _, code := range []string{"0", "1", "2", "3", "6"} {
			if code == drop {
				continue
			}
			text := good[code]
			if o, ok := over[code]; ok {
				text = o
			}
			rows = append(rows, "| "+code+" | "+text+" |")
		}

		return rows
	}

	tests := []struct {
		name string
		rows []string
		want int
	}{
		{name: "a right table", rows: build(nil, "")},
		{name: "row 6 names only b", rows: build(map[string]string{"6": "`glci b`: differs"}, ""), want: 1},
		{name: "row 6 names no command", rows: build(map[string]string{"6": "differs"}, ""), want: 1},
		{name: "row 2 names only d", rows: build(map[string]string{"2": "`glci d`: does not resolve"}, ""), want: 1},
		{name: "row 2 names no command", rows: build(map[string]string{"2": "does not resolve"}, "")},
		{name: "a span that names no command", rows: build(map[string]string{"1": "`glci zzz`: failed"}, ""), want: 1},
		{name: "a row of a code is missing", rows: build(nil, "6"), want: 1},
		{name: "a cancel reason is missing", rows: build(map[string]string{"3": "usage error, cancelled with Ctrl-C or SIGTERM"}, ""), want: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := readmeExitCodeProblems(tc.rows, reference, cancel)
			if len(got) != tc.want {
				t.Errorf("problems = %d, want %d:\n%s", len(got), tc.want, strings.Join(got, "\n"))
			}
		})
	}
}
