package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	varsCasesFile = "../../testdata/varlist/cases.yaml"
	varsGoldenDir = "../../testdata/varlist/cli"
)

const varsConfig = "variables:\n  GREETING: hello\nbuild:\n  script: [make]\n"

func varsArgs(path string, extra ...string) []string {
	args := append([]string{"vars", "-f", path}, listProfile...)

	return append(args, extra...)
}

func varsRootArgs(root string, extra ...string) []string {
	args := append([]string{"vars", "-C", root}, listProfile...)

	return append(args, extra...)
}

type varsCase struct {
	Name     string            `yaml:"name"`
	Src      string            `yaml:"src"`
	Files    map[string]string `yaml:"files"`
	Args     []string          `yaml:"args"`
	Code     *int              `yaml:"code"`
	Stderr   *string           `yaml:"stderr"`
	Warnings *int              `yaml:"warnings"`
	Errors   []streamError     `yaml:"errors"`
	Lines    []string          `yaml:"lines"`
	Listed   []listedVariable  `yaml:"listed"`
	Why      string            `yaml:"why"`
}

type listedVariable struct {
	Name    string  `yaml:"name" json:"name"`
	Value   string  `yaml:"value" json:"value"`
	Defined bool    `yaml:"defined" json:"defined"`
	Masked  bool    `yaml:"masked" json:"masked"`
	Level   string  `yaml:"level" json:"level"`
	Source  string  `yaml:"source" json:"source"`
	Origin  string  `yaml:"origin" json:"origin"`
	Reason  *string `yaml:"reason" json:"reason"`
}

func TestVarsMatchTheGolden(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	for _, row := range loadVarsCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), row.Src)
			for rel, content := range row.Files {
				path := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				writeFile(t, path, content)
			}

			plain := runCLI(t, varsRootArgs(root, row.Args...))
			if plain.code != *row.Code {
				t.Errorf("plain: exit code = %d, want %d\nstdout: %s\nstderr: %s\nthe row is for: %s", plain.code, *row.Code, plain.stdout, plain.stderr, row.Why)
			}
			if plain.stderr != *row.Stderr {
				t.Errorf("plain: stderr = %q, want %q\nthe row is for: %s", plain.stderr, *row.Stderr, row.Why)
			}
			table := checkVarsTable(t, row, plain.stdout)

			stream, listed := checkVarsStream(t, row, root, spec)
			if len(table) != listed {
				t.Errorf("plain prints %d table lines, the stream carries %d variable_listed", len(table), listed)
			}

			compareVarsGolden(t, row, ".txt", "== stdout\n"+plain.stdout+"== stderr\n"+plain.stderr)
			compareVarsGolden(t, row, ".ndjson", stream)
		})
	}
}

var spaceRun = regexp.MustCompile(` {2,}`)

func checkVarsTable(t *testing.T, row varsCase, stdout string) []string {
	t.Helper()

	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1], "glci: ") {
		t.Fatalf("plain: stdout does not end with the result line:\n%s", stdout)
	}
	table := lines[:len(lines)-1]

	var names []string
	valueAt := -1
	for _, line := range table {
		name, rest, ok := strings.Cut(line, " ")
		if !ok {
			t.Errorf("plain: a table line holds no value column: %q", line)

			continue
		}
		names = append(names, name)
		at := len(line) - len(strings.TrimLeft(rest, " "))
		if valueAt < 0 {
			valueAt = at
		}
		if at != valueAt {
			t.Errorf("plain: the value of %s starts at byte %d, the first line's at %d; the column is aligned (ADR-0228 D4)", name, at, valueAt)
		}
	}
	if !slices.IsSorted(names) {
		t.Errorf("plain: the table is not in ascending order of name: %v", names)
	}

	collapsed := make([]string, 0, len(table))
	for _, line := range table {
		collapsed = append(collapsed, spaceRun.ReplaceAllString(line, "  "))
	}
	for _, want := range row.Lines {
		if !slices.Contains(collapsed, want) {
			t.Errorf("plain: no table line reads %q\nthe row is for: %s", want, row.Why)
		}
	}
	if len(row.Lines) == 0 && len(table) != 0 {
		t.Errorf("plain: the row expects no table, stdout holds %d lines before the result:\n%s", len(table), stdout)
	}

	return table
}

func checkVarsStream(t *testing.T, row varsCase, root string, spec map[string][]string) (string, int) {
	t.Helper()

	args := varsRootArgs(root, append(slices.Clone(row.Args), "--output", "json")...)
	first := runCLI(t, args)
	second := runCLI(t, args)
	if first.code != *row.Code {
		t.Errorf("json: exit code = %d, want %d\nstderr: %s", first.code, *row.Code, first.stderr)
	}
	if first.stderr != "" {
		t.Errorf("json: stderr = %q, want nothing beside the stream (SPEC §16.1)", first.stderr)
	}

	lines := checkStreamLines(t, first.stdout, spec)
	var kinds strings.Builder
	got := map[string]listedVariable{}
	var names []string
	for _, l := range lines {
		switch l.Event {
		case "run_started":
			kinds.WriteString("S")
		case "error":
			kinds.WriteString("E")
		case "variable_listed":
			kinds.WriteString("V")
			var v listedVariable
			if err := json.Unmarshal(l.Data, &v); err != nil {
				t.Fatalf("variable_listed: %v: %s", err, l.Data)
			}
			names = append(names, v.Name)
			got[v.Name] = v
		case "pipeline_finished":
			kinds.WriteString("F")
		default:
			t.Errorf("json: vars emitted %s; its stream is run_started, error, variable_listed, pipeline_finished (ADR-0228 D2)", l.Event)
		}
	}
	order := `^SE*V+F$`
	if *row.Code != 0 {
		order = `^SE*F$`
	}
	if !regexp.MustCompile(order).MatchString(kinds.String()) {
		t.Errorf("json: the order of events %s does not match %s (S run_started, E error, V variable_listed, F pipeline_finished)", kinds.String(), order)
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Errorf("json: variable_listed %q comes after %q; one per name, ascending (ADR-0228 D2)", names[i], names[i-1])
		}
	}

	for _, want := range row.Listed {
		g, ok := got[want.Name]
		if !ok {
			t.Errorf("json: no variable_listed for %s\nthe row is for: %s", want.Name, row.Why)

			continue
		}
		if diff := cmp.Diff(want, g); diff != "" {
			t.Errorf("json: variable_listed %s (-row +stream):\n%s\nthe row is for: %s", want.Name, diff, row.Why)
		}
	}

	var finished struct {
		Status   string         `json:"status"`
		ExitCode int            `json:"exit_code"`
		Counters map[string]int `json:"counters"`
	}
	if err := json.Unmarshal(lines[len(lines)-1].Data, &finished); err != nil {
		t.Fatalf("pipeline_finished: %v", err)
	}
	coded := 0
	for _, e := range row.Errors {
		if e.Code != "" {
			coded++
		}
	}
	wantCounters := map[string]int{"errors": coded, "warnings": *row.Warnings, "variables": len(names)}
	if diff := cmp.Diff(wantCounters, finished.Counters); diff != "" {
		t.Errorf("json: counters of pipeline_finished (-want +got):\n%s", diff)
	}
	checkStreamErrors(t, streamCase{Errors: row.Errors, Why: row.Why}, []byte(row.Src), lines)

	out := normaliseGoldenStream(t, first.stdout, root)
	if diff := cmp.Diff(out, normaliseGoldenStream(t, second.stdout, root)); diff != "" {
		t.Errorf("two runs of the same input differ (-first +second):\n%s", diff)
	}

	return out, len(names)
}

func compareVarsGolden(t *testing.T, row varsCase, ext, got string) {
	t.Helper()

	golden := filepath.Join(filepath.FromSlash(varsGoldenDir), row.Name+ext)
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatalf("creating the golden directory: %v", err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}

		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestVarsMatchTheGolden -update`", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("%s (-golden +got):\n%s\nthe row is for: %s", row.Name+ext, diff, row.Why)
	}
}

func loadVarsCases(t *testing.T) []varsCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(varsCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []varsCase
	dec, err := yamlutil.Decode(varsCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", varsCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", varsCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", varsCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Src == "" || row.Why == "":
			t.Fatalf("row %d lacks a name, a src or a why", i+1)
		case row.Files == nil || row.Args == nil || row.Code == nil || row.Stderr == nil || row.Warnings == nil ||
			row.Errors == nil || row.Lines == nil || row.Listed == nil:
			t.Fatalf("row %s leaves out one of files, args, code, stderr, warnings, errors, lines, listed; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; the goldens are addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

// Not parallel: under -update the golden test rewrites the directory this one reads
func TestEveryVarsGoldenIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table []string
	for _, row := range loadVarsCases(t) {
		table = append(table, row.Name+".ndjson", row.Name+".txt")
	}
	slices.Sort(table)

	entries, err := os.ReadDir(filepath.FromSlash(varsGoldenDir))
	if err != nil {
		t.Fatalf("reading %s: %v", varsGoldenDir, err)
	}
	var disk []string
	for _, e := range entries {
		disk = append(disk, e.Name())
	}
	slices.Sort(disk)

	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("goldens the table asks for against %s (-table +disk):\n%s", varsGoldenDir, diff)
	}
}

func TestVarsExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		why       string
		config    string
		missing   bool
		code      int
		stdout    string
		stderrHas string
	}{
		{
			name:      "a configuration that does not parse",
			why:       "ADR-0228 D2: code 2 and no table",
			config:    brokenConfig,
			code:      2,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "cfg.yaml: YAML syntax error",
		},
		{
			name: "a workflow rule that cannot be evaluated",
			why:  "vars runs phase 9 and judges it as list does: code 2 and no table",
			config: "" +
				"variables: {B: \"1\"}\n" +
				"workflow:\n" +
				"  rules:\n" +
				"    - if: '$B && \"x\" =~ true'\n" +
				"build:\n" +
				"  script: [make]\n",
			code:      2,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "pipe.rules: workflow:rules:rule if cannot be evaluated",
		},
		{
			name:      "a file that is not there",
			why:       "SPEC §4.6: an unreadable configuration is an environment error",
			missing:   true,
			code:      3,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "cfg.file: cannot read the configuration",
		},
	}

	allowed := commandCodes(t, "vars")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if !slices.Contains(allowed, tt.code) {
				t.Fatalf("the row expects code %d, which SPEC §4.6 does not allow vars (%v)", tt.code, allowed)
			}

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			if !tt.missing {
				writeFile(t, path, tt.config)
			}

			got := runCLI(t, varsArgs(path))

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)\nthe row is for: %s", got.code, tt.code, got.stderr, tt.why)
			}
			if got.stdout != tt.stdout {
				t.Errorf("stdout = %q, want %q\nthe row is for: %s", got.stdout, tt.stdout, tt.why)
			}
			if !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
			}
		})
	}
}

// Not parallel: the host environment is the input, and the CLI reads it from the process
func TestVarsLetsTheHostInOnlyUnderHostEnv(t *testing.T) {
	t.Setenv("ZZZ_GLCI_HOST_MARKER", "from-host")

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, varsConfig)

	tests := []struct {
		name  string
		extra []string
		want  bool
	}{
		{name: "without --host-env", want: false},
		{name: "with --host-env", extra: []string{"--host-env"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runCLI(t, varsArgs(path, tt.extra...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
			}

			var line string
			for l := range strings.SplitSeq(got.stdout, "\n") {
				if strings.HasPrefix(l, "ZZZ_GLCI_HOST_MARKER ") {
					line = spaceRun.ReplaceAllString(l, "  ")
				}
			}
			switch {
			case tt.want && line != "ZZZ_GLCI_HOST_MARKER  from-host  host environment":
				t.Errorf("the marker line = %q, want it listed on the host level (SPEC §11.1)", line)
			case !tt.want && strings.Contains(got.stdout, "ZZZ_GLCI_HOST_MARKER"):
				t.Errorf("the host variable is listed without --host-env:\n%s", got.stdout)
			}
		})
	}
}
