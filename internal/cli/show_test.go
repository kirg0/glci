package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	showCasesFile = "../../testdata/show/cases.yaml"
	showGoldenDir = "../../testdata/show/cli"
)

type showCase struct {
	Name   string        `yaml:"name"`
	Job    string        `yaml:"job"`
	Src    string        `yaml:"src"`
	Code   *int          `yaml:"code"`
	Events []string      `yaml:"events"`
	Shown  []string      `yaml:"shown"`
	Errors []streamError `yaml:"errors"`
	Why    string        `yaml:"why"`
}

func showArgs(job, root string, extra ...string) []string {
	args := []string{"show", job, "-C", root, "--no-git", "--source", "push", "--ref", "main"}

	return append(args, extra...)
}

func TestShowMatchesTheGolden(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	for _, row := range loadShowCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			src := []byte(row.Src)
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), row.Src)

			plain := runCLI(t, showArgs(row.Job, root))
			if plain.code != *row.Code {
				t.Errorf("plain: exit code = %d, want %d\nstdout: %s\nstderr: %s\nthe row is for: %s", plain.code, *row.Code, plain.stdout, plain.stderr, row.Why)
			}
			if diff := cmp.Diff(row.Shown, shownBlocks(plain.stdout)); diff != "" {
				t.Errorf("plain: the \"job: \" lines (-row +stdout):\n%s\nthe row is for: %s", diff, row.Why)
			}
			for name, out := range map[string]string{"stdout": plain.stdout, "stderr": plain.stderr} {
				if strings.Contains(out, streamMarker) {
					t.Errorf("plain: %s carries a line of the stream:\n%s", name, out)
				}
			}

			stream := checkShowStream(t, row, src, spec, root)

			file := filepath.Join(testfs.TempDir(t), "show.ndjson")
			withFile := runCLI(t, showArgs(row.Job, root, "--json", file))
			if withFile.code != *row.Code {
				t.Errorf("--json PATH: exit code = %d, want %d", withFile.code, *row.Code)
			}
			if diff := cmp.Diff(plain.stdout, withFile.stdout); diff != "" {
				t.Errorf("--json PATH changed stdout (-without +with):\n%s", diff)
			}
			if diff := cmp.Diff(plain.stderr, withFile.stderr); diff != "" {
				t.Errorf("--json PATH changed stderr (-without +with):\n%s", diff)
			}
			if diff := cmp.Diff(stream, normaliseGoldenStream(t, readStreamFile(t, file), root)); diff != "" {
				t.Errorf("the file of --json PATH (-the stream of --output json +file):\n%s\nplain drops pipeline_resolved, the file keeps it (ADR-0227 D7)", diff)
			}

			compareShowGolden(t, row, ".txt", "== stdout\n"+plain.stdout+"== stderr\n"+plain.stderr)
			compareShowGolden(t, row, ".ndjson", stream)
		})
	}
}

func checkShowStream(t *testing.T, row showCase, src []byte, spec map[string][]string, root string) string {
	t.Helper()

	first := runCLI(t, showArgs(row.Job, root, "--output", "json"))
	second := runCLI(t, showArgs(row.Job, root, "--output", "json"))
	if first.code != *row.Code {
		t.Errorf("json: exit code = %d, want %d\nstdout: %s\nstderr: %s", first.code, *row.Code, first.stdout, first.stderr)
	}
	if first.stderr != "" {
		t.Errorf("json: stderr = %q, want nothing beside the stream (SPEC §16.1)", first.stderr)
	}

	lines := checkStreamLines(t, first.stdout, spec)
	var events, shown []string
	for _, l := range lines {
		events = append(events, l.Event)
		if l.Event != "job_shown" {
			continue
		}
		var data struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(l.Data, &data); err != nil {
			t.Fatalf("job_shown: %v: %s", err, l.Data)
		}
		shown = append(shown, data.Name)
	}
	if diff := cmp.Diff(row.Events, events); diff != "" {
		t.Errorf("json: events (-row +stream):\n%s\nthe row is for: %s", diff, row.Why)
	}
	if shown == nil {
		shown = []string{}
	}
	if diff := cmp.Diff(row.Shown, shown); diff != "" {
		t.Errorf("json: names of job_shown (-row +stream):\n%s", diff)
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
		t.Errorf("pipeline_finished says %s/%d, want %s/%d", finished.Status, finished.ExitCode, status, *row.Code)
	}
	checkStreamErrors(t, streamCase{Errors: row.Errors, Why: row.Why}, src, lines)

	out := normaliseGoldenStream(t, first.stdout, root)
	if diff := cmp.Diff(out, normaliseGoldenStream(t, second.stdout, root)); diff != "" {
		t.Errorf("two runs of the same input differ (-first +second):\n%s", diff)
	}

	return out
}

func shownBlocks(stdout string) []string {
	out := []string{}
	for line := range strings.SplitSeq(stdout, "\n") {
		if name, ok := strings.CutPrefix(line, "job: "); ok {
			out = append(out, name)
		}
	}

	return out
}

func compareShowGolden(t *testing.T, row showCase, ext, got string) {
	t.Helper()

	golden := filepath.Join(filepath.FromSlash(showGoldenDir), row.Name+ext)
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
		t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestShowMatchesTheGolden -update`", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("%s (-golden +got):\n%s\nthe row is for: %s", row.Name+ext, diff, row.Why)
	}
}

func loadShowCases(t *testing.T) []showCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(showCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []showCase
	dec, err := yamlutil.Decode(showCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", showCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", showCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", showCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Job == "" || row.Src == "" || row.Why == "":
			t.Fatalf("row %d lacks a name, a job, a src or a why", i+1)
		case row.Code == nil || row.Events == nil || row.Shown == nil || row.Errors == nil:
			t.Fatalf("row %s leaves out one of code, events, shown, errors; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; the goldens are addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

// Not parallel: under -update the golden test rewrites the directory this one reads
func TestEveryShowGoldenIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table []string
	for _, row := range loadShowCases(t) {
		table = append(table, row.Name+".ndjson", row.Name+".txt")
	}
	slices.Sort(table)

	entries, err := os.ReadDir(filepath.FromSlash(showGoldenDir))
	if err != nil {
		t.Fatalf("reading %s: %v", showGoldenDir, err)
	}
	var disk []string
	for _, e := range entries {
		disk = append(disk, e.Name())
	}
	slices.Sort(disk)

	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("goldens the table asks for against %s (-table +disk):\n%s", showGoldenDir, diff)
	}
}

func TestShowRefusesBeforeTheResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		args   []string
		stderr string
	}{
		{
			name:   "no name",
			why:    "ADR-0227 D1: exactly one positional argument",
			args:   []string{"show"},
			stderr: "glci: accepts 1 arg(s), received 0\n",
		},
		{
			name:   "two names",
			why:    "ADR-0227 D1: exactly one positional argument",
			args:   []string{"show", "build", "test"},
			stderr: "glci: accepts 1 arg(s), received 2\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), brokenConfig)
			jsonFile := filepath.Join(dir, "stream.ndjson")
			args := append(slices.Clone(tt.args), "-C", dir, "--no-git", "--json", jsonFile)

			got := runCLI(t, args)

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3; a configuration that does not parse would give 2 had the resolve run\nthe row is for: %s", got.code, tt.why)
			}
			if got.stderr != tt.stderr {
				t.Errorf("stderr = %q, want %q\nthe row is for: %s", got.stderr, tt.stderr, tt.why)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing; the run never started", got.stdout)
			}
			if _, err := os.Stat(jsonFile); !os.IsNotExist(err) {
				t.Errorf("%s exists after a refused run (stat: %v)", jsonFile, err)
			}
		})
	}
}

const showTypedConfig = `variables:
  GLOBAL: "1"
default:
  image: alpine:3.20
stages: [build, test]
.base:
  before_script: [echo base]
build:
  extends: .base
  stage: build
  script:
    - make
    - |
      echo one

      echo two
  variables:
    MODE: "off"
  artifacts:
    paths: [dist/]
  rules:
    - if: $CI_COMMIT_BRANCH == "main"
      variables:
        MODE: "on"
unit:
  stage: test
  script: [make test]
  needs: [build]
  parallel: 2
  retry: 1
  timeout: 1h 30m
`

func TestShowConfigIsTheEntryOfTheTypedDump(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), showTypedConfig)

	dump := runCLI(t, []string{"dump", "--form", "typed", "-C", root, "--no-git"})
	if dump.code != 0 {
		t.Fatalf("dump --form typed: exit code = %d\nstderr: %s", dump.code, dump.stderr)
	}

	tests := []struct {
		name string
		job  string
	}{
		{name: "build", job: "build"},
		{name: "unit 2/2", job: "unit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			want := typedDumpEntry(t, dump.stdout, tt.job)
			if !strings.Contains(want, "\n\n") && tt.job == "build" {
				t.Fatalf("the entry of build holds no empty line; the block scalar is what tells an indented empty line from a bare one:\n%s", want)
			}

			got := runCLI(t, showArgs(tt.name, root, "--output", "json"))
			if got.code != 0 {
				t.Fatalf("exit code = %d\nstdout: %s", got.code, got.stdout)
			}
			var configs []string
			for line := range strings.SplitSeq(strings.TrimSuffix(got.stdout, "\n"), "\n") {
				var env struct {
					Event string `json:"event"`
					Data  struct {
						Config string `json:"config"`
					} `json:"data"`
				}
				if err := json.Unmarshal([]byte(line), &env); err != nil {
					t.Fatalf("a line of the stream does not parse: %v\n%s", err, line)
				}
				if env.Event == "job_shown" {
					configs = append(configs, env.Data.Config)
				}
			}
			if len(configs) != 1 {
				t.Fatalf("the stream holds %d job_shown events, want 1:\n%s", len(configs), got.stdout)
			}
			if diff := cmp.Diff(want, configs[0]); diff != "" {
				t.Errorf("config of job_shown (-the entry of %s in dump --form typed +config):\n%s\nSPEC §16.1: the same text (ADR-0227 D6)", tt.job, diff)
			}
		})
	}
}

func typedDumpEntry(t *testing.T, doc, job string) string {
	t.Helper()

	lines := strings.Split(doc, "\n")
	start := slices.Index(lines, "  "+job+":")
	if start < 0 || !slices.Contains(lines[:start], "jobs:") {
		t.Fatalf("dump --form typed has no entry %q under jobs:\n%s", job, doc)
	}
	var b strings.Builder
	for _, line := range lines[start+1:] {
		if line != "" && !strings.HasPrefix(line, "    ") {
			break
		}
		b.WriteString(strings.TrimPrefix(line, "    ") + "\n")
	}

	return strings.TrimRight(b.String(), "\n") + "\n"
}

const showCompareToConfig = "job:\n" +
	"  script: [make]\n" +
	"  rules:\n" +
	"    - changes:\n" +
	"        paths: [a.txt]\n" +
	"        compare_to: nosuchref\n"

// The clone of a bare origin carries origin/HEAD: only a clone known complete turns an unknown compare_to into the error
func TestShowARuleThatFailsToEvaluate(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}

	base := testfs.TempDir(t)
	seed := filepath.Join(base, "seed")
	if err := os.Mkdir(seed, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFile(t, filepath.Join(seed, ".gitlab-ci.yml"), showCompareToConfig)
	gitInit(t, seed)
	gitRun(t, seed, "add", "--", ".gitlab-ci.yml")
	gitRun(t, seed, "commit", "-m", "init")
	gitRun(t, base, "clone", "--bare", seed, filepath.Join(base, "origin.git"))
	gitRun(t, base, "clone", filepath.Join(base, "origin.git"), filepath.Join(base, "work"))
	root := filepath.Join(base, "work")

	args := []string{"show", "job", "-C", root, "--source", "push", "--ref", "main"}
	plain := runCLI(t, args)
	asJSON := runCLI(t, append(slices.Clone(args), "--output", "json"))

	const serverText = "rules:changes:compare_to is not a valid ref"
	lines := strings.Split(plain.stdout, "\n")
	if !slices.Contains(lines, "error: "+serverText) {
		t.Errorf("plain: no line %q in the header:\n%s", "error: "+serverText, plain.stdout)
	}
	if !slices.Contains(lines, "      changes: false ("+serverText+")") {
		t.Errorf("plain: the changes clause does not carry the error as its reason:\n%s", plain.stdout)
	}
	if strings.Contains(plain.stdout, "no rule matched") {
		t.Errorf("plain: says no rule matched; the error is the reason, not the rules (ADR-0227 D7):\n%s", plain.stdout)
	}

	var shown struct {
		Included bool   `json:"included"`
		Error    string `json:"error"`
	}
	found := 0
	for line := range strings.SplitSeq(strings.TrimSuffix(asJSON.stdout, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("a line of the stream does not parse: %v\n%s", err, line)
		}
		if env.Event == "job_shown" {
			found++
			if err := json.Unmarshal(env.Data, &shown); err != nil {
				t.Fatalf("job_shown: %v", err)
			}
		}
	}
	if found != 1 {
		t.Fatalf("json: %d job_shown events, want 1:\n%s", found, asJSON.stdout)
	}
	if shown.Error != serverText || shown.Included {
		t.Errorf("json: job_shown error = %q, included = %t; want %q and false", shown.Error, shown.Included, serverText)
	}
	if plain.code != asJSON.code {
		t.Errorf("plain ends with %d, json with %d", plain.code, asJSON.code)
	}
	t.Logf("exit code %d, not pinned: SPEC §12.3 calls the error of compare_to a pipeline error (Failed to parse rule for <job>), no diagnostic carries it yet", plain.code)
}
