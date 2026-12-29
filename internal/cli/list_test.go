package cli_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

// Pinned: the temp dir's git and a CI job's variables would decide source and ref, ADR-0034
var listProfile = []string{"--no-git", "--source", "push", "--ref", "main"}

func listArgs(path string, extra ...string) []string {
	args := append([]string{"list", "-f", path}, listProfile...)

	return append(args, extra...)
}

const listConfig = `stages: [build, test]
build:
  stage: build
  script: [make]
skipped:
  stage: build
  script: [make]
  rules:
    - when: never
unit:
  stage: test
  script: [make]
  needs: [build]
deploy:
  stage: test
  when: manual
  script: [make]
`

const cycleConfig = "a:\n  script: [make]\n  needs: [b]\nb:\n  script: [make]\n  needs: [a]\n"

const notCreatedConfig = "workflow:\n  rules:\n    - when: never\njob:\n  script: [make]\n"

func TestListExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		config       string
		missing      bool
		code         int
		stdout       string
		stdoutPrefix string
		stderrHas    string
	}{
		{
			name:   "a configuration that resolves lists its included jobs",
			config: listConfig,
			code:   0,
			stdout: "build  build   on_success  -\n" +
				"test   unit    on_success  build\n" +
				"test   deploy  manual      -\n" +
				"glci: success, jobs 3, stages 4\n",
		},
		{
			name:   "a pipeline workflow rules do not create says so before the result",
			config: notCreatedConfig,
			code:   0,
			stdout: "glci: workflow:rules created no pipeline for this profile\n" +
				"glci: success\n",
		},
		{
			name:      "a configuration that does not parse",
			config:    brokenConfig,
			code:      2,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "cfg.yaml: YAML syntax error",
		},
		{
			name:         "a cycle of needs fails phase 12 and lists nothing",
			config:       cycleConfig,
			code:         2,
			stdoutPrefix: "glci: failed, errors 1",
			stderrHas:    "cfg.needs: ",
		},
		{
			name:      "a file that is not there",
			missing:   true,
			code:      3,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "cfg.file: cannot read the configuration",
		},
	}

	allowed := commandCodes(t, "list")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if !slices.Contains(allowed, tt.code) {
				t.Fatalf("the row expects code %d, which SPEC §4.6 does not allow list (%v)", tt.code, allowed)
			}

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			if !tt.missing {
				writeFile(t, path, tt.config)
			}

			got := runCLI(t, listArgs(path))

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			if tt.stdout != "" && got.stdout != tt.stdout {
				t.Errorf("stdout =\n%s\nwant\n%s", got.stdout, tt.stdout)
			}
			if tt.stdoutPrefix != "" {
				if !strings.HasPrefix(got.stdout, tt.stdoutPrefix) || strings.Count(got.stdout, "\n") != 1 {
					t.Errorf("stdout = %q, want the one result line starting %q and no listing", got.stdout, tt.stdoutPrefix)
				}
			}
			if tt.stderrHas == "" && got.stderr != "" {
				t.Errorf("stderr = %q, want nothing", got.stderr)
			}
			if tt.stderrHas != "" && !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
			}
			for _, line := range strings.SplitAfter(got.stdout, "\n") {
				if strings.TrimRight(line, "\n") != strings.TrimRight(line, " \n") {
					t.Errorf("stdout line %q ends in padding", line)
				}
			}
		})
	}
}

func TestListJSONStreamIsTheContract(t *testing.T) {
	t.Parallel()

	const runStarted = `{"schema":"glci.v1","event":"run_started","ts":"TS","data":{"version":"VERSION","command":"list","profile":"src=push,ref=main","config_hash":"HASH"}}`
	defaultJob := func(name, stage string) string {
		return `{"name":"` + name + `","stage":"` + stage + `","when":"on_success","included":true,"bridge":false,` +
			`"needs":[],"scheduling_type":"stage","allow_failure":false,"rule_decision":{"kind":"default","matched":true,"index":-1}}`
	}

	tests := []struct {
		name   string
		config string
		want   []string
		events []string
		code   int
	}{
		{
			name:   "a configuration that resolves",
			config: okConfig,
			want: []string{
				runStarted,
				`{"schema":"glci.v1","event":"pipeline_resolved","ts":"TS","data":{"created":true,"stages":[".pre","build","test",".post"],"jobs":[` +
					defaultJob("build", "build") + "," + defaultJob("test", "test") + `]}}`,
				`{"schema":"glci.v1","event":"pipeline_finished","ts":"TS","data":{"status":"success","exit_code":0,"duration_ms":0,"counters":{"errors":0,"jobs":2,"stages":4,"warnings":0}}}`,
			},
		},
		{
			name:   "a pipeline workflow rules do not create",
			config: notCreatedConfig,
			want: []string{
				runStarted,
				`{"schema":"glci.v1","event":"pipeline_resolved","ts":"TS","data":{"created":false,"stages":[],"jobs":[]}}`,
				`{"schema":"glci.v1","event":"pipeline_finished","ts":"TS","data":{"status":"success","exit_code":0,"duration_ms":0,"counters":{"errors":0,"jobs":0,"stages":0,"warnings":0}}}`,
			},
		},
		{
			name:   "a cycle of needs",
			config: cycleConfig,
			events: []string{"run_started", "error", "pipeline_finished"},
			code:   2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, tt.config)

			got := runCLI(t, listArgs(path, "--output", "json"))

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d", got.code, tt.code)
			}
			if got.stderr != "" {
				t.Errorf("stderr = %q, want nothing structured beside the stream (SPEC §16.1)", got.stderr)
			}

			lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
			var names []string
			for i, line := range lines {
				var env struct {
					Schema string          `json:"schema"`
					Event  string          `json:"event"`
					Data   json.RawMessage `json:"data"`
				}
				if err := json.Unmarshal([]byte(line), &env); err != nil {
					t.Fatalf("line %d does not parse as JSON: %v\n%s", i+1, err, line)
				}
				if env.Schema != "glci.v1" {
					t.Errorf("line %d carries schema %q, want glci.v1 on every line", i+1, env.Schema)
				}
				if env.Event == "check_result" {
					t.Errorf("line %d is check_result; list runs no checks (SPEC §4.6, ADR-0100)", i+1)
				}
				if strings.Contains(string(env.Data), "null") {
					t.Errorf("line %d carries null: %s; an empty list is []", i+1, env.Data)
				}
				names = append(names, env.Event)
			}

			if tt.events != nil {
				if !slices.Equal(names, tt.events) {
					t.Errorf("events = %v, want %v", names, tt.events)
				}

				return
			}
			if len(lines) != len(tt.want) {
				t.Fatalf("stream holds %d lines, want %d:\n%s", len(lines), len(tt.want), got.stdout)
			}
			for i, line := range lines {
				if got, want := normalise(line, path), tt.want[i]; got != want {
					t.Errorf("line %d =\n%s\nwant\n%s", i+1, got, want)
				}
			}
		})
	}
}

func TestListRefusesWhatItDoesNotHonour(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		extra  []string
		stderr string
	}{
		{
			name:   "a filter",
			extra:  []string{"--stage", "build"},
			stderr: "glci: flag --stage is not implemented in this release\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, okConfig)

			got := runCLI(t, listArgs(path, tt.extra...))

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3", got.code)
			}
			if got.stderr != tt.stderr {
				t.Errorf("stderr = %q, want %q", got.stderr, tt.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing; the run never started", got.stdout)
			}
		})
	}
}

func TestListRefusesPositionalArguments(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, okConfig)

	got := runCLI(t, listArgs(path, "build"))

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
