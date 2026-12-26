package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	suggestCasesFile  = "../../testdata/suggest/cli.yaml"
	suggestCasesDir   = "../../testdata/suggest"
	suggestDocument   = "suggested.yml"
	suggestStreamFile = "stream.ndjson"
)

type suggestCase struct {
	Name       string          `yaml:"name"`
	Why        string          `yaml:"why"`
	Code       *int64          `yaml:"code"`
	Profiles   *int64          `yaml:"profiles"`
	Covered    *int64          `yaml:"covered"`
	Total      *int64          `yaml:"total"`
	Uncovered  []string        `yaml:"uncovered"`
	Summary    string          `yaml:"summary"`
	ErrorsAt   []suggestDiagAt `yaml:"errors_at"`
	WarningsAt []suggestDiagAt `yaml:"warnings_at"`
	Guessed    []string        `yaml:"guessed"`
}

type suggestDiagAt struct {
	Code string `yaml:"code"`
	File string `yaml:"file"`
	At   string `yaml:"at"`
}

func loadSuggestCases(t *testing.T) []suggestCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(suggestCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []suggestCase
	dec, err := yamlutil.Decode(suggestCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", suggestCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", suggestCasesFile, u.Msg)
	}
	for _, d := range dec.Dupes {
		t.Errorf("%s: %s", suggestCasesFile, d.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", suggestCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "" || row.Summary == "":
			t.Fatalf("row %d lacks a name, a why or a summary", i+1)
		case row.Code == nil || row.Profiles == nil || row.Covered == nil || row.Total == nil ||
			row.Uncovered == nil || row.ErrorsAt == nil || row.WarningsAt == nil:
			t.Fatalf("row %s leaves out one of code, profiles, covered, total, uncovered, errors_at, warnings_at; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; the fixture directory is addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func suggestCaseRepo(t *testing.T, name string) (dir string, files map[string][]byte) {
	t.Helper()

	from := filepath.Join(filepath.FromSlash(suggestCasesDir), name)
	written := map[string]string{}
	files = map[string][]byte{}
	for _, rel := range profilesFixtureFiles {
		src, err := os.ReadFile(filepath.Join(from, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, fs.ErrNotExist) && rel != ".gitlab-ci.yml":
			continue
		case err != nil:
			t.Fatalf("reading the fixture %s: %v", name, err)
		}
		written[rel] = string(src)
		files[rel] = src
	}
	dir = testfs.TempDir(t)
	writeTree(t, dir, written)

	return dir, files
}

func suggestArgs(dir string, extra ...string) []string {
	return append([]string{"profiles", "suggest", "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion}, extra...)
}

func documentLines(t *testing.T, doc string) []string {
	t.Helper()

	parsed, diags := yamlutil.Parse(suggestDocument, []byte(doc))
	if !diags.IsEmpty() {
		t.Fatalf("the document does not parse: %v\n%s", diags.Error(), doc)
	}
	var lines []string
	var walk func(path string, n yamlutil.Node)
	walk = func(path string, n yamlutil.Node) {
		if entries, ok := yamlutil.Mapping(suggestDocument, n); ok {
			if len(entries) == 0 {
				lines = append(lines, path+" = {}")
			}
			for _, e := range entries {
				walk(path+"."+e.Key, e.Value)
			}

			return
		}
		if items, ok := yamlutil.Sequence(n); ok {
			if len(items) == 0 {
				lines = append(lines, path+" = []")
			}
			for i, item := range items {
				walk(fmt.Sprintf("%s[%d]", path, i), item)
			}

			return
		}
		v, ok := yamlutil.Value(n)
		if !ok {
			t.Fatalf("%s holds no scalar value", path)
		}
		lines = append(lines, fmt.Sprintf("%s = %T %v", path, v, v))
	}
	walk("", parsed.Body)

	return lines
}

func TestProfilesSuggestMatchesTheTable(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	allowed := commandCodes(t, "profiles suggest")
	for _, row := range loadSuggestCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if !slices.Contains(allowed, int(*row.Code)) {
				t.Fatalf("the row expects code %d, which SPEC §4.6 does not allow profiles suggest (%v)", *row.Code, allowed)
			}
			dir, files := suggestCaseRepo(t, row.Name)

			plain := runCLI(t, suggestArgs(dir, "--output", "plain"))
			checkSuggestPlain(t, row, plain)
			checkSuggestDocument(t, row, plain.stdout)

			tui := runCLI(t, suggestArgs(dir, "--output", "tui"))
			if diff := cmp.Diff(plain, tui, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("--output tui against plain (-plain +tui):\n%s\nwhy: ADR-0226, a command without a screen prints plain", diff)
			}

			checkSuggestStream(t, row, dir, files, plain.stdout, spec)
		})
	}
}

func checkSuggestPlain(t *testing.T, row suggestCase, got cliRun) {
	t.Helper()

	if int64(got.code) != *row.Code {
		t.Errorf("plain: exit code = %d, want %d\nstderr: %s\nthe row is for: %s", got.code, *row.Code, got.stderr, row.Why)
	}

	diags := slices.Concat(row.ErrorsAt, row.WarningsAt)
	lines := strings.Split(strings.TrimSuffix(got.stderr, "\n"), "\n")
	for _, guess := range row.Guessed {
		i := slices.Index(lines, "glci: "+guess)
		if i < 0 || i+1 >= len(lines) || lines[i+1] != "hint: set default_branch in .glci/local.yml" {
			t.Fatalf("plain: stderr lacks %q with its hint\n%s", guess, got.stderr)
		}
		lines = slices.Delete(lines, i, i+2)
	}
	if want := len(diags) + len(row.Uncovered) + 1; len(lines) != want {
		t.Fatalf("plain: stderr holds %d lines, want %d: one per diagnostic, one per uncovered goal, the summary\n%s\nthe row is for: %s", len(lines), want, got.stderr, row.Why)
	}
	for i, d := range diags {
		if !strings.HasPrefix(lines[i], "glci: "+d.File+":") {
			t.Errorf("plain: stderr line %d %q does not open with glci: %s:", i+1, lines[i], d.File)
		}
		if d.Code != "" && !strings.Contains(lines[i], ": "+d.Code+": ") {
			t.Errorf("plain: stderr line %d %q does not name %s", i+1, lines[i], d.Code)
		}
	}
	var uncovered []string
	for _, l := range lines[len(diags) : len(lines)-1] {
		text, ok := strings.CutPrefix(l, "glci: uncovered: ")
		if !ok {
			t.Errorf("plain: stderr line %q is not glci: uncovered: …", l)
		}
		uncovered = append(uncovered, text)
	}
	if diff := cmp.Diff(row.Uncovered, uncovered, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("plain: uncovered goals (-row +stderr):\n%s\nthe row is for: %s", diff, row.Why)
	}
	if last := lines[len(lines)-1]; last != row.Summary {
		t.Errorf("plain: the last stderr line = %q, want %q\nthe row is for: %s", last, row.Summary, row.Why)
	}
}

func checkSuggestDocument(t *testing.T, row suggestCase, stdout string) {
	t.Helper()

	golden := filepath.Join(filepath.FromSlash(suggestCasesDir), row.Name, suggestDocument)
	if *row.Code != 0 {
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing: a failing run suggests no profile, not even a partial document\nthe row is for: %s", stdout, row.Why)
		}
		if _, err := os.Stat(golden); err == nil {
			t.Errorf("%s exists; a failing row prints no document", golden)
		}

		return
	}
	if *update {
		if err := os.WriteFile(golden, []byte(stdout), 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}

		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("reading %s: %v; it is written by `go test ./internal/cli -run TestProfilesSuggestMatchesTheTable -update`", golden, err)
	}
	if diff := cmp.Diff(documentLines(t, string(want)), documentLines(t, stdout)); diff != "" {
		t.Errorf("%s (-golden +stdout):\n%s\nthe row is for: %s", golden, diff, row.Why)
	}
	if !strings.HasPrefix(stdout, "profiles:\n") {
		t.Errorf("stdout does not open with profiles:, so it is not pasted into .glci/config.yml as is:\n%s", stdout)
	}
	names := 0
	for _, l := range documentLines(t, stdout) {
		if strings.HasSuffix(strings.SplitN(l, " = ", 2)[0], ".description") {
			names++
		}
	}
	if int64(names) != *row.Profiles {
		t.Errorf("the document holds %d profiles, the row says %d", names, *row.Profiles)
	}
}

func checkSuggestStream(t *testing.T, row suggestCase, dir string, files map[string][]byte, plainStdout string, spec map[string][]string) {
	t.Helper()

	args := suggestArgs(dir, "--output", "json")
	first := runCLI(t, args)
	second := runCLI(t, args)
	if int64(first.code) != *row.Code {
		t.Errorf("json: exit code = %d, want %d\nstderr: %s\nthe row is for: %s", first.code, *row.Code, first.stderr, row.Why)
	}
	if first.stdout != plainStdout {
		t.Errorf("json: stdout differs from plain; the document takes stdout under any --output (ADR-0124)\njson:\n%s\nplain:\n%s", first.stdout, plainStdout)
	}
	stream := normaliseGoldenStream(t, first.stderr, dir)
	if diff := cmp.Diff(stream, normaliseGoldenStream(t, second.stderr, dir)); diff != "" {
		t.Errorf("two runs of the same input differ (-first +second):\n%s", diff)
	}

	golden := filepath.Join(filepath.FromSlash(suggestCasesDir), row.Name, suggestStreamFile)
	if *update {
		if err := os.WriteFile(golden, []byte(stream), 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}
	} else {
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("reading %s: %v; it is written by `go test ./internal/cli -run TestProfilesSuggestMatchesTheTable -update`", golden, err)
		}
		if diff := cmp.Diff(string(want), stream); diff != "" {
			t.Errorf("%s (-golden +stderr):\n%s\nthe row is for: %s", golden, diff, row.Why)
		}
	}

	var kinds strings.Builder
	var finished []string
	var errorLines []streamLine
	suggested, uncovered := 0, 0
	for _, l := range checkStreamLines(t, stream, spec) {
		switch l.Event {
		case "run_started":
			kinds.WriteString("S")
		case "error":
			kinds.WriteString("E")
			errorLines = append(errorLines, l)
		case "profile_suggested":
			kinds.WriteString("P")
			suggested++
		case "branch_uncovered":
			kinds.WriteString("U")
			uncovered++
		case "pipeline_finished":
			kinds.WriteString("F")
			finished = append(finished, string(l.Data))
		default:
			t.Errorf("json: profiles suggest emitted %s; its stream is run_started, error, profile_suggested, branch_uncovered, pipeline_finished (SPEC §16.1)", l.Event)
		}
	}
	order := `^SE*P+U*F$`
	if *row.Code != 0 {
		order = `^SE+F$`
	}
	if !regexp.MustCompile(order).MatchString(kinds.String()) {
		t.Errorf("json: the order of events %s does not match %s (S run_started, E error, P profile_suggested, U branch_uncovered, F pipeline_finished)", kinds.String(), order)
	}
	if int64(suggested) != *row.Profiles || uncovered != len(row.Uncovered) {
		t.Errorf("json: %d profile_suggested and %d branch_uncovered, the row says %d and %d", suggested, uncovered, *row.Profiles, len(row.Uncovered))
	}

	status := "success"
	if *row.Code != 0 {
		status = "failed"
	}
	wantFinished := []string{fmt.Sprintf(`{"status":%q,"exit_code":%d,"duration_ms":0,"counters":{"branches_covered":%d,"branches_total":%d,"errors":%d,"profiles":%d,"warnings":%d}}`,
		status, *row.Code, *row.Covered, *row.Total, len(row.ErrorsAt), *row.Profiles, len(row.WarningsAt)+len(row.Guessed))}
	if diff := cmp.Diff(wantFinished, finished); diff != "" {
		t.Errorf("json: pipeline_finished (-want +got):\n%s", diff)
	}

	checkSuggestErrors(t, row, files, errorLines)
}

func checkSuggestErrors(t *testing.T, row suggestCase, files map[string][]byte, lines []streamLine) {
	t.Helper()

	expected := slices.Concat(row.ErrorsAt, row.WarningsAt)
	for _, want := range expected {
		if n := strings.Count(string(files[want.File]), want.At); n != 1 {
			t.Fatalf("%s holds %q %d times, want once; the position would not tell the diagnostics apart", want.File, want.At, n)
		}
	}
	var got []suggestDiagAt
	var guessed []string
	for _, l := range lines {
		var d struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Pos     *struct {
				File string `json:"file"`
				Line int    `json:"line"`
				Col  int    `json:"col"`
			} `json:"pos"`
		}
		if err := json.Unmarshal(l.Data, &d); err != nil {
			t.Fatalf("error event: %v: %s", err, l.Data)
		}
		if d.Pos == nil && slices.Contains(row.Guessed, d.Message) {
			guessed = append(guessed, d.Message)

			continue
		}
		if d.Pos == nil {
			t.Errorf("error event carries no pos: %s", l.Data)

			continue
		}
		text := textAt(files[d.Pos.File], d.Pos.Line, d.Pos.Col)
		at := text
		for _, want := range expected {
			if want.File == d.Pos.File && strings.HasPrefix(text, want.At) {
				at = want.At
			}
		}
		got = append(got, suggestDiagAt{Code: d.Code, File: d.Pos.File, At: at})
	}

	if diff := cmp.Diff(row.Guessed, guessed, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("json: warnings of guessed values (-row +stream):\n%s", diff)
	}

	byText := func(a, b suggestDiagAt) int {
		return strings.Compare(a.File+"\x00"+a.At+"\x00"+a.Code, b.File+"\x00"+b.At+"\x00"+b.Code)
	}
	slices.SortFunc(got, byText)
	want := slices.Clone(expected)
	slices.SortFunc(want, byText)
	if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("json: what the error events say and point at (-row +stream):\n%s\nthe row is for: %s", diff, row.Why)
	}
}

func TestProfilesSuggestRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		args   []string
		code   int
		stderr string
		why    string
	}{
		{
			name:   "--profile",
			args:   []string{"--profile", "default"},
			code:   3,
			stderr: "glci: flag --profile does not apply to command \"profiles suggest\": it generates the profiles from the rules\n",
			why:    "ADR-0259 D1: the base is the default profile, a chosen one is refused",
		},
		{
			name:   "-p",
			args:   []string{"-p", "default"},
			code:   3,
			stderr: "glci: flag --profile does not apply to command \"profiles suggest\": it generates the profiles from the rules\n",
			why:    "ADR-0259 D1: the shorthand is the same flag, named by its long form",
		},
		{
			name:   "--source",
			args:   []string{"--source", "push"},
			code:   3,
			stderr: "glci: flag --source does not apply to command \"profiles suggest\": it generates the profiles from the rules\n",
			why:    "ADR-0259 D1: source is a dimension the command varies",
		},
		{
			name:   "--ref",
			args:   []string{"--ref", "main"},
			code:   3,
			stderr: "glci: flag --ref does not apply to command \"profiles suggest\": it generates the profiles from the rules\n",
			why:    "ADR-0259 D1: ref is a dimension the command varies",
		},
		{
			name:   "--base-ref",
			args:   []string{"--base-ref", "main"},
			code:   3,
			stderr: "glci: flag --base-ref does not apply to command \"profiles suggest\": it generates the profiles from the rules\n",
			why:    "ADR-0259 D1: a base of rules:changes belongs to a run profile",
		},
		{
			name:   "--changed",
			args:   []string{"--changed", "a.txt"},
			code:   3,
			stderr: "glci: flag --changed does not apply to command \"profiles suggest\": it generates the profiles from the rules\n",
			why:    "ADR-0259 D1: changed paths belong to a run profile",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, _ := suggestCaseRepo(t, "declared-default")
			got := runCLI(t, suggestArgs(dir, slices.Concat([]string{"--output", "plain"}, tt.args)...))
			want := cliRun{code: tt.code, stderr: tt.stderr}
			if diff := cmp.Diff(want, got, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("(-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}

	t.Run("control: --var", func(t *testing.T) {
		t.Parallel()

		dir, _ := suggestCaseRepo(t, "declared-default")
		got := runCLI(t, suggestArgs(dir, "--output", "plain", "--var", "ZZZ_UNUSED=1"))
		if got.code != 0 || !strings.HasPrefix(got.stdout, "profiles:\n") {
			t.Errorf("code %d, stdout %q; a variable of the run is no profile flag, the command suggests\nstderr: %s", got.code, got.stdout, got.stderr)
		}
	})
}

type pastedSuggestion struct {
	Name   string   `json:"name"`
	Source string   `json:"source"`
	Ref    string   `json:"ref"`
	Unset  []string `json:"unset"`
	Covers []struct {
		Job      string `json:"job"`
		Workflow bool   `json:"workflow"`
		Rule     int    `json:"rule"`
	} `json:"covers"`
}

type pastedDecision struct {
	Kind    string `json:"kind"`
	Matched bool   `json:"matched"`
	Index   int    `json:"index"`
}

func streamEvents(t *testing.T, stream, event string) []json.RawMessage {
	t.Helper()

	var out []json.RawMessage
	for line := range strings.SplitSeq(strings.TrimSuffix(stream, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if env.Event == event {
			out = append(out, env.Data)
		}
	}

	return out
}

func TestSuggestedProfilesPasteIntoTheConfig(t *testing.T) {
	t.Parallel()

	for _, fixture := range []string{"rules", "declared-default"} {
		t.Run(fixture, func(t *testing.T) {
			t.Parallel()

			dir, files := suggestCaseRepo(t, fixture)
			run := runCLI(t, suggestArgs(dir, "--output", "json"))
			if run.code != 0 {
				t.Fatalf("suggest: code %d\n%s", run.code, run.stderr)
			}
			var suggested []pastedSuggestion
			for _, data := range streamEvents(t, run.stderr, "profile_suggested") {
				var s pastedSuggestion
				if err := json.Unmarshal(data, &s); err != nil {
					t.Fatalf("profile_suggested: %v: %s", err, data)
				}
				suggested = append(suggested, s)
			}
			if len(suggested) < 2 {
				t.Fatalf("%d profiles suggested; the fixture is meant to give more than the base", len(suggested))
			}

			pasted := testfs.TempDir(t)
			writeTree(t, pasted, map[string]string{".gitlab-ci.yml": string(files[".gitlab-ci.yml"]), ".glci/config.yml": run.stdout})

			listed := runCLI(t, []string{"profiles", "list", "-C", pasted, "--no-git", "--output", "json"})
			if listed.code != 0 {
				t.Fatalf("profiles list on the pasted document: code %d\n%s", listed.code, listed.stdout)
			}
			want := []string{`{"name":"default","source":"","ref":"","unset":0}`}
			for _, s := range suggested {
				want = append(want, fmt.Sprintf(`{"name":%q,"source":%q,"ref":%q,"unset":%d}`, s.Name, s.Source, s.Ref, len(s.Unset)))
			}
			var got []string
			for _, data := range streamEvents(t, listed.stdout, "profile_listed") {
				got = append(got, string(data))
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("profiles list on the pasted document (-suggested +listed):\n%s", diff)
			}

			for _, s := range suggested {
				checkPastedCoverage(t, pasted, s)
			}
		})
	}
}

func checkPastedCoverage(t *testing.T, dir string, s pastedSuggestion) {
	t.Helper()

	got := runCLI(t, []string{"list", "-C", dir, "--no-git", "--profile", s.Name, "--output", "json"})
	if got.code != 0 {
		t.Errorf("list --profile %s: code %d\n%s", s.Name, got.code, got.stdout)

		return
	}
	resolved := streamEvents(t, got.stdout, "pipeline_resolved")
	if len(resolved) != 1 {
		t.Fatalf("list --profile %s: %d pipeline_resolved, want 1", s.Name, len(resolved))
	}
	var p struct {
		Created bool `json:"created"`
		Jobs    []struct {
			Name     string         `json:"name"`
			Decision pastedDecision `json:"rule_decision"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(resolved[0], &p); err != nil {
		t.Fatalf("pipeline_resolved: %v", err)
	}

	for _, c := range s.Covers {
		if c.Workflow {
			if p.Created != (c.Rule > 0) {
				t.Errorf("%s covers workflow rule %d, but the pasted profile resolves with created %t", s.Name, c.Rule, p.Created)
			}

			continue
		}
		if !p.Created {
			t.Errorf("%s covers a goal of job %q, but the pasted profile creates no pipeline", s.Name, c.Job)

			continue
		}
		want := pastedDecision{Kind: "rules", Matched: c.Rule > 0, Index: c.Rule - 1}
		if c.Rule == 0 {
			want.Index = -1
		}
		instances := 0
		for _, j := range p.Jobs {
			if j.Name != c.Job && !strings.HasPrefix(j.Name, c.Job+": [") {
				continue
			}
			instances++
			if j.Decision != want {
				t.Errorf("%s covers %q rule %d, but the pasted profile decides %s by %+v", s.Name, c.Job, c.Rule, j.Name, j.Decision)
			}
		}
		if instances == 0 {
			t.Errorf("%s covers a goal of job %q, which the pasted profile's pipeline does not hold", s.Name, c.Job)
		}
	}
}

// Not parallel: under -update the golden test rewrites the directories this one reads
func TestEverySuggestCaseIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table []string
	for _, row := range loadSuggestCases(t) {
		table = append(table, row.Name)
	}
	slices.Sort(table)

	entries, err := os.ReadDir(filepath.FromSlash(suggestCasesDir))
	if err != nil {
		t.Fatalf("reading %s: %v", suggestCasesDir, err)
	}
	var disk []string
	for _, e := range entries {
		if e.IsDir() {
			disk = append(disk, e.Name())
		}
	}
	slices.Sort(disk)

	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("cases of %s against the directories of %s (-table +disk):\n%s", suggestCasesFile, suggestCasesDir, diff)
	}
}
