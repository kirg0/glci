package cli_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/testfs"
)

const dumpConfig = ".base:\n  script:\n    - echo base\nstages:\n  - build\nbuild:\n  extends: .base\n  stage: build\n"

func TestDumpWritesTheDocumentToStdoutAndTheStreamToStderr(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, dumpConfig)

	got := runCLI(t, []string{"dump", "-f", path, "--form", "merged"})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if got.stdout == "" {
		t.Fatal("stdout is empty; a run that succeeded printed no document")
	}
	if strings.Contains(got.stdout, "glci:") {
		t.Errorf("stdout = %q, want no line of the event stream in it (ADR-0124)", got.stdout)
	}
	if n := strings.Count(got.stdout, "\nbuild:"); n != 1 {
		t.Errorf("stdout names the job %d times, want once:\n%s", n, got.stdout)
	}

	lines, diags := report.Canon("stdout.yml", []byte(got.stdout))
	if !diags.IsEmpty() {
		t.Fatalf("the canonicaliser of the parity test cannot read stdout: %v\n%s", diags.Error(), got.stdout)
	}
	for _, want := range []string{`.base.script[0]: "echo base"`, `build.extends: ".base"`, `stages[0]: ".pre"`} {
		if !containsLine(lines, want) {
			t.Errorf("canonical form of stdout has no line %q; it holds:\n%s", want, strings.Join(lines, "\n"))
		}
	}

	if want := "glci: success\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q: the summary of the run is on the other stream, not missing", got.stderr, want)
	}
}

func TestDumpSendsTheJSONStreamToStderrToo(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, dumpConfig)

	got := runCLI(t, []string{"dump", "-f", path, "--form", "merged", "--output", "json"})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if strings.Contains(got.stdout, `"schema"`) {
		t.Errorf("stdout = %q, want the document alone; the NDJSON stream belongs on stderr (ADR-0124)", got.stdout)
	}
	if _, diags := report.Canon("stdout.yml", []byte(got.stdout)); !diags.IsEmpty() {
		t.Errorf("stdout does not read as one YAML document: %v\n%s", diags.Error(), got.stdout)
	}

	want := []string{
		`{"schema":"glci.v1","event":"run_started","ts":"TS","data":{"version":"VERSION","command":"dump","profile":"default","config_hash":"HASH"}}`,
		`{"schema":"glci.v1","event":"pipeline_finished","ts":"TS","data":{"status":"success","exit_code":0,"duration_ms":0,"counters":{"errors":0,"warnings":0}}}`,
	}
	lines := strings.Split(strings.TrimSuffix(got.stderr, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("stream holds %d lines, want %d:\n%s", len(lines), len(want), got.stderr)
	}
	for i, line := range lines {
		var into map[string]any
		if err := json.Unmarshal([]byte(line), &into); err != nil {
			t.Fatalf("line %d does not parse as JSON: %v", i+1, err)
		}
		if got, want := normalise(line, path), want[i]; got != want {
			t.Errorf("line %d =\n%s\nwant\n%s", i+1, got, want)
		}
	}
}

func TestDumpTypedIsTheFormOfAnUnnamedFlag(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "the form named", args: []string{"--form", "typed"}},
		{name: "no form named at all", args: nil},
		{name: "the form named as an empty value", args: []string{"--form", ""}},
	}

	docs := make([]string, 0, len(tests))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, dumpConfig)

			got := runCLI(t, append([]string{"dump", "-f", path}, tt.args...))

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
			}
			if want := "glci: success\n"; got.stderr != want {
				t.Errorf("stderr = %q, want %q; dump carries no size counters", got.stderr, want)
			}
			if top := keysUnder(got.stdout, ""); slices.Contains(top, ".base") || !slices.Contains(top, "jobs") {
				t.Errorf("top-level keys = %q, want the typed form: a jobs: key and no hidden job beside it (SPEC §9.8)\n%s", top, got.stdout)
			}
			if jobs := keysUnder(got.stdout, "jobs"); !slices.Equal(jobs, []string{"build"}) {
				t.Errorf("keys under jobs: = %q, want [build] - the job of the model, and not the hidden one (SPEC §9.8)\n%s", jobs, got.stdout)
			}
			docs = append(docs, got.stdout)
		})
	}

	for i := 1; i < len(docs); i++ {
		if docs[i] != docs[0] {
			t.Errorf("%q printed\n%s\nand %q printed\n%s\nthe three spellings name one form", tests[i].name, docs[i], tests[0].name, docs[0])
		}
	}
}

func keysUnder(doc, parent string) []string {
	indent := ""
	inside := parent == ""
	if !inside {
		indent = "  "
	}

	var keys []string
	for line := range strings.SplitSeq(doc, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		atTop := !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "-")
		if parent != "" && atTop {
			inside = keyOf(line) == parent

			continue
		}
		if !inside || !strings.HasPrefix(line, indent) {
			continue
		}
		rest := strings.TrimPrefix(line, indent)
		if rest == "" || rest[0] == ' ' || rest[0] == '-' {
			continue
		}
		keys = append(keys, keyOf(rest))
	}

	return keys
}

func keyOf(line string) string {
	key, _, _ := strings.Cut(line, ":")

	return strings.Trim(key, `"'`)
}

func TestDumpTypedSendsTheStreamToStderrWithoutJobsAndStages(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, dumpConfig)

	got := runCLI(t, []string{"dump", "-f", path, "--output", "json"})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if strings.Contains(got.stdout, `"schema"`) {
		t.Errorf("stdout = %q, want the document alone; the NDJSON stream belongs on stderr (ADR-0124)", got.stdout)
	}

	want := []string{
		`{"schema":"glci.v1","event":"run_started","ts":"TS","data":{"version":"VERSION","command":"dump","profile":"default","config_hash":"HASH"}}`,
		`{"schema":"glci.v1","event":"pipeline_finished","ts":"TS","data":{"status":"success","exit_code":0,"duration_ms":0,"counters":{"errors":0,"warnings":0}}}`,
	}
	lines := strings.Split(strings.TrimSuffix(got.stderr, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("stream holds %d lines, want %d:\n%s", len(lines), len(want), got.stderr)
	}
	for i, line := range lines {
		if got, want := normalise(line, path), want[i]; got != want {
			t.Errorf("line %d =\n%s\nwant\n%s", i+1, got, want)
		}
	}
}

func TestDumpTypedExitsTwoOnADiagnosticOfPhase8(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		config       string
		code         int
		wantDocument bool
		stderrHas    string
	}{
		{
			name:         "a configuration that resolves",
			config:       dumpConfig,
			code:         0,
			wantDocument: true,
			stderrHas:    "glci: success",
		},
		{
			name:         "a key phase 8 does not know",
			config:       "build:\n  script: [make]\n  bogus: 1\n",
			code:         2,
			wantDocument: true,
			stderrHas:    "cfg.schema: jobs:build config contains unknown keys: bogus",
		},
		{
			name:      "a configuration that never reaches phase 8",
			config:    "stages: [build\nbuild:\n",
			code:      2,
			stderrHas: "cfg.yaml: YAML syntax error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, tt.config)

			got := runCLI(t, []string{"dump", "-f", path, "--form", "typed"})

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			if allowed := dumpCodes(t); !slices.Contains(allowed, got.code) {
				t.Errorf("exit code = %d, which the table does not list for dump: %v (SPEC §4.6)", got.code, allowed)
			}
			if tt.wantDocument && got.stdout == "" {
				t.Error("stdout is empty; phase 8 ran, and its model is the document (SPEC §9.1)")
			}
			if !tt.wantDocument && got.stdout != "" {
				t.Errorf("stdout = %q, want nothing; phase 8 never ran, so there is no model to print", got.stdout)
			}
			if !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
			}
			if strings.Contains(got.stdout, "glci:") {
				t.Errorf("stdout = %q, want no line of the event stream in it (ADR-0124)", got.stdout)
			}
		})
	}
}

func TestDumpRefusesAFormThatIsNotAForm(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, dumpConfig)

	got := runCLI(t, []string{"dump", "-f", path, "--form", "xyz"})

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if want := "glci: invalid value \"xyz\" for --form: one of merged, typed\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing; the run never started", got.stdout)
	}
}

func TestDumpExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		args         []string
		config       string
		code         int
		wantDocument bool
		stderrHas    string
	}{
		{
			name:         "a configuration that resolves",
			config:       dumpConfig,
			code:         0,
			wantDocument: true,
			stderrHas:    "glci: success\n",
		},
		{
			name:      "a configuration that does not parse",
			config:    "stages: [build\nbuild:\n",
			code:      2,
			stderrHas: "cfg.yaml: YAML syntax error",
		},
		{
			name:      "a file that is not there",
			code:      3,
			stderrHas: "cfg.file: cannot read the configuration",
		},
		{
			name:      "a project root that is not there",
			args:      []string{"-C", "nosuch"},
			code:      3,
			stderrHas: "cannot use the project root",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			path := filepath.Join(dir, "ci.yml")
			if tt.config != "" {
				writeFile(t, path, tt.config)
			}

			args := []string{"dump", "-f", path, "--form", "merged"}
			for _, arg := range tt.args {
				if arg == "nosuch" {
					arg = filepath.Join(dir, "nosuch")
				}
				args = append(args, arg)
			}

			got := runCLI(t, args)

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			if allowed := dumpCodes(t); !slices.Contains(allowed, got.code) {
				t.Errorf("exit code = %d, which the table does not list for dump: %v (SPEC §4.6)", got.code, allowed)
			}
			if tt.wantDocument && got.stdout == "" {
				t.Error("stdout is empty; a run that succeeded printed no document")
			}
			if !tt.wantDocument && got.stdout != "" {
				t.Errorf("stdout = %q, want nothing; a run that produced no snapshot prints none", got.stdout)
			}
			if !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
			}
		})
	}
}

func TestDumpRefusesPositionalArguments(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, dumpConfig)

	got := runCLI(t, []string{"dump", "-f", path, "--form", "merged", "build"})

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if !strings.Contains(got.stderr, "build") {
		t.Errorf("stderr = %q, want it to name the argument that was refused", got.stderr)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing; the run never started", got.stdout)
	}
}

func TestDumpStillRefusesAFlagItDoesNotHonour(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, dumpConfig)

	got := runCLI(t, []string{"dump", "-f", path, "--form", "merged", "--privileged"})

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if want := "glci: flag --privileged is not implemented in this release\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing; the run never started", got.stdout)
	}
}

func dumpCodes(t *testing.T) []int {
	t.Helper()

	for _, spec := range cli.Commands() {
		if spec.Name == "dump" {
			return spec.Codes
		}
	}
	t.Fatal("the command table has no row for dump")

	return nil
}

func containsLine(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}

	return false
}

func TestDumpMergedWithAnUnresolvedReferenceExitsTwo(t *testing.T) {
	t.Parallel()

	const src = ".e:\n  script: !reference [.zz, script]\n"
	tests := []struct {
		name  string
		extra []string
	}{
		{name: "without the mode"},
		{name: "as a template", extra: []string{"--as-template"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeFile(t, filepath.Join(dir, "ci.yml"), src)

			got := runCLI(t, templateArgs("dump", dir, "ci.yml", append([]string{"--form", "merged", "--output", "json"}, tt.extra...)...))

			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing: a tree holding a !reference tag has no document", got.stdout)
			}

			var errorCodes []string
			exit := -1
			for _, line := range strings.Split(strings.TrimSuffix(got.stderr, "\n"), "\n") {
				var ev struct {
					Event string `json:"event"`
					Data  struct {
						Code     string `json:"code"`
						ExitCode *int   `json:"exit_code"`
					} `json:"data"`
				}
				if err := json.Unmarshal([]byte(line), &ev); err != nil {
					t.Fatalf("stderr line %q does not parse as JSON: %v", line, err)
				}
				switch ev.Event {
				case "error":
					errorCodes = append(errorCodes, ev.Data.Code)
				case "pipeline_finished":
					if ev.Data.ExitCode != nil {
						exit = *ev.Data.ExitCode
					}
				}
			}
			if want := []string{"cfg.reference"}; !slices.Equal(errorCodes, want) {
				t.Errorf("error events carry codes %q, want %q alone", errorCodes, want)
			}
			if exit != 2 {
				t.Errorf("pipeline_finished.exit_code = %d, want 2", exit)
			}

			plain := runCLI(t, templateArgs("dump", dir, "ci.yml", append([]string{"--form", "merged"}, tt.extra...)...))
			if !strings.Contains(plain.stderr, "cfg.reference") {
				t.Errorf("plain stderr = %q, want a line naming cfg.reference", plain.stderr)
			}
			if strings.Contains(plain.stderr, "cannot encode") {
				t.Errorf("plain stderr = %q, want no encoder failure: the diagnostics explain the exit", plain.stderr)
			}
		})
	}
}
