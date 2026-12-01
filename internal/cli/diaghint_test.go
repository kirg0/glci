package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

type diagEvent struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Hint     string `json:"hint"`
}

type diagStream struct {
	errors   []diagEvent
	raw      []map[string]json.RawMessage
	counters map[string]int
	exit     int
}

func decodeDiagStream(t *testing.T, stdout string) diagStream {
	t.Helper()

	var out diagStream
	for i, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not JSON: %v: %s", i+1, err, line)
		}
		switch env.Event {
		case "error":
			var ev diagEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("line %d: %v", i+1, err)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(env.Data, &raw); err != nil {
				t.Fatalf("line %d: %v", i+1, err)
			}
			out.errors = append(out.errors, ev)
			out.raw = append(out.raw, raw)
		case "pipeline_finished":
			var fin struct {
				ExitCode int            `json:"exit_code"`
				Counters map[string]int `json:"counters"`
			}
			if err := json.Unmarshal(env.Data, &fin); err != nil {
				t.Fatalf("line %d: %v", i+1, err)
			}
			out.counters, out.exit = fin.Counters, fin.ExitCode
		}
	}

	return out
}

func lintJSON(t *testing.T, src string) (cliRun, diagStream) {
	t.Helper()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, src)
	got := runCLI(t, []string{"lint", "-f", path, "--output", "json"})

	return got, decodeDiagStream(t, got.stdout)
}

func TestLintErrorEventCarriesTheSeverityOfItsCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		src      string
		code     int
		want     []diagEvent
		warnings int
		errors   int
		why      string
	}{
		{
			name: "cfg.dupes is block yet only a warning at lint",
			src:  "build:\n  script: make\n  script: make\n",
			code: 0, warnings: 1,
			want: []diagEvent{{Code: "cfg.dupes", Severity: "block"}},
			why:  "tail 152: lint runs no checks, so the weight of the code does not stop the resolve",
		},
		{
			name: "cfg.crlf is info and counted in warnings",
			src:  "build:\r\n  script: make\r\n",
			code: 0, warnings: 1,
			want: []diagEvent{{Code: "cfg.crlf", Severity: "info", Hint: "Convert the file to LF line endings, or let git do it with \"*.yml text eol=lf\" in .gitattributes"}},
			why:  "tail 153",
		},
		{
			name: "cfg.bom is warn",
			src:  "\xEF\xBB\xBFbuild:\n  script: make\n",
			code: 0, warnings: 1,
			want: []diagEvent{{Code: "cfg.bom", Severity: "warn", Hint: "Save the file as UTF-8 without a byte order mark"}},
			why:  "tail 153",
		},
		{
			name: "a note of cfg.stages is info",
			src:  "stages: [build, zzz-unused]\nbuild:\n  stage: build\n  script: make\n",
			code: 0, warnings: 1,
			want: []diagEvent{{Code: "cfg.stages", Severity: "info"}},
			why:  "tail 162: the note is lighter than the Block of the check",
		},
		{
			name: "a blocking diagnostic is block and an error",
			src:  brokenConfig,
			code: 2, errors: 1,
			want: []diagEvent{{Code: "cfg.yaml", Severity: "block"}},
			why:  "control: the same field on a diagnostic that stops the resolve",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, stream := lintJSON(t, tt.src)

			if got.code != tt.code || stream.exit != tt.code {
				t.Errorf("exit code = %d, event %d, want %d (stderr %q)\nthe row is for: %s", got.code, stream.exit, tt.code, got.stderr, tt.why)
			}
			if diff := cmp.Diff(tt.want, stream.errors); diff != "" {
				t.Errorf("error events (-want +got):\n%s\nthe row is for: %s", diff, tt.why)
			}
			if diff := cmp.Diff(map[string]int{"errors": tt.errors, "warnings": tt.warnings}, stream.counters); diff != "" {
				t.Errorf("counters (-want +got):\n%s\nthe row is for: %s", diff, tt.why)
			}
		})
	}
}

func TestErrorEventOfAConfigDiagnosticHasNeitherSeverityNorHint(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, profileTree(sourceRefIncludes))
	got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--profile", "zzz-missing", "--output", "json"})
	stream := decodeDiagStream(t, got.stdout)

	if len(stream.errors) != 1 {
		t.Fatalf("error events = %+v, want exactly one (stdout %q)", stream.errors, got.stdout)
	}
	if want := (diagEvent{}); stream.errors[0] != want {
		t.Errorf("error event = %+v, want no code, no severity and no hint: no config.yml defines a profile", stream.errors[0])
	}
	for _, key := range []string{"severity", "hint"} {
		if _, ok := stream.raw[0][key]; ok {
			t.Errorf("the event carries the key %q, want it omitted", key)
		}
	}
}

func TestErrorEventCarriesTheHintAndPlainPrintsItBelow(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml":   okConfig,
		".glci/config.yml": "profiles:\n  zeta:\n    source: web\n    ref: main\n  alpha:\n    source: api\n    ref: main\n",
	}
	const hint = "Profiles defined there: alpha, zeta."

	t.Run("json", func(t *testing.T) {
		t.Parallel()

		dir := testfs.TempDir(t)
		writeTree(t, dir, files)
		got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--profile", "zzz-missing", "--output", "json"})
		stream := decodeDiagStream(t, got.stdout)

		if len(stream.errors) != 1 || stream.errors[0].Hint != hint {
			t.Errorf("error events = %+v, want one with hint %q", stream.errors, hint)
		}
		if got.stderr != "" {
			t.Errorf("stderr = %q, want nothing beside the stream", got.stderr)
		}
	})

	t.Run("plain", func(t *testing.T) {
		t.Parallel()

		dir := testfs.TempDir(t)
		writeTree(t, dir, files)
		got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--profile", "zzz-missing", "--output", "plain"})

		want := "glci: profile \"zzz-missing\" is not defined in .glci/config.yml\nhint: " + hint + "\n"
		if got.stderr != want {
			t.Errorf("stderr = %q, want %q", got.stderr, want)
		}
	})

	t.Run("a diagnostic without a hint prints no hint line", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(testfs.TempDir(t), "ci.yml")
		writeFile(t, path, brokenConfig)
		got := runCLI(t, []string{"lint", "-f", path, "--output", "plain"})

		if !strings.Contains(got.stderr, "cfg.yaml") || strings.Contains(got.stderr, "hint:") {
			t.Errorf("stderr = %q, want the diagnostic and no hint line", got.stderr)
		}
	})
}

func TestIncludesHintRidesTheEventOfTheJSONFile(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - local: ci/a.yml\n"+treeConfig, "", map[string]string{"ci/a.yml": stratCopyForCLI})
	const hint = "glci includes list shows every include"

	file := filepath.Join(testfs.TempDir(t), "events.ndjson")
	got := includesCLI(t, w.dir, "why", "ci/zzz.yml", "--json", file)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("reading the --json file: %v (stderr %q)", err, got.stderr)
	}
	stream := decodeDiagStream(t, string(raw))

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if want := "glci: include \"ci/zzz.yml\" is not in the pipeline\nhint: " + hint + "\n"; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q: plain keeps the hint line beside the file", got.stderr, want)
	}
	if n := strings.Count(got.stderr, "hint:"); n != 1 {
		t.Errorf("stderr = %q holds %d hint lines, want 1", got.stderr, n)
	}
	if strings.Contains(string(raw), "hint:") {
		t.Errorf("the --json file holds a hint line, want the field of the event only: %s", raw)
	}
	hinted := 0
	for _, e := range stream.errors {
		if e.Hint == hint {
			hinted++
		}
	}
	if hinted != 1 {
		t.Errorf("error events = %+v, want one with the hint of includes list", stream.errors)
	}
}

func TestIncludesRefuseTheJSONFormEvenWithAHint(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - local: ci/a.yml\n"+treeConfig, "", map[string]string{"ci/a.yml": stratCopyForCLI})

	got := includesCLI(t, w.dir, "why", "ci/zzz.yml", "--output", "json")

	if got.code != 3 || got.stdout != "" || strings.Contains(got.stderr, "hint:") {
		t.Errorf("code %d, stdout %q, stderr %q; want 3, nothing and no hint line: the form is refused before the run", got.code, got.stdout, got.stderr)
	}
}
