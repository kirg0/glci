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

const releaseWorkflowFile = "../../.github/workflows/release.yml"

var (
	readmeSignerPattern   = regexp.MustCompile(`--certificate-identity-regexp '([^']*)'`)
	readmeIssuerPattern   = regexp.MustCompile(`--certificate-oidc-issuer (\S+)`)
	workflowSignerPattern = regexp.MustCompile(`(?m)^  SIGNER_IDENTITY: '([^']*)'\r?$`)
	workflowIssuerPattern = regexp.MustCompile(`(?m)^  SIGNER_ISSUER: (\S+)\r?$`)
)

func readmeSignatureProblems(readme, workflow string) []string {
	signer := workflowSignerPattern.FindStringSubmatch(workflow)
	issuer := workflowIssuerPattern.FindStringSubmatch(workflow)
	if signer == nil || issuer == nil {
		return []string{"the release workflow sets no SIGNER_IDENTITY or no SIGNER_ISSUER"}
	}

	var problems []string
	re, err := regexp.Compile(signer[1])
	if err != nil {
		problems = append(problems, fmt.Sprintf("SIGNER_IDENTITY does not compile: %v", err))
	} else {
		accept := "https://github.com/kirg0/glci/.github/workflows/release.yml@refs/tags/v1.1.1"
		if !re.MatchString(accept) {
			problems = append(problems, "SIGNER_IDENTITY rejects "+accept)
		}
		for _, reject := range []string{
			"https://github.com/kirg0/glci/.github/workflows/release.yml@refs/heads/main",
			"https://github.com/kirg0/glci/.github/workflows/ci.yml@refs/tags/v1.1.1",
			"https://github.com/kirg0/glci/.github/workflows/releaseXyml@refs/tags/v1.1.1",
			"https://github.com/other/glci/.github/workflows/release.yml@refs/tags/v1.1.1",
			"https://example.com/https://github.com/kirg0/glci/.github/workflows/release.yml@refs/tags/v1.1.1",
		} {
			if re.MatchString(reject) {
				problems = append(problems, "SIGNER_IDENTITY accepts "+reject)
			}
		}
	}
	if n := strings.Count(workflow, `--certificate-identity-regexp "$SIGNER_IDENTITY"`); n < 2 {
		problems = append(problems, fmt.Sprintf("the release workflow verifies with SIGNER_IDENTITY %d times, want the archives and the image", n))
	}

	for _, command := range []string{"cosign verify-blob ", "cosign verify ghcr.io/kirg0/glci:"} {
		if !strings.Contains(readme, command) {
			problems = append(problems, fmt.Sprintf("the README does not run %q", command))
		}
	}
	for _, flag := range []struct {
		pattern *regexp.Regexp
		want    string
	}{
		{pattern: readmeSignerPattern, want: signer[1]},
		{pattern: readmeIssuerPattern, want: issuer[1]},
	} {
		found := flag.pattern.FindAllStringSubmatch(readme, -1)
		if len(found) != 2 {
			problems = append(problems, fmt.Sprintf("the README has %d matches of %s, want one for the archive and one for the image", len(found), flag.pattern))
		}
		for _, f := range found {
			if f[1] != flag.want {
				problems = append(problems, fmt.Sprintf("the README verifies with %s, the release workflow with %s", f[1], flag.want))
			}
		}
	}

	return problems
}

func TestReadmeVerifiesSignaturesAsTheReleaseWorkflowDoes(t *testing.T) {
	t.Parallel()

	workflow, err := os.ReadFile(releaseWorkflowFile)
	if err != nil {
		t.Fatalf("reading the release workflow: %v", err)
	}
	for _, p := range readmeSignatureProblems(readReadme(t), string(workflow)) {
		t.Error(p)
	}
}

func TestReadmeSignatureRule(t *testing.T) {
	t.Parallel()

	const signer = `^https://github\.com/kirg0/glci/\.github/workflows/release\.yml@refs/tags/v`
	const issuer = "https://token.actions.githubusercontent.com"
	workflow := func(signer string, verifies int) string {
		return "env:\n  SIGNER_IDENTITY: '" + signer + "'\n  SIGNER_ISSUER: " + issuer + "\n" +
			strings.Repeat(`cosign verify --certificate-identity-regexp "$SIGNER_IDENTITY"`+"\n", verifies)
	}
	readme := func(blob, image string) string {
		return "cosign verify-blob a.tar.gz --certificate-identity-regexp '" + blob + "' --certificate-oidc-issuer " + issuer + "\n" +
			"cosign verify ghcr.io/kirg0/glci:1.1 --certificate-identity-regexp '" + image + "' --certificate-oidc-issuer " + issuer + "\n"
	}

	tests := []struct {
		name     string
		readme   string
		workflow string
		want     int
	}{
		{name: "a right pair", readme: readme(signer, signer), workflow: workflow(signer, 2)},
		{name: "the README image line drifts", readme: readme(signer, signer+"[0-9]"), workflow: workflow(signer, 2), want: 1},
		{name: "the README has no image line", readme: strings.SplitAfter(readme(signer, signer), "\n")[0], workflow: workflow(signer, 2), want: 3},
		{name: "the workflow verifies the archives only", readme: readme(signer, signer), workflow: workflow(signer, 1), want: 1},
		{name: "an unanchored expression", readme: readme(signer[1:], signer[1:]), workflow: workflow(signer[1:], 2), want: 1},
		{name: "an unescaped dot", readme: readme(`^https://github\.com/kirg0/glci/\.github/workflows/release.yml@refs/tags/v`, `^https://github\.com/kirg0/glci/\.github/workflows/release.yml@refs/tags/v`), workflow: workflow(`^https://github\.com/kirg0/glci/\.github/workflows/release.yml@refs/tags/v`, 2), want: 1},
		{name: "no SIGNER_IDENTITY", readme: readme(signer, signer), workflow: "env: {}\n", want: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := readmeSignatureProblems(tc.readme, tc.workflow)
			if len(got) != tc.want {
				t.Errorf("problems = %d, want %d:\n%s", len(got), tc.want, strings.Join(got, "\n"))
			}
		})
	}
}
