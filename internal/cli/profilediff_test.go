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
	pdfCasesFile = "../../testdata/diff/cli/cases.yaml"
	pdfDir       = "../../testdata/diff/cli"
	pdfReadme    = "../../testdata/diff/cli/README.md"
)

type pdfGolden struct {
	name string
	repo string
	args []string
	code int
}

var pdfGoldens = []pdfGolden{
	{name: "release_train_main_mr", repo: "release_train", args: []string{"main", "mr"}, code: 0},
	{name: "release_train_main_release", repo: "release_train", args: []string{"main", "release"}, code: 0},
}

var pdfGoldenSuffixes = []string{".glyphs.txt", ".letters.txt", ".ndjson"}

type pdfCase struct {
	Name        string            `yaml:"name"`
	Why         string            `yaml:"why"`
	Files       map[string]string `yaml:"files"`
	Args        []string          `yaml:"args"`
	Code        *int              `yaml:"code"`
	Glyphs      [][]string        `yaml:"glyphs"`
	Letters     [][]string        `yaml:"letters"`
	Legend      *string           `yaml:"legend"`
	Summary     string            `yaml:"summary"`
	ProfileDiff *bool             `yaml:"profile_diff"`
	Sections    []pdfSection      `yaml:"sections"`
}

type pdfSection struct {
	Profile  string     `yaml:"profile"`
	Resolve  string     `yaml:"resolve"`
	Errors   []pmxError `yaml:"errors"`
	Resolved *bool      `yaml:"resolved"`
}

func (row pdfCase) columns() []string {
	return row.Args[len(row.Args)-2:]
}

func diffCommand() failOnCommand {
	return failOnCommand{name: "diff", args: func(dir string) []string {
		writeDiffProfiles(dir)

		return append([]string{"diff", "-C", dir, "default", "web"}, listProfile...)
	}}
}

// Without its profiles the command stops at code 3, which the callers report against their own fixture
func writeDiffProfiles(dir string) {
	if err := os.MkdirAll(filepath.Join(dir, ".glci"), 0o777); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, ".glci", "config.yml"), []byte("profiles:\n  web:\n    source: web\n    ref: main\n"), 0o600)
}

func pdfArgs(dir string, args []string, extra ...string) []string {
	out := []string{"diff", "-C", dir, "--no-git"}
	out = append(out, args...)

	return append(out, extra...)
}

func pdfTable(columns []string, rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}

	return pmxTable(columns, rows)
}

func pdfPlain(row pdfCase, rows [][]string, legend string) string {
	var b strings.Builder
	switch {
	case !*row.ProfileDiff:
	case len(rows) == 0:
		b.WriteString("no differences between profiles \"" + row.columns()[0] + "\" and \"" + row.columns()[1] + "\"\n\n")
	default:
		b.WriteString(pdfTable(row.columns(), rows))
		if legend != "" {
			b.WriteString("\n" + legend + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(row.Summary + "\n")

	return b.String()
}

func TestDiffTable(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	keys := specProfileDiffKeys(t)
	for _, row := range loadDiffCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			t.Logf("the expected rows, cells and stream come from the decisions of ADR-0254, not from an oracle: %s", row.Why)
			dir := testfs.TempDir(t)
			writeTree(t, dir, row.Files)
			checkDiffGlyphs(t, row, dir)
			checkDiffLetters(t, row, dir)
			checkDiffStream(t, row, dir, spec, keys)
		})
	}
}

func checkDiffGlyphs(t *testing.T, row pdfCase, dir string) {
	t.Helper()

	got := runCLI(t, pdfArgs(dir, row.Args, "--output", "plain"))
	if got.code != *row.Code {
		t.Errorf("why: %s\nplain: exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", row.Why, got.code, *row.Code, got.stdout, got.stderr)
	}
	if diff := cmp.Diff(pdfPlain(row, row.Glyphs, *row.Legend), got.stdout); diff != "" {
		t.Errorf("why: %s\nplain stdout (-want +got):\n%s", row.Why, diff)
	}
	checkDiffStderr(t, row, got.stderr)

	again := runCLI(t, pdfArgs(dir, row.Args, "--output", "plain"))
	if diff := cmp.Diff(got, again, cmp.AllowUnexported(cliRun{})); diff != "" {
		t.Errorf("why: %s\ntwo runs over the same input differ (-first +second):\n%s", row.Why, diff)
	}
}

func checkDiffStderr(t *testing.T, row pdfCase, stderr string) {
	t.Helper()

	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if stderr == "" {
		lines = nil
	}
	lines = slices.DeleteFunc(lines, func(l string) bool { return strings.HasPrefix(l, "hint: ") })
	want := 0
	for _, s := range row.Sections {
		want += len(s.Errors)
		prefix := `glci: profile "` + s.Profile + `": `
		printed := 0
		for _, l := range lines {
			if strings.HasPrefix(l, prefix) {
				printed++
			}
		}
		if printed != len(s.Errors) {
			t.Errorf("why: %s\n%d stderr lines open with %q, want %d, one per diagnostic of the section (ADR-0254 D3)\nstderr:\n%s",
				row.Why, printed, prefix, len(s.Errors), stderr)
		}
	}
	if len(lines) != want {
		t.Errorf("why: %s\nstderr holds %d lines, want %d: nothing but the diagnostics of the profiles\nstderr:\n%s", row.Why, len(lines), want, stderr)
	}
}

func checkDiffLetters(t *testing.T, row pdfCase, dir string) {
	t.Helper()

	got := runCLI(t, pdfArgs(dir, row.Args, "--output", "plain", "--no-color"))
	if got.code != *row.Code {
		t.Errorf("why: %s\nplain --no-color: exit code = %d, want %d\nstderr:\n%s", row.Why, got.code, *row.Code, got.stderr)
	}
	if diff := cmp.Diff(pdfPlain(row, row.Letters, ""), got.stdout); diff != "" {
		t.Errorf("why: %s\nplain --no-color stdout, no legend (-want +got):\n%s", row.Why, diff)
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

type pdfKeys struct {
	row  []string
	side []string
}

var (
	pdfSpecRow      = regexp.MustCompile("^\\| `profile_diff` \\|")
	pdfSpecRowKeys  = regexp.MustCompile("`\\{([a-z_, ]+)\\}`")
	pdfSpecSideKeys = regexp.MustCompile("`([a-z_]+)`")
)

func specProfileDiffKeys(t *testing.T) pdfKeys {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(streamSpecFile))
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", streamSpecFile)
	}
	if err != nil {
		t.Fatalf("read %s: %v", streamSpecFile, err)
	}
	for line := range strings.Lines(string(src)) {
		if !pdfSpecRow.MatchString(line) {
			continue
		}
		loc := pdfSpecRowKeys.FindStringSubmatchIndex(line)
		if loc == nil {
			t.Fatalf("the row of profile_diff in SPEC §16.1 names no `{...}` of the keys of a row:\n%s", line)
		}
		var keys pdfKeys
		for k := range strings.SplitSeq(line[loc[2]:loc[3]], ",") {
			keys.row = append(keys.row, strings.TrimSpace(k))
		}
		rest, _, _ := strings.Cut(line[loc[1]:], ";")
		for _, m := range pdfSpecSideKeys.FindAllStringSubmatch(rest, -1) {
			keys.side = append(keys.side, m[1])
		}
		if len(keys.side) == 0 {
			t.Fatalf("the row of profile_diff in SPEC §16.1 lists no keys of a side after the keys of a row:\n%s", line)
		}
		slices.Sort(keys.row)
		slices.Sort(keys.side)

		return keys
	}
	t.Fatal("SPEC §16.1 has no row of profile_diff")

	return pdfKeys{}
}

type pdfSide struct {
	Present      bool `json:"present"`
	Created      bool `json:"created"`
	Included     bool `json:"included"`
	AllowFailure bool `json:"allow_failure"`
	RuleDecision *struct {
		Kind string `json:"kind"`
	} `json:"rule_decision"`
}

func jsonKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()

	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not an object: %v: %s", err, raw)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	return keys
}

func checkDiffStream(t *testing.T, row pdfCase, dir string, spec map[string][]string, keys pdfKeys) {
	t.Helper()

	got := runCLI(t, pdfArgs(dir, row.Args, "--output", "json"))
	if got.code != *row.Code {
		t.Errorf("why: %s\njson: exit code = %d, want %d\nstderr:\n%s", row.Why, got.code, *row.Code, got.stderr)
	}
	lines := checkStreamLines(t, got.stdout, spec)
	evs := pmxEvents(t, lines)
	if len(evs) < 2 {
		t.Fatalf("why: %s\nthe stream holds %d events, want run_started, the sections and pipeline_finished", row.Why, len(evs))
	}

	count := map[string]int{}
	for _, ev := range evs {
		count[ev.Event]++
	}
	for _, once := range []string{"run_started", "pipeline_finished"} {
		if count[once] != 1 {
			t.Errorf("why: %s\n%s appears %d times, want once: diff is one run (ADR-0254 D5)", row.Why, once, count[once])
		}
	}
	for _, none := range []string{"checks_planned", "check_result", "checks_finished"} {
		if count[none] != 0 {
			t.Errorf("why: %s\n%s appears %d times, want none: diff has no check groups (SPEC §4.6, ADR-0254 D5)", row.Why, none, count[none])
		}
	}

	first, last := evs[0], evs[len(evs)-1]
	if first.Event != "run_started" || first.Data.Command != "diff" || first.Data.Profile == nil || *first.Data.Profile != "" {
		t.Errorf("why: %s\nfirst event %s names command %q and profile %s, want run_started, diff and an empty profile (ADR-0254 D5)",
			row.Why, first.Event, first.Data.Command, pmxString(first.Data.Profile))
	}
	if last.Event != "pipeline_finished" {
		t.Fatalf("why: %s\nlast event = %s, want pipeline_finished", row.Why, last.Event)
	}
	if last.Data.ExitCode == nil || *last.Data.ExitCode != *row.Code {
		t.Errorf("why: %s\npipeline_finished exit_code = %v, want %d", row.Why, last.Data.ExitCode, *row.Code)
	}
	var finished struct {
		Counters json.RawMessage `json:"counters"`
	}
	if err := json.Unmarshal(lines[len(lines)-1].Data, &finished); err != nil {
		t.Fatalf("pipeline_finished: %v", err)
	}
	if diff := cmp.Diff([]string{"errors", "profiles", "warnings"}, jsonKeys(t, finished.Counters)); diff != "" {
		t.Errorf("why: %s\ncounters of pipeline_finished (-want +got):\n%s\nADR-0254 D5: errors, warnings, profiles, no checks_failed", row.Why, diff)
	}

	body := evs[1 : len(evs)-1]
	diffAt := -1
	if n := len(body); n > 0 && body[n-1].Event == "profile_diff" {
		diffAt = len(evs) - 2
		body = body[:n-1]
	}
	switch {
	case *row.ProfileDiff && diffAt < 0:
		t.Errorf("why: %s\nno profile_diff right before pipeline_finished; both profiles resolved (ADR-0254 D5)\n%s", row.Why, got.stdout)
	case !*row.ProfileDiff && count["profile_diff"] != 0:
		t.Errorf("why: %s\nprofile_diff appears %d times, want none: a profile failed to resolve (ADR-0254 D4, D5)", row.Why, count["profile_diff"])
	case *row.ProfileDiff && count["profile_diff"] != 1:
		t.Errorf("why: %s\nprofile_diff appears %d times, want exactly one (ADR-0254 D5)", row.Why, count["profile_diff"])
	}

	checkDiffSections(t, row, body)
	if diffAt >= 0 {
		checkProfileDiffEvent(t, row, evs[diffAt], lines[diffAt].Data, keys)
	}
}

func checkDiffSections(t *testing.T, row pdfCase, body []pmxEvent) {
	t.Helper()

	var columns []pmxColumn
	var sections [][]pmxEvent
	for i, ev := range body {
		if ev.Event == "profile_started" {
			columns = append(columns, pmxColumn{Profile: pmxString(ev.Data.Profile), Resolve: ev.Data.Resolve})
			sections = append(sections, nil)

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
		where := "why: " + row.Why + "\nsection " + s.Profile
		var shape []string
		var errs []pmxEvent
		for _, ev := range sections[i] {
			if p := pmxString(ev.Data.Profile); p != s.Profile {
				t.Errorf("%s: %s carries profile %s, want %s (ADR-0254 D5)", where, ev.Event, p, s.Profile)
			}
			if n := len(shape); n == 0 || shape[n-1] != ev.Event || ev.Event != "error" {
				shape = append(shape, ev.Event)
			}
			if ev.Event == "error" {
				errs = append(errs, ev)
			}
		}
		wantShape := []string{}
		if len(s.Errors) > 0 {
			wantShape = append(wantShape, "error")
		}
		if *s.Resolved {
			wantShape = append(wantShape, "pipeline_resolved")
		}
		if diff := cmp.Diff(wantShape, shape); diff != "" {
			t.Errorf("%s: the kinds of events in order (-want +got):\n%s", where, diff)
		}
		checkMatrixErrors(t, pmxCase{Files: row.Files}, pmxSection{Errors: s.Errors}, errs, where)
	}
}

func checkProfileDiffEvent(t *testing.T, row pdfCase, ev pmxEvent, data json.RawMessage, keys pdfKeys) {
	t.Helper()

	if ev.Data.Profile != nil {
		t.Errorf("why: %s\nprofile_diff carries profile %q; it belongs to no section", row.Why, *ev.Data.Profile)
	}
	var d struct {
		A    string            `json:"a"`
		B    string            `json:"b"`
		Rows []json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatalf("profile_diff: %v: %s", err, data)
	}
	if d.A != row.columns()[0] || d.B != row.columns()[1] {
		t.Errorf("why: %s\nprofile_diff names a %q, b %q, want %q, %q", row.Why, d.A, d.B, row.columns()[0], row.columns()[1])
	}
	if !strings.Contains(string(data), `"rows":[`) {
		t.Errorf("why: %s\nrows of profile_diff is not an array, [] when empty (ADR-0254 D5): %s", row.Why, data)
	}

	var names []string
	for i, raw := range d.Rows {
		if diff := cmp.Diff(keys.row, jsonKeys(t, raw)); diff != "" {
			t.Errorf("why: %s\nkeys of row %d (-SPEC §16.1 +stream):\n%s", row.Why, i+1, diff)
		}
		var r struct {
			Name string          `json:"name"`
			A    json.RawMessage `json:"a"`
			B    json.RawMessage `json:"b"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("row %d: %v: %s", i+1, err, raw)
		}
		names = append(names, r.Name)
		for side, rawSide := range map[int]json.RawMessage{1: r.A, 2: r.B} {
			var s pdfSide
			if err := json.Unmarshal(rawSide, &s); err != nil {
				t.Fatalf("row %s, side %d: %v: %s", r.Name, side, err, rawSide)
			}
			wantKeys := keys.side
			if !s.Present {
				wantKeys = slices.DeleteFunc(slices.Clone(keys.side), func(k string) bool { return k == "rule_decision" })
			}
			if diff := cmp.Diff(wantKeys, jsonKeys(t, rawSide)); diff != "" {
				t.Errorf("why: %s\nrow %s, side %d, present %t: keys (-want +got):\n%s\nADR-0254 D5: rule_decision is omitted on the absent side alone", row.Why, r.Name, side, s.Present, diff)
			}
			if !s.Present && (s.Included || s.AllowFailure || !strings.Contains(string(rawSide), `"when":""`)) {
				t.Errorf("why: %s\nrow %s, side %d is absent and not zero beyond created: %s (ADR-0254 D5)", row.Why, r.Name, side, rawSide)
			}
			if i < len(row.Glyphs) {
				cell := row.Glyphs[i][side]
				noPipeline := strings.HasSuffix(cell, " workflow") || strings.HasSuffix(cell, " pipe.empty")
				if s.Created == noPipeline {
					t.Errorf("why: %s\nrow %s, side %d: created %t, the plain cell reads %q (ADR-0254 D3, D5)", row.Why, r.Name, side, s.Created, cell)
				}
				if dot := cell == "·"; dot != (!s.Present && s.Created) {
					t.Errorf("why: %s\nrow %s, side %d: present %t, created %t, the plain cell reads %q; the dot is an absent instance of a created pipeline", row.Why, r.Name, side, s.Present, s.Created, cell)
				}
			}
		}
	}
	var want []string
	for _, g := range row.Glyphs {
		want = append(want, g[0])
	}
	if diff := cmp.Diff(want, names); diff != "" {
		t.Errorf("why: %s\nnames of the rows of profile_diff against the table (-table +stream):\n%s", row.Why, diff)
	}
}

func loadDiffCases(t *testing.T) []pdfCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(pdfCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []pdfCase
	dec, err := yamlutil.Decode(pdfCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", pdfCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", pdfCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", pdfCasesFile)
	}

	seen := map[string]bool{}
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "" || len(row.Files) == 0 || row.Summary == "":
			t.Fatalf("row %d lacks a name, a why, files or a summary", i+1)
		case len(row.Args) < 2 || row.Code == nil || row.Glyphs == nil || row.Letters == nil || row.Legend == nil || row.ProfileDiff == nil || row.Sections == nil:
			t.Fatalf("row %s leaves out one of args, code, glyphs, letters, legend, profile_diff, sections; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
		checkDiffCaseShape(t, row)
	}

	return rows
}

func checkDiffCaseShape(t *testing.T, row pdfCase) {
	t.Helper()

	if len(row.Glyphs) != len(row.Letters) {
		t.Fatalf("row %s: %d rows of glyphs, %d of letters", row.Name, len(row.Glyphs), len(row.Letters))
	}
	for i := range row.Glyphs {
		if len(row.Glyphs[i]) != 3 || len(row.Letters[i]) != 3 || row.Glyphs[i][0] != row.Letters[i][0] {
			t.Fatalf("row %s: table row %d is not one job and the cells of A and B in both styles", row.Name, i+1)
		}
	}
	if (len(row.Glyphs) == 0) != (*row.Legend == "") {
		t.Fatalf("row %s: a table has a legend and no table has none", row.Name)
	}
	if !*row.ProfileDiff && len(row.Glyphs) != 0 {
		t.Fatalf("row %s: no profile_diff and a table", row.Name)
	}
	profiles := make([]string, 0, len(row.Sections))
	for _, s := range row.Sections {
		profiles = append(profiles, s.Profile)
		switch {
		case s.Resolve != "run" && s.Resolve != "fork":
			t.Fatalf("row %s: section %s resolves %q, want run or fork", row.Name, s.Profile, s.Resolve)
		case s.Errors == nil || s.Resolved == nil:
			t.Fatalf("row %s: section %s leaves out errors or resolved", row.Name, s.Profile)
		}
		for _, e := range s.Errors {
			if e.At != "" && row.Files[e.File] == "" {
				t.Fatalf("row %s: section %s points into %q, which is no file of the row", row.Name, s.Profile, e.File)
			}
		}
	}
	if diff := cmp.Diff(row.columns(), profiles); diff != "" {
		t.Fatalf("row %s: the last two args against the profiles of the sections (-args +sections):\n%s", row.Name, diff)
	}
}

func TestDiffRefusesItsUsageErrors(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\n",
		".glci/config.yml": "profiles:\n  zeta:\n    source: web\n    ref: main\n  alpha:\n    source: api\n    ref: main\n",
		"baseline.json":    "{}",
	}
	const (
		baseline  = "glci: --baseline and profile arguments are mutually exclusive\n"
		emptyPath = "glci: --baseline needs a path\n"
		junit     = "glci: flag --junit is not implemented in this release\n"
		exclusive = "glci: --profile and profile arguments are mutually exclusive\n"
		count     = "glci: diff needs two profiles: glci diff A B\n"
		same      = "glci: diff needs two different profiles\n"
	)
	tests := []struct {
		name   string
		why    string
		args   []string
		stderr string
		exact  bool
	}{
		{name: "--baseline with two profiles", why: "ADR-0255 D1 (1): the two forms do not mix", args: []string{"--baseline", "HEAD", "alpha", "zeta"}, stderr: baseline, exact: true},
		{name: "--baseline with one profile", why: "ADR-0255 D1 (1): any positional argument, not only two", args: []string{"--baseline", baselineFile, "alpha"}, stderr: baseline, exact: true},
		{name: "--baseline before every other error", why: "ADR-0255 D1: (1) outranks the errors of the two-profile form", args: []string{"--baseline", "HEAD", "--profile", "zeta", "alpha", "alpha"}, stderr: baseline, exact: true},
		{name: "an empty --baseline", why: "ADR-0255 D1 (2): the message of the other baseline flags", args: []string{"--baseline", ""}, stderr: emptyPath, exact: true},
		{name: "an empty --baseline with two profiles", why: "ADR-0255 D1: (1) outranks (2)", args: []string{"--baseline", "", "alpha", "zeta"}, stderr: baseline, exact: true},
		{name: "--baseline with --junit", why: "ADR-0255 D1 (3): as diff A B; the file is a broken baseline, so a refusal that came after the read would end with 2", args: []string{"--baseline", baselineFile, "--junit", "zzz-report.xml"}, stderr: junit, exact: true},
		{name: "--baseline with --junit and two profiles", why: "ADR-0255 D1: (1) outranks (3)", args: []string{"--baseline", baselineFile, "--junit", "zzz-report.xml", "alpha", "zeta"}, stderr: baseline, exact: true},
		{name: "--profile beside two profiles", why: "ADR-0254 D1 (2)", args: []string{"--profile", "zeta", "alpha", "zeta"}, stderr: exclusive, exact: true},
		{name: "--profile alone", why: "ADR-0254 D1: (2) outranks the count (3)", args: []string{"--profile", "zeta"}, stderr: exclusive, exact: true},
		{name: "--profile given its default value", why: "ADR-0254 D1 (2): a flag given with its default value is still given", args: []string{"--profile", "default", "alpha", "zeta"}, stderr: exclusive, exact: true},
		{name: "no profile", why: "ADR-0254 D1 (3)", args: []string{}, stderr: count, exact: true},
		{name: "one profile", why: "ADR-0254 D1 (3)", args: []string{"alpha"}, stderr: count, exact: true},
		{name: "three profiles", why: "ADR-0254 D1 (3)", args: []string{"alpha", "zeta", "default"}, stderr: count, exact: true},
		{name: "three equal profiles", why: "ADR-0254 D1: the count (3) outranks the sameness (4)", args: []string{"alpha", "alpha", "alpha"}, stderr: count, exact: true},
		{name: "the same profile twice", why: "ADR-0254 D1 (4)", args: []string{"alpha", "alpha"}, stderr: same, exact: true},
		{name: "default twice", why: "ADR-0254 D1 (4): the implicit profile too", args: []string{"default", "default"}, stderr: same, exact: true},
		{name: "an undefined profile twice", why: "ADR-0254 D1: the sameness (4) outranks the undefined name (5)", args: []string{"ghost", "ghost"}, stderr: same, exact: true},
		{name: "an undefined second profile", why: "ADR-0254 D1 (5): the error of ADR-0250 D1, before any resolve", args: []string{"alpha", "ghost"}, stderr: "glci: profile \"ghost\" is not defined in .glci/config.yml\n"},
		{name: "an undefined first profile", why: "ADR-0254 D1 (5)", args: []string{"ghost", "alpha"}, stderr: "glci: profile \"ghost\" is not defined in .glci/config.yml\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, files)
			got := runCLI(t, pdfArgs(dir, append([]string{"--source", "push", "--ref", "main"}, tc.args...)))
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
			if strings.Contains(got.stdout, "JOB") || strings.Contains(got.stdout, "no differences") || strings.Contains(got.stdout, "build") {
				t.Errorf("why: %s\nstdout draws a table, the line without differences or a job, want none: code 3 comes before any resolve\n%s", tc.why, got.stdout)
			}
		})
	}
}

func pdfGoldenRepo(t *testing.T, repo string) string {
	t.Helper()

	files := map[string]string{}
	for _, rel := range pmxGoldenFiles {
		src, err := os.ReadFile(filepath.Join(filepath.FromSlash(pmxDir), repo, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading the fixture: %v", err)
		}
		files[rel] = string(src)
	}
	dir := testfs.TempDir(t)
	writeTree(t, dir, files)

	return dir
}

func TestDiffMatchesTheGolden(t *testing.T) {
	t.Parallel()

	for _, g := range pdfGoldens {
		for _, suffix := range pdfGoldenSuffixes {
			t.Run(g.name+suffix, func(t *testing.T) {
				t.Parallel()

				dir := pdfGoldenRepo(t, g.repo)
				run := func() string {
					var got cliRun
					switch suffix {
					case ".glyphs.txt":
						got = runCLI(t, pdfArgs(dir, g.args, "--output", "plain"))
					case ".letters.txt":
						got = runCLI(t, pdfArgs(dir, g.args, "--output", "plain", "--no-color"))
					default:
						got = runCLI(t, pdfArgs(dir, g.args, "--output", "json"))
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

				golden := filepath.Join(filepath.FromSlash(pdfDir), g.name+suffix)
				if *update {
					if err := os.WriteFile(golden, []byte(first), 0o644); err != nil {
						t.Fatalf("writing the golden: %v", err)
					}

					return
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestDiffMatchesTheGolden -update`", err)
				}
				if diff := cmp.Diff(string(want), first); diff != "" {
					t.Errorf("%s (-golden +got):\n%s\nthe golden pins glci's own form of the differences between two profiles (SPEC §7.4, ADR-0254); GitLab has none", g.name+suffix, diff)
				}
			})
		}
	}
}

// Not parallel: under -update the golden test rewrites the directory this one reads
func TestEveryDiffGoldenIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	listed := make([]string, 0, len(pdfGoldens))
	for _, g := range pdfGoldens {
		listed = append(listed, g.name)
		if info, err := os.Stat(filepath.Join(filepath.FromSlash(pmxDir), g.repo)); err != nil || !info.IsDir() {
			t.Errorf("golden %s runs over %s, which is no fixture directory of %s: %v", g.name, g.repo, pmxDir, err)
		}
	}
	slices.Sort(listed)

	entries, err := os.ReadDir(filepath.FromSlash(pdfDir))
	if err != nil {
		t.Fatalf("reading %s: %v", pdfDir, err)
	}
	goldens := map[string][]string{}
	for _, e := range entries {
		name := e.Name()
		if name == "cases.yaml" || name == "README.md" {
			continue
		}
		base, suffix, ok := strings.Cut(name, ".")
		if e.IsDir() || !ok || !slices.Contains(pdfGoldenSuffixes, "."+suffix) {
			t.Errorf("%s holds %s, which is neither the table, the README nor a golden", pdfDir, name)

			continue
		}
		goldens[base] = append(goldens[base], "."+suffix)
	}
	var bases []string
	for base, suffixes := range goldens {
		bases = append(bases, base)
		slices.Sort(suffixes)
		if diff := cmp.Diff(slices.Sorted(slices.Values(pdfGoldenSuffixes)), suffixes); diff != "" {
			t.Errorf("goldens of %s (-want +disk):\n%s", base, diff)
		}
	}
	slices.Sort(bases)
	if diff := cmp.Diff(listed, bases); diff != "" {
		t.Errorf("pdfGoldens against the goldens of %s (-list +disk):\n%s", pdfDir, diff)
	}

	src, err := os.ReadFile(filepath.FromSlash(pdfReadme))
	if err != nil {
		t.Fatalf("reading %s: %v", pdfReadme, err)
	}
	var readme []string
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := pmxReadmeRow.FindStringSubmatch(line); m != nil {
			readme = append(readme, m[1])
		}
	}
	slices.Sort(readme)
	if diff := cmp.Diff(listed, readme); diff != "" {
		t.Errorf("pdfGoldens against the rows of %s (-list +readme):\n%s", pdfReadme, diff)
	}
}
