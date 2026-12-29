package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	pmxCasesFile = "../../testdata/matrix/cli/cases.yaml"
	pmxDir       = "../../testdata/matrix/cli"
	pmxReadme    = "../../testdata/matrix/cli/README.md"
)

type pmxGolden struct {
	name string
	args []string
	code int
}

var pmxGoldens = []pmxGolden{
	{name: "release_train", args: []string{"main", "mr", "nightly", "release"}, code: 0},
}

var pmxGoldenFiles = []string{".gitlab-ci.yml", ".glci/config.yml"}

var pmxGoldenSuffixes = []string{".glyphs.txt", ".letters.txt", ".ndjson"}

type pmxCase struct {
	Name     string            `yaml:"name"`
	Why      string            `yaml:"why"`
	Files    map[string]string `yaml:"files"`
	BOM      *bool             `yaml:"bom"`
	Args     []string          `yaml:"args"`
	Code     *int              `yaml:"code"`
	Columns  []string          `yaml:"columns"`
	Glyphs   [][]string        `yaml:"glyphs"`
	Letters  [][]string        `yaml:"letters"`
	Sections []pmxSection      `yaml:"sections"`
}

type pmxSection struct {
	Profile     string     `yaml:"profile"`
	Resolve     string     `yaml:"resolve"`
	Errors      []pmxError `yaml:"errors"`
	Resolved    *bool      `yaml:"resolved"`
	Failed      []string   `yaml:"failed"`
	UserSkipped []string   `yaml:"user_skipped"`
}

type pmxError struct {
	Code string `yaml:"code"`
	File string `yaml:"file"`
	At   string `yaml:"at"`
}

type pmxEvent struct {
	Event string
	Data  pmxData
}

type pmxData struct {
	Profile  *string `json:"profile"`
	Resolve  string  `json:"resolve"`
	Command  string  `json:"command"`
	ID       string  `json:"id"`
	Group    string  `json:"group"`
	Status   string  `json:"status"`
	Reason   string  `json:"reason"`
	Code     string  `json:"code"`
	Pos      *pmxPos `json:"pos"`
	ExitCode *int    `json:"exit_code"`
}

type pmxPos struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
}

var pmxMarks = []string{"✓", "⏱", "⏸", "⚠", "⊘", "·", "✗"}

var pmxProfileChecks = []string{"job.excluded", "job.needs.excluded", "pipe.empty"}

func pmxArgs(dir string, args []string, extra ...string) []string {
	out := []string{"matrix", "-C", dir, "--no-git"}
	out = append(out, args...)

	return append(out, extra...)
}

func pmxRepo(t *testing.T, row pmxCase) string {
	t.Helper()

	files := make(map[string]string, len(row.Files))
	for rel, src := range row.Files {
		files[rel] = src
	}
	if *row.BOM {
		files[".gitlab-ci.yml"] = string([]byte{0xEF, 0xBB, 0xBF}) + files[".gitlab-ci.yml"]
	}
	dir := testfs.TempDir(t)
	writeTree(t, dir, files)

	return dir
}

func pmxTable(columns []string, rows [][]string) string {
	lines := append([][]string{append([]string{"JOB"}, columns...)}, rows...)
	widths := make([]int, len(columns)+1)
	for _, l := range lines {
		for i, c := range l {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	var b strings.Builder
	for _, l := range lines {
		var line strings.Builder
		for i, c := range l {
			if i > 0 {
				line.WriteString("  ")
			}
			line.WriteString(c)
			line.WriteString(strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c)))
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteString("\n")
	}

	return b.String()
}

func pmxCut(stdout, want string) (table, rest string) {
	header, _, _ := strings.Cut(want, "\n")
	lines := strings.SplitAfter(stdout, "\n")
	at := slices.Index(lines, header+"\n")
	if at < 0 {
		return "", ""
	}
	end := min(at+strings.Count(want, "\n"), len(lines))

	return strings.Join(lines[at:end], ""), strings.Join(lines[end:], "")
}

func TestMatrixTable(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	for _, row := range loadMatrixCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			t.Logf("the expected cells and stream come from the decisions of ADR-0253, not from an oracle: %s", row.Why)
			dir := pmxRepo(t, row)
			checkMatrixGlyphs(t, row, dir)
			checkMatrixLetters(t, row, dir)
			checkMatrixStream(t, row, dir, spec)
		})
	}
}

func checkMatrixGlyphs(t *testing.T, row pmxCase, dir string) {
	t.Helper()

	got := runCLI(t, pmxArgs(dir, row.Args, "--output", "plain"))
	if got.code != *row.Code {
		t.Errorf("why: %s\nplain: exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", row.Why, got.code, *row.Code, got.stdout, got.stderr)
	}
	want := pmxTable(row.Columns, row.Glyphs)
	head, rest := pmxCut(got.stdout, want)
	if diff := cmp.Diff(want, head); diff != "" {
		t.Errorf("why: %s\nthe table of glyphs (-want +got):\n%s\nstdout:\n%s", row.Why, diff, got.stdout)
	}
	checkMatrixLegend(t, row, rest)
	checkMatrixProfileErrors(t, row, got)
	for name, out := range map[string]string{"stdout": got.stdout, "stderr": got.stderr} {
		if strings.ContainsRune(out, 0x1b) {
			t.Errorf("%s holds an escape byte; plain output carries no ANSI (ADR-0221):\n%q", name, out)
		}
	}

	again := runCLI(t, pmxArgs(dir, row.Args, "--output", "plain"))
	if diff := cmp.Diff(got, again, cmp.AllowUnexported(cliRun{})); diff != "" {
		t.Errorf("why: %s\ntwo runs over the same input differ (-first +second):\n%s", row.Why, diff)
	}
}

func checkMatrixLegend(t *testing.T, row pmxCase, rest string) {
	t.Helper()

	used := map[string]bool{}
	for _, cells := range row.Glyphs {
		for _, cell := range cells[1:] {
			for _, mark := range pmxMarks {
				if strings.Contains(cell, mark) {
					used[mark] = true
				}
			}
		}
	}
	legend := ""
	for line := range strings.Lines(rest) {
		if strings.TrimSpace(line) != "" {
			legend = strings.TrimSuffix(line, "\n")

			break
		}
	}
	for _, mark := range pmxMarks {
		if has := strings.Contains(legend, mark); has != used[mark] {
			t.Errorf("why: %s\nthe legend under the table holds %s: %t, the table uses it: %t (ADR-0253 D3: only the marks met)\nlegend: %q",
				row.Why, mark, has, used[mark], legend)
		}
	}
}

func checkMatrixProfileErrors(t *testing.T, row pmxCase, got cliRun) {
	t.Helper()

	var lines []string
	for _, out := range []string{got.stdout, got.stderr} {
		lines = append(lines, strings.Split(out, "\n")...)
	}
	for _, s := range row.Sections {
		prefix := `profile "` + s.Profile + `": `
		printed := slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(strings.TrimPrefix(l, "glci: "), prefix) })
		switch {
		case !*s.Resolved && !printed:
			t.Errorf("why: %s\nprofile %s failed to resolve and no line opens with %q (ADR-0253 D3)\nstdout:\n%s\nstderr:\n%s",
				row.Why, s.Profile, prefix, got.stdout, got.stderr)
		case len(s.Errors) == 0 && printed:
			t.Errorf("why: %s\nprofile %s has no diagnostics and a line opens with %q\nstdout:\n%s\nstderr:\n%s",
				row.Why, s.Profile, prefix, got.stdout, got.stderr)
		}
	}
}

func checkMatrixLetters(t *testing.T, row pmxCase, dir string) {
	t.Helper()

	got := runCLI(t, pmxArgs(dir, row.Args, "--output", "plain", "--no-color"))
	if got.code != *row.Code {
		t.Errorf("why: %s\nplain --no-color: exit code = %d, want %d\nstderr:\n%s", row.Why, got.code, *row.Code, got.stderr)
	}
	want := pmxTable(row.Columns, row.Letters)
	head, _ := pmxCut(got.stdout, want)
	if diff := cmp.Diff(want, head); diff != "" {
		t.Errorf("why: %s\nthe table of letters (-want +got):\n%s\nstdout:\n%s", row.Why, diff, got.stdout)
	}
	for name, out := range map[string]string{"stdout": got.stdout, "stderr": got.stderr} {
		for i := range len(out) {
			if out[i] >= utf8.RuneSelf || out[i] == 0x1b {
				t.Errorf("why: %s\n%s holds byte %#x at offset %d; under --no-color the whole output is plain ASCII (ADR-0221)", row.Why, name, out[i], i)

				break
			}
		}
	}
}

func pmxEvents(t *testing.T, lines []streamLine) []pmxEvent {
	t.Helper()

	out := make([]pmxEvent, 0, len(lines))
	for _, l := range lines {
		var d pmxData
		if err := json.Unmarshal(l.Data, &d); err != nil {
			t.Fatalf("%s: %v: %s", l.Event, err, l.Data)
		}
		out = append(out, pmxEvent{Event: l.Event, Data: d})
	}

	return out
}

type pmxColumn struct {
	Profile string
	Resolve string
}

func checkMatrixStream(t *testing.T, row pmxCase, dir string, spec map[string][]string) {
	t.Helper()

	got := runCLI(t, pmxArgs(dir, row.Args, "--output", "json"))
	if got.code != *row.Code {
		t.Errorf("why: %s\njson: exit code = %d, want %d\nstderr:\n%s", row.Why, got.code, *row.Code, got.stderr)
	}
	evs := pmxEvents(t, checkStreamLines(t, got.stdout, spec))

	count := map[string]int{}
	for _, ev := range evs {
		count[ev.Event]++
	}
	for _, once := range []string{"run_started", "pipeline_finished"} {
		if count[once] != 1 {
			t.Errorf("why: %s\n%s appears %d times, want once: the matrix is one run (ADR-0253 D4)", row.Why, once, count[once])
		}
	}
	if len(evs) < 2 {
		t.Fatalf("why: %s\nthe stream holds %d events, want run_started, the sections and pipeline_finished", row.Why, len(evs))
	}
	first, last := evs[0], evs[len(evs)-1]
	if first.Event != "run_started" {
		t.Fatalf("why: %s\nfirst event = %s, want run_started", row.Why, first.Event)
	}
	if first.Data.Command != "matrix" || first.Data.Profile == nil || *first.Data.Profile != "" {
		t.Errorf("why: %s\nrun_started names command %q and profile %v, want matrix and an empty profile (ADR-0253 D4)",
			row.Why, first.Data.Command, pmxString(first.Data.Profile))
	}
	if last.Event != "pipeline_finished" {
		t.Fatalf("why: %s\nlast event = %s, want pipeline_finished", row.Why, last.Event)
	}
	if last.Data.ExitCode == nil || *last.Data.ExitCode != *row.Code {
		t.Errorf("why: %s\npipeline_finished exit_code = %v, want %d", row.Why, last.Data.ExitCode, *row.Code)
	}

	var columns []pmxColumn
	var sections [][]pmxEvent
	var set []pmxEvent
	for i, ev := range evs[1 : len(evs)-1] {
		if ev.Event == "profile_started" {
			if len(set) > 0 {
				t.Errorf("why: %s\nprofile_started of %s comes after the section of the set; the set follows every profile (decision D4 of cfg.unreachable)", row.Why, pmxString(ev.Data.Profile))
			}
			columns = append(columns, pmxColumn{Profile: pmxString(ev.Data.Profile), Resolve: ev.Data.Resolve})
			sections = append(sections, nil)

			continue
		}
		if ev.Data.Profile == nil && ev.Event != "error" {
			set = append(set, ev)

			continue
		}
		if len(sections) == 0 {
			t.Errorf("why: %s\nevent %d (%s) comes before the first profile_started", row.Why, i+2, ev.Event)

			continue
		}
		sections[len(sections)-1] = append(sections[len(sections)-1], ev)
	}

	want := make([]pmxColumn, 0, len(row.Sections))
	for _, s := range row.Sections {
		want = append(want, pmxColumn{Profile: s.Profile, Resolve: s.Resolve})
	}
	if diff := cmp.Diff(want, columns); diff != "" {
		t.Fatalf("why: %s\nprofile_started, in order (-want +got):\n%s", row.Why, diff)
	}
	for i, s := range row.Sections {
		checkMatrixSection(t, row, s, sections[i])
	}
	checkMatrixSet(t, row, set)
}

func checkMatrixSet(t *testing.T, row pmxCase, evs []pmxEvent) {
	t.Helper()

	var shape, ids []string
	for _, ev := range evs {
		shape = append(shape, ev.Event)
		if ev.Event == "check_result" {
			ids = append(ids, ev.Data.ID)
		}
	}
	if diff := cmp.Diff([]string{"checks_planned", "check_started", "check_result", "checks_finished"}, shape); diff != "" {
		t.Errorf("why: %s\nthe section of the set, the kinds of events in order (-want +got):\n%s", row.Why, diff)
	}
	if diff := cmp.Diff([]string{"cfg.unreachable"}, ids); diff != "" {
		t.Errorf("why: %s\nthe checks of the section of the set (-want +got):\n%s", row.Why, diff)
	}
}

func pmxString(s *string) string {
	if s == nil {
		return "<absent>"
	}

	return *s
}

func checkMatrixSection(t *testing.T, row pmxCase, want pmxSection, evs []pmxEvent) {
	t.Helper()

	where := "why: " + row.Why + "\nsection " + want.Profile
	var shape []string
	var errs []pmxEvent
	failed, skipped, eIDs := []string{}, []string{}, []string{}
	groupB := 0
	for _, ev := range evs {
		if p := pmxString(ev.Data.Profile); p != want.Profile {
			t.Errorf("%s: %s carries profile %s, want %s (ADR-0253 D4)", where, ev.Event, p, want.Profile)
		}
		if n := len(shape); ev.Event != "check_started" && (n == 0 || shape[n-1] != ev.Event || (ev.Event != "error" && ev.Event != "check_result")) {
			shape = append(shape, ev.Event)
		}
		switch ev.Event {
		case "error":
			errs = append(errs, ev)
		case "check_result":
			switch ev.Data.Group {
			case "B":
				groupB++
			case "E":
				eIDs = append(eIDs, ev.Data.ID)
			default:
				t.Errorf("%s: check_result %s of group %s; matrix runs group B and three checks of group E (SPEC §4.6)", where, ev.Data.ID, ev.Data.Group)
			}
			if ev.Data.Status == "fail" {
				failed = append(failed, ev.Data.ID)
			}
			if ev.Data.Status == "skip" && ev.Data.Reason == "user_skipped" {
				skipped = append(skipped, ev.Data.ID)
			}
		}
	}

	wantShape := []string{}
	if len(want.Errors) > 0 {
		wantShape = append(wantShape, "error")
	}
	if *want.Resolved {
		wantShape = append(wantShape, "pipeline_resolved")
	}
	wantShape = append(wantShape, "checks_planned", "check_result", "checks_finished")
	if diff := cmp.Diff(wantShape, shape); diff != "" {
		t.Errorf("%s: the kinds of events in order (-want +got):\n%s", where, diff)
	}

	slices.Sort(eIDs)
	if diff := cmp.Diff(pmxProfileChecks, eIDs); diff != "" {
		t.Errorf("%s: the checks of group E (-want +got):\n%s", where, diff)
	}
	switch {
	case want.Resolve == "fork" && groupB != 0:
		t.Errorf("%s: a fork repeats %d results of group B; group B runs once per real resolve (ADR-0253 D4)", where, groupB)
	case want.Resolve == "run" && groupB == 0:
		t.Errorf("%s: a real resolve reports no check of group B (ADR-0253 D4)", where)
	}

	if diff := cmp.Diff(want.Failed, failed); diff != "" {
		t.Errorf("%s: checks with status fail, in order (-want +got):\n%s", where, diff)
	}
	if diff := cmp.Diff(want.UserSkipped, skipped); diff != "" {
		t.Errorf("%s: checks skipped as user_skipped, in order (-want +got):\n%s", where, diff)
	}
	checkMatrixErrors(t, row, want, errs, where)
}

func checkMatrixErrors(t *testing.T, row pmxCase, want pmxSection, errs []pmxEvent, where string) {
	t.Helper()

	codes := make([]string, 0, len(errs))
	for _, e := range errs {
		codes = append(codes, e.Data.Code)
	}
	wantCodes := make([]string, 0, len(want.Errors))
	for _, e := range want.Errors {
		wantCodes = append(wantCodes, e.Code)
	}
	if diff := cmp.Diff(wantCodes, codes); diff != "" {
		t.Errorf("%s: codes of the error events (-want +got):\n%s", where, diff)

		return
	}
	for i, e := range want.Errors {
		p := errs[i].Data.Pos
		switch {
		case e.At == "" && p != nil:
			t.Errorf("%s: %s carries pos %+v; the row says it has none", where, e.Code, *p)
		case e.At == "":
		case p == nil:
			t.Errorf("%s: %s carries no pos; the row says it points at %q", where, e.Code, e.At)
		case p.File != e.File:
			t.Errorf("%s: %s points into %s, want %s", where, e.Code, p.File, e.File)
		default:
			src := []byte(row.Files[e.File])
			if text := textAt(src, p.Line, p.Col); !strings.HasPrefix(text, e.At) {
				t.Errorf("%s: %s points at line %d col %d, where the fixture reads %q; want it to read %q", where, e.Code, p.Line, p.Col, text, e.At)
			}
		}
	}
}

func loadMatrixCases(t *testing.T) []pmxCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(pmxCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []pmxCase
	dec, err := yamlutil.Decode(pmxCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", pmxCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", pmxCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", pmxCasesFile)
	}

	seen := map[string]bool{}
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "" || len(row.Files) == 0:
			t.Fatalf("row %d lacks a name, a why or files", i+1)
		case row.BOM == nil || row.Args == nil || row.Code == nil || row.Columns == nil || row.Glyphs == nil || row.Letters == nil || row.Sections == nil:
			t.Fatalf("row %s leaves out one of bom, args, code, columns, glyphs, letters, sections; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
		checkMatrixCaseShape(t, row)
	}

	return rows
}

func checkMatrixCaseShape(t *testing.T, row pmxCase) {
	t.Helper()

	if len(row.Glyphs) != len(row.Letters) {
		t.Fatalf("row %s: %d rows of glyphs, %d of letters", row.Name, len(row.Glyphs), len(row.Letters))
	}
	for i := range row.Glyphs {
		if len(row.Glyphs[i]) != len(row.Columns)+1 || len(row.Letters[i]) != len(row.Columns)+1 {
			t.Fatalf("row %s: table row %d is not a job and a cell per column", row.Name, i+1)
		}
		if row.Glyphs[i][0] != row.Letters[i][0] {
			t.Fatalf("row %s: table row %d names %q in glyphs and %q in letters", row.Name, i+1, row.Glyphs[i][0], row.Letters[i][0])
		}
	}
	profiles := make([]string, 0, len(row.Sections))
	for _, s := range row.Sections {
		profiles = append(profiles, s.Profile)
		switch {
		case s.Resolve != "run" && s.Resolve != "fork":
			t.Fatalf("row %s: section %s resolves %q, want run or fork", row.Name, s.Profile, s.Resolve)
		case s.Errors == nil || s.Resolved == nil || s.Failed == nil || s.UserSkipped == nil:
			t.Fatalf("row %s: section %s leaves out one of errors, resolved, failed, user_skipped", row.Name, s.Profile)
		}
		for _, e := range s.Errors {
			if e.At != "" && row.Files[e.File] == "" {
				t.Fatalf("row %s: section %s points into %q, which is no file of the row", row.Name, s.Profile, e.File)
			}
		}
	}
	if diff := cmp.Diff(row.Columns, profiles); diff != "" {
		t.Fatalf("row %s: columns against the profiles of the sections (-columns +sections):\n%s", row.Name, diff)
	}
}

func TestMatrixRefusesItsUsageErrors(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\n",
		".glci/config.yml": "profiles:\n  zeta:\n    source: web\n    ref: main\n  alpha:\n    source: api\n    ref: main\n",
	}
	tests := []struct {
		name   string
		why    string
		args   []string
		stderr string
		exact  bool
	}{
		{
			name:   "an undefined profile among defined ones",
			why:    "ADR-0253 D1 and D5: the set is checked whole before any resolve, nothing of alpha is drawn",
			args:   []string{"alpha", "ghost"},
			stderr: "glci: profile \"ghost\" is not defined in .glci/config.yml\n",
		},
		{
			name:   "an undefined profile through --profile",
			why:    "ADR-0253 D1: the same path as --profile of every other command (ADR-0250)",
			args:   []string{"--profile", "ghost"},
			stderr: "glci: profile \"ghost\" is not defined in .glci/config.yml\n",
		},
		{
			name:   "--profile beside a profile argument",
			why:    "ADR-0253 D1: the two ways of naming the set do not mix",
			args:   []string{"--profile", "alpha", "zeta"},
			stderr: "glci: --profile and profile arguments are mutually exclusive\n",
			exact:  true,
		},
		{
			name:   "--profile default beside a profile argument",
			why:    "ADR-0253 D1: a flag given with its default value is still given",
			args:   []string{"--profile", "default", "alpha"},
			stderr: "glci: --profile and profile arguments are mutually exclusive\n",
			exact:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, files)
			got := runCLI(t, pmxArgs(dir, append([]string{"--source", "push", "--ref", "main"}, tc.args...)))
			if got.code != 3 {
				t.Errorf("why: %s\nexit code = %d, want 3\nstderr: %q", tc.why, got.code, got.stderr)
			}
			if tc.exact && got.stderr != tc.stderr {
				t.Errorf("why: %s\nstderr = %q, want %q", tc.why, got.stderr, tc.stderr)
			}
			if !tc.exact && !strings.HasPrefix(got.stderr, tc.stderr) {
				t.Errorf("why: %s\nstderr = %q, want it to open with %q", tc.why, got.stderr, tc.stderr)
			}
			if tc.exact && got.stdout != "" {
				t.Errorf("why: %s\nstdout = %q, want nothing: a usage error comes before the run", tc.why, got.stdout)
			}
			if strings.Contains(got.stdout, "JOB") || strings.Contains(got.stdout, "build") {
				t.Errorf("why: %s\nstdout draws a table or names a job, want neither: code 3 comes before any resolve\n%s", tc.why, got.stdout)
			}
		})
	}
}

func TestMatrixProfileFlagIsOneProfileArgument(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\nnightly:\n  script: [make soak]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n",
		".glci/config.yml": "profiles:\n  zeta:\n    source: web\n    ref: main\n  nightly:\n    source: schedule\n    ref: main\n",
	})
	for _, output := range []string{"plain", "json"} {
		t.Run(output, func(t *testing.T) {
			t.Parallel()

			flag := runCLI(t, pmxArgs(dir, []string{"--source", "push", "--ref", "main", "--profile", "nightly"}, "--output", output))
			arg := runCLI(t, pmxArgs(dir, []string{"--source", "push", "--ref", "main", "nightly"}, "--output", output))
			if flag.code != 0 || !strings.Contains(flag.stdout, "nightly") {
				t.Fatalf("--profile nightly: exit code %d, stdout does not name nightly; the comparison below would prove nothing\nstdout:\n%s\nstderr:\n%s",
					flag.code, flag.stdout, flag.stderr)
			}
			if output == "json" {
				flag.stdout = normaliseGoldenStream(t, flag.stdout, dir)
				arg.stdout = normaliseGoldenStream(t, arg.stdout, dir)
			}
			if diff := cmp.Diff(arg, flag, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("matrix nightly against matrix --profile nightly (-argument +flag):\n%s\nADR-0253 D1: one --profile is one argument", diff)
			}
		})
	}
}

func pmxGoldenRepo(t *testing.T, name string) string {
	t.Helper()

	files := map[string]string{}
	for _, rel := range pmxGoldenFiles {
		src, err := os.ReadFile(filepath.Join(filepath.FromSlash(pmxDir), name, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading the fixture: %v", err)
		}
		files[rel] = string(src)
	}
	dir := testfs.TempDir(t)
	writeTree(t, dir, files)

	return dir
}

func pmxNormalisePlain(out, root string) string {
	out = strings.ReplaceAll(out, root, "<root>")

	return strings.ReplaceAll(out, filepath.ToSlash(root), "<root>")
}

func TestMatrixMatchesTheGolden(t *testing.T) {
	t.Parallel()

	for _, g := range pmxGoldens {
		for _, suffix := range pmxGoldenSuffixes {
			t.Run(g.name+suffix, func(t *testing.T) {
				t.Parallel()

				dir := pmxGoldenRepo(t, g.name)
				run := func() string {
					var got cliRun
					switch suffix {
					case ".glyphs.txt":
						got = runCLI(t, pmxArgs(dir, g.args, "--output", "plain"))
					case ".letters.txt":
						got = runCLI(t, pmxArgs(dir, g.args, "--output", "plain", "--no-color"))
					default:
						got = runCLI(t, pmxArgs(dir, g.args, "--output", "json"))
					}
					if got.code != g.code {
						t.Errorf("exit code = %d, want %d\nstderr:\n%s", got.code, g.code, got.stderr)
					}
					if got.stderr != "" {
						t.Errorf("stderr = %q, want nothing beside the table", got.stderr)
					}
					if suffix == ".ndjson" {
						return normaliseGoldenStream(t, got.stdout, dir)
					}

					return pmxNormalisePlain(got.stdout, dir)
				}
				first, second := run(), run()
				if diff := cmp.Diff(first, second); diff != "" {
					t.Errorf("two runs over the same input differ (-first +second):\n%s", diff)
				}

				golden := filepath.Join(filepath.FromSlash(pmxDir), g.name+suffix)
				if *update {
					if err := os.WriteFile(golden, []byte(first), 0o644); err != nil {
						t.Fatalf("writing the golden: %v", err)
					}

					return
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestMatrixMatchesTheGolden -update`", err)
				}
				if diff := cmp.Diff(string(want), first); diff != "" {
					t.Errorf("%s (-golden +got):\n%s\nthe golden pins glci's own form of the job x profile table (SPEC §7.4, ADR-0253); GitLab has none", g.name+suffix, diff)
				}
			})
		}
	}
}

var pmxReadmeRow = regexp.MustCompile("^\\| `([a-z0-9_]+)` \\|")

// Not parallel: under -update the golden test rewrites the directory this one reads
func TestEveryMatrixGoldenIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	listed := make([]string, 0, len(pmxGoldens))
	for _, g := range pmxGoldens {
		listed = append(listed, g.name)
	}
	slices.Sort(listed)

	entries, err := os.ReadDir(filepath.FromSlash(pmxDir))
	if err != nil {
		t.Fatalf("reading %s: %v", pmxDir, err)
	}
	var dirs []string
	goldens := map[string][]string{}
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == "cases.yaml" || name == "README.md":
		case e.IsDir():
			dirs = append(dirs, name)
		default:
			base, suffix, ok := strings.Cut(name, ".")
			if !ok || !slices.Contains(pmxGoldenSuffixes, "."+suffix) {
				t.Errorf("%s holds %s, which is neither a fixture directory nor a golden", pmxDir, name)

				continue
			}
			goldens[base] = append(goldens[base], "."+suffix)
		}
	}
	if diff := cmp.Diff(listed, dirs); diff != "" {
		t.Errorf("pmxGoldens against the fixture directories of %s (-list +disk):\n%s", pmxDir, diff)
	}
	var bases []string
	for base, suffixes := range goldens {
		bases = append(bases, base)
		slices.Sort(suffixes)
		want := slices.Sorted(slices.Values(pmxGoldenSuffixes))
		if diff := cmp.Diff(want, suffixes); diff != "" {
			t.Errorf("goldens of %s (-want +disk):\n%s", base, diff)
		}
	}
	slices.Sort(bases)
	if diff := cmp.Diff(listed, bases); diff != "" {
		t.Errorf("pmxGoldens against the goldens of %s (-list +disk):\n%s", pmxDir, diff)
	}

	src, err := os.ReadFile(filepath.FromSlash(pmxReadme))
	if err != nil {
		t.Fatalf("reading %s: %v", pmxReadme, err)
	}
	var readme []string
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := pmxReadmeRow.FindStringSubmatch(line); m != nil {
			readme = append(readme, m[1])
		}
	}
	slices.Sort(readme)
	if diff := cmp.Diff(listed, readme); diff != "" {
		t.Errorf("pmxGoldens against the rows of %s (-list +readme):\n%s", pmxReadme, diff)
	}
}
