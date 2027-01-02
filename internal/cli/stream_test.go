package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

var update = flag.Bool("update", false, "rewrite the goldens of testdata/stream/cli, testdata/graph/cli and testdata/matrix/cli from this run")

const (
	streamCasesFile = "../../testdata/stream/cases.yaml"
	streamGoldenDir = "../../testdata/stream/cli"
	streamReadme    = "../../testdata/stream/README.md"
	streamSpecFile  = "../../SPEC.md"
	fixedTS         = "2026-07-27T10:00:00Z"
)

type streamCase struct {
	Name     string        `yaml:"name"`
	Args     []string      `yaml:"args"`
	Src      string        `yaml:"src"`
	BOM      *bool         `yaml:"bom"`
	CRLF     *bool         `yaml:"crlf"`
	Code     *int          `yaml:"code"`
	Stream   string        `yaml:"stream"`
	Document *bool         `yaml:"document"`
	Resolved *bool         `yaml:"resolved"`
	Checks   *bool         `yaml:"checks"`
	Failed   []string      `yaml:"failed"`
	Errors   []streamError `yaml:"errors"`
	Why      string        `yaml:"why"`
}

type streamError struct {
	Code string `yaml:"code"`
	At   string `yaml:"at"`
}

type streamLine struct {
	Event string
	Data  json.RawMessage
}

func TestJSONStreamMatchesTheGolden(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	for _, row := range loadStreamCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			checkFixtureBytes(t, row)

			first := runStreamCase(t, row, spec)
			second := runStreamCase(t, row, spec)
			if diff := cmp.Diff(first, second); diff != "" {
				t.Errorf("two runs of the same input differ (-first +second):\n%s\nthe row is for: %s", diff, row.Why)
			}

			golden := filepath.Join(streamGoldenDir, row.Name+".ndjson")
			if *update {
				if err := os.WriteFile(golden, []byte(first), 0o644); err != nil {
					t.Fatalf("writing the golden: %v", err)
				}

				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestJSONStreamMatchesTheGolden -update`", err)
			}
			if diff := cmp.Diff(string(want), first); diff != "" {
				t.Errorf("stream (-golden +got):\n%s\nthe row is for: %s\n"+
					"a changed stream is a changed contract (SPEC §16.1): only fields may be added after 0.1", diff, row.Why)
			}
		})
	}
}

func runStreamCase(t *testing.T, row streamCase, spec map[string][]string) string {
	t.Helper()

	root := testfs.TempDir(t)
	src := []byte(row.Src)
	if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), src, 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}

	got := runCLI(t, append(slices.Clone(row.Args), "-C", root))

	if got.code != *row.Code {
		t.Errorf("exit code = %d, want %d (stdout %q, stderr %q)\nthe row is for: %s", got.code, *row.Code, got.stdout, got.stderr, row.Why)
	}

	var stream, other string
	switch row.Stream {
	case "stdout":
		stream, other = got.stdout, got.stderr
	case "stderr":
		stream, other = got.stderr, got.stdout
	default:
		t.Fatalf("stream = %q, want stdout or stderr", row.Stream)
	}
	checkTheOtherOutput(t, row, other)

	lines := checkStreamLines(t, stream, spec)
	checkStreamOrder(t, row, lines)
	checkStreamErrors(t, row, src, lines)

	return normaliseGoldenStream(t, stream, root)
}

func checkTheOtherOutput(t *testing.T, row streamCase, other string) {
	t.Helper()

	if !*row.Document {
		if other != "" {
			t.Errorf("the output beside the stream = %q, want nothing\nthe row is for: %s", other, row.Why)
		}

		return
	}

	if row.Stream != "stderr" {
		t.Fatalf("a row with a document must keep its stream on stderr: stdout is the document (SPEC §4.2.1)")
	}
	for i, line := range strings.Split(other, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "{") && json.Valid([]byte(line)) {
			t.Errorf("stdout line %d is a JSON object: %s\nthe stream that carries the document gets no structured line (SPEC §16.1)", i+1, line)
		}
	}
	var doc map[string]any
	if _, err := yamlutil.Decode("stdout.yml", []byte(other), &doc); err != nil {
		t.Errorf("stdout does not read as one YAML document: %v\n%s", err, other)
	}
	if len(doc) == 0 {
		t.Errorf("stdout holds no mapping; the row says the document is there:\n%s", other)
	}
}

func checkStreamLines(t *testing.T, stream string, spec map[string][]string) []streamLine {
	t.Helper()

	if stream == "" {
		t.Fatal("the stream is empty; run_started and pipeline_finished are always there (SPEC §16.1)")
	}
	if !strings.HasSuffix(stream, "\n") {
		t.Errorf("the stream does not end with a line break: %q", stream)
	}

	var out []streamLine
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		n := i + 1
		var env map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not a JSON object: %v\n%s", n, err, line)
		}
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if diff := cmp.Diff([]string{"data", "event", "schema", "ts"}, keys); diff != "" {
			t.Errorf("line %d: envelope keys (-want +got):\n%s\n%s", n, diff, line)
		}

		var schema, event, ts string
		unquote(t, n, env["schema"], &schema)
		unquote(t, n, env["event"], &event)
		unquote(t, n, env["ts"], &ts)
		if schema != "glci.v1" {
			t.Errorf("line %d: schema = %q, want glci.v1 on every line", n, schema)
		}
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Errorf("line %d: ts %q is not RFC 3339: %v", n, ts, err)
		}
		keysOfEvent, known := spec[event]
		if !known {
			t.Errorf("line %d: event %q is not in the table of SPEC §16.1", n, event)
		}

		data := env["data"]
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
			t.Errorf("line %d: data is not an object: %s", n, data)
		}
		for _, k := range keysOfEvent {
			if _, ok := fields[k]; !ok && !optionalSpecKey(event, k) {
				t.Errorf("line %d: %s carries no %q, which SPEC §16.1 lists for it: %s", n, event, k, data)
			}
		}
		if hasNull(t, withoutNullableKeys(t, event, data, fields)) {
			t.Errorf("line %d: data holds a null; an empty list is [] (SPEC §16.1): %s", n, data)
		}

		out = append(out, streamLine{Event: event, Data: data})
	}

	return out
}

// pos is checked per event by checkStreamErrors: a positionless diagnostic omits it.
// The keys of job_shown are omitempty by ADR-0227 D5; the show goldens pin each present and absent.
// reason of variable_listed is omitempty by ADR-0228 D2; the listed rows of testdata/varlist pin it absent.
// severity and hint of error are omitempty by ADR-0376; the goldens and the tests below pin each present and absent
// fixture rides only under --fixtures by ADR-0240 D4, profile only under matrix by ADR-0253 D4; the goldens run without them
func optionalSpecKey(event, key string) bool {
	if key == "fixture" {
		return true
	}
	if key == "profile" && slices.Contains([]string{"error", "pipeline_resolved", "checks_planned", "check_started", "check_result", "checks_finished"}, event) {
		return true
	}
	switch event {
	case "check_result":
		return key == "long"
	case "error":
		return key == "pos" || key == "severity" || key == "hint"
	case "job_shown":
		return slices.Contains([]string{"allow_failure_exit_codes", "start_in", "interruptible", "error"}, key)
	case "variable_listed":
		return key == "reason"
	case "include_listed":
		return key == "cached_at"
	}

	return false
}

func unquote(t *testing.T, line int, raw json.RawMessage, into *string) {
	t.Helper()

	if err := json.Unmarshal(raw, into); err != nil {
		t.Errorf("line %d: %s is not a string: %v", line, raw, err)
	}
}

// SPEC §16.1: changes of profile_suggested is null when the profile states none, [] when it states an empty list
func withoutNullableKeys(t *testing.T, event string, data json.RawMessage, fields map[string]json.RawMessage) json.RawMessage {
	t.Helper()

	if event != "profile_suggested" || string(fields["changes"]) != "null" {
		return data
	}
	rest := maps.Clone(fields)
	delete(rest, "changes")
	out, err := json.Marshal(rest)
	if err != nil {
		t.Fatalf("re-encoding data: %v", err)
	}

	return out
}

func hasNull(t *testing.T, data json.RawMessage) bool {
	t.Helper()

	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return false
		}
		if err != nil {
			t.Errorf("data does not tokenise: %v", err)

			return false
		}
		if tok == nil {
			return true
		}
	}
}

func checkStreamOrder(t *testing.T, row streamCase, lines []streamLine) {
	t.Helper()

	count := map[string]int{}
	for _, l := range lines {
		count[l.Event]++
	}
	if first := lines[0].Event; first != "run_started" {
		t.Errorf("first event = %s, want run_started (SPEC §16.1)", first)
	}
	if last := lines[len(lines)-1].Event; last != "pipeline_finished" {
		t.Errorf("last event = %s, want pipeline_finished (SPEC §16.1)", last)
	}
	for _, once := range []string{"run_started", "pipeline_finished"} {
		if count[once] != 1 {
			t.Errorf("%s appears %d times, want once: the stream is one run", once, count[once])
		}
	}
	if !*row.Checks {
		for _, checks := range []string{"checks_planned", "check_started", "check_result", "checks_finished"} {
			if count[checks] != 0 {
				t.Errorf("%s appears %d times; %s runs no checks (SPEC §4.6, ADR-0100)", checks, count[checks], row.Args[0])
			}
		}
	}
	want := 0
	if *row.Resolved {
		want = 1
	}
	if got := count["pipeline_resolved"]; got != want {
		t.Errorf("pipeline_resolved appears %d times, want %d\nthe row is for: %s", got, want, row.Why)
	}
	checkStreamShape(t, row, lines)
	checkFailedChecks(t, row, lines)

	var started struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(lines[0].Data, &started); err != nil {
		t.Fatalf("run_started: %v", err)
	}
	if started.Command != row.Args[0] {
		t.Errorf("run_started names the command %q, want %q", started.Command, row.Args[0])
	}

	var finished struct {
		Status   string `json:"status"`
		ExitCode int    `json:"exit_code"`
	}
	if err := json.Unmarshal(lines[len(lines)-1].Data, &finished); err != nil {
		t.Fatalf("pipeline_finished: %v", err)
	}
	status := "success"
	if *row.Code != 0 {
		status = "failed"
	}
	if finished.Status != status || finished.ExitCode != *row.Code {
		t.Errorf("pipeline_finished says %s/%d, want %s/%d: the verdict is read from it (SPEC §16.1)",
			finished.Status, finished.ExitCode, status, *row.Code)
	}
}

// A run of error or check_result events reads as one entry, check_started aside: the shape is the order of the kinds
func checkStreamShape(t *testing.T, row streamCase, lines []streamLine) {
	t.Helper()

	var got []string
	for _, l := range lines {
		if n := len(got); l.Event == "check_started" || n > 0 && got[n-1] == l.Event && (l.Event == "error" || l.Event == "check_result") {
			continue
		}
		got = append(got, l.Event)
	}

	want := []string{"run_started"}
	if len(row.Errors) > 0 {
		want = append(want, "error")
	}
	if *row.Resolved {
		want = append(want, "pipeline_resolved")
	}
	if *row.Checks {
		want = append(want, "checks_planned", "check_result", "checks_finished")
	}
	want = append(want, "pipeline_finished")

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("order of the kinds of events (-want +got):\n%s\nthe row is for: %s", diff, row.Why)
	}
}

func checkFailedChecks(t *testing.T, row streamCase, lines []streamLine) {
	t.Helper()

	got := []string{}
	for _, l := range lines {
		if l.Event != "check_result" {
			continue
		}
		var res struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(l.Data, &res); err != nil {
			t.Fatalf("check_result: %v: %s", err, l.Data)
		}
		if res.Status == "fail" {
			got = append(got, res.ID)
		}
	}
	if diff := cmp.Diff(row.Failed, got); diff != "" {
		t.Errorf("checks with status fail, in order (-row +stream):\n%s\nthe row is for: %s", diff, row.Why)
	}
}

func checkStreamErrors(t *testing.T, row streamCase, src []byte, lines []streamLine) {
	t.Helper()

	type pos struct {
		File string `json:"file"`
		Line int    `json:"line"`
		Col  int    `json:"col"`
	}
	type diag struct {
		Code string `json:"code"`
		Pos  *pos   `json:"pos"`
	}

	var got []diag
	for _, l := range lines {
		if l.Event != "error" {
			continue
		}
		var d diag
		if err := json.Unmarshal(l.Data, &d); err != nil {
			t.Fatalf("error event: %v: %s", err, l.Data)
		}
		got = append(got, d)
	}

	codes := make([]string, 0, len(got))
	for _, d := range got {
		codes = append(codes, d.Code)
	}
	want := make([]string, 0, len(row.Errors))
	for _, e := range row.Errors {
		want = append(want, e.Code)
	}
	if diff := cmp.Diff(want, codes); diff != "" {
		t.Fatalf("codes of the error events (-row +stream):\n%s\nthe row is for: %s", diff, row.Why)
	}

	for i, e := range row.Errors {
		p := got[i].Pos
		switch {
		case e.At == "" && p != nil:
			t.Errorf("%s carries pos %+v; the row says it has none", e.Code, *p)
		case e.At == "":
		case p == nil:
			t.Errorf("%s carries no pos; the row says it points at %q", e.Code, e.At)
		default:
			if p.File != ".gitlab-ci.yml" {
				t.Errorf("%s: pos.file = %q, want .gitlab-ci.yml", e.Code, p.File)
			}
			if text := textAt(src, p.Line, p.Col); !strings.HasPrefix(text, e.At) {
				t.Errorf("%s points at line %d col %d, where the fixture reads %q; want it to read %q",
					e.Code, p.Line, p.Col, text, e.At)
			}
		}
	}
}

// The byte order mark is no column: phase 1 drops it before parsing (SPEC §9.1)
func textAt(src []byte, line, col int) string {
	lines := strings.Split(strings.TrimPrefix(string(src), "\uFEFF"), "\n")
	if line < 1 || line > len(lines) {
		return ""
	}
	runes := []rune(lines[line-1])
	if col < 1 || col > len(runes) {
		return ""
	}

	return string(runes[col-1:])
}

func checkFixtureBytes(t *testing.T, row streamCase) {
	t.Helper()

	src := []byte(row.Src)
	if got := bytes.HasPrefix(src, []byte{0xEF, 0xBB, 0xBF}); got != *row.BOM {
		t.Fatalf("src opens with a byte order mark: %t, the row says %t", got, *row.BOM)
	}
	breaks := bytes.Count(src, []byte("\n"))
	crlf := bytes.Count(src, []byte("\r\n"))
	cr := bytes.Count(src, []byte("\r"))
	switch {
	case breaks == 0:
		t.Fatal("src holds no line break; line endings are not what the row says anything about")
	case *row.CRLF && (crlf != breaks || cr != crlf):
		t.Fatalf("src holds %d line breaks, %d of them CRLF, %d CR: the row says every one is CRLF", breaks, crlf, cr)
	case !*row.CRLF && cr != 0:
		t.Fatalf("src holds %d CR: the row says none", cr)
	}
}

var (
	tsField       = regexp.MustCompile(`^(\{"schema":"[^"]*","event":"[^"]*","ts":")([^"]*)(")`)
	durationField = regexp.MustCompile(`"duration_ms":(-?[0-9]+)`)
	versionField  = regexp.MustCompile(`"version":"[^"\\]*"`)
)

// ts and duration_ms come from the real clock; version is the build of the test binary
func normaliseGoldenStream(t *testing.T, stream, root string) string {
	t.Helper()

	quoted, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("quoting the root: %v", err)
	}
	escapedRoot := string(quoted[1 : len(quoted)-1])

	lines := strings.Split(strings.TrimSuffix(stream, "\n"), "\n")
	for i, line := range lines {
		if !tsField.MatchString(line) {
			t.Errorf("line %d does not open with schema, event, ts: %s", i+1, line)
		}
		line = tsField.ReplaceAllString(line, "${1}"+fixedTS+"${3}")

		for _, m := range durationField.FindAllStringSubmatch(line, -1) {
			if ms, err := strconv.ParseInt(m[1], 10, 64); err != nil || ms < 0 {
				t.Errorf("line %d: duration_ms %s is not a non-negative integer", i+1, m[1])
			}
		}
		line = durationField.ReplaceAllString(line, `"duration_ms":0`)

		if strings.Contains(line, `"event":"run_started"`) {
			if n := len(versionField.FindAllString(line, -1)); n != 1 {
				t.Errorf("run_started holds %d version fields, want 1: %s", n, line)
			}
			line = versionField.ReplaceAllString(line, `"version":"VERSION"`)
		}

		lines[i] = strings.ReplaceAll(line, escapedRoot, "<root>")
	}

	return strings.Join(lines, "\n") + "\n"
}

func loadStreamCases(t *testing.T) []streamCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(streamCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []streamCase
	dec, err := yamlutil.Decode(streamCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", streamCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", streamCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", streamCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Src == "" || row.Why == "" || len(row.Args) == 0:
			t.Fatalf("row %d lacks a name, args, a src or a why", i+1)
		case row.BOM == nil || row.CRLF == nil || row.Code == nil || row.Document == nil || row.Resolved == nil || row.Checks == nil || row.Failed == nil || row.Errors == nil:
			t.Fatalf("row %s leaves out one of bom, crlf, code, document, resolved, checks, failed, errors; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; the golden is addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func withoutParens(innermost *regexp.Regexp, s string) string {
	for innermost.MatchString(s) {
		s = innermost.ReplaceAllString(s, "")
	}

	return s
}

func specStreamTable(t *testing.T) map[string][]string {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(streamSpecFile))
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", streamSpecFile)
	}
	if err != nil {
		t.Fatalf("read %s: %v", streamSpecFile, err)
	}

	heading := regexp.MustCompile(`^#{2,6}\s+([0-9]+(?:\.[0-9]+)*)`)
	first := regexp.MustCompile("^`([a-z_]+)`$")
	parens := regexp.MustCompile(`\([^()]*\)`)
	name := regexp.MustCompile("`([a-z_]+)(?:\\[\\])?`")

	table := map[string][]string{}
	inside := false
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := heading.FindStringSubmatch(line); m != nil {
			inside = m[1] == "16.1"

			continue
		}
		if strings.HasPrefix(line, "| `errors` |") {
			inside = false
		}
		if !inside || !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 3 {
			t.Fatalf("a row of the event table has %d cells, want 3: %q", len(cells), line)
		}
		m := first.FindStringSubmatch(strings.TrimSpace(cells[0]))
		if m == nil {
			t.Fatalf("the first cell names no event: %q", line)
		}
		var keys []string
		for _, k := range name.FindAllStringSubmatch(withoutParens(parens, cells[2]), -1) {
			keys = append(keys, k[1])
		}
		table[m[1]] = keys
	}
	if len(table) == 0 {
		t.Fatalf("no event rows found in §16.1 of %s; the table moved or changed shape", streamSpecFile)
	}

	return table
}

var readmeCase = regexp.MustCompile("^\\| `(cli|app)/([a-z0-9_]+)` \\|")

func readmeCases(t *testing.T, owner string) []string {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(streamReadme))
	if err != nil {
		t.Fatalf("reading %s: %v", streamReadme, err)
	}
	var out []string
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := readmeCase.FindStringSubmatch(line); m != nil && m[1] == owner {
			out = append(out, m[2])
		}
	}
	slices.Sort(out)

	return out
}

func goldenCases(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(filepath.FromSlash(dir))
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, strings.TrimSuffix(e.Name(), ".ndjson"))
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ndjson") {
			t.Errorf("%s holds %s, which is no golden of a stream", dir, e.Name())
		}
	}
	slices.Sort(out)

	return out
}

// Not parallel: under -update the golden test rewrites the directory this one reads
func TestEveryJSONStreamCaseIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table []string
	for _, row := range loadStreamCases(t) {
		table = append(table, row.Name)
	}
	table = append(table, runStreamGoldens...)
	table = append(table, briefStreamGoldens...)
	slices.Sort(table)

	disk := goldenCases(t, streamGoldenDir)
	readme := readmeCases(t, "cli")
	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("rows of %s against goldens in %s (-table +disk):\n%s", streamCasesFile, streamGoldenDir, diff)
	}
	if diff := cmp.Diff(table, readme); diff != "" {
		t.Errorf("rows of %s against the cli/ rows of %s (-table +readme):\n%s", streamCasesFile, streamReadme, diff)
	}
	t.Logf("%d stream cases, %d goldens, %d README rows", len(table), len(disk), len(readme))
}
