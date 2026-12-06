package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

const okConfig = "stages:\n  - build\n  - test\nbuild:\n  stage: build\n  script:\n    - make\ntest:\n  stage: test\n  script:\n    - make test\n"

const brokenConfig = "stages: [build\nbuild:\n"

func TestLintExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		config     string
		missing    bool
		code       int
		stdout     string
		stderrHas  string
		stderrNone bool
	}{
		{
			name:       "a configuration that resolves",
			config:     okConfig,
			code:       0,
			stdout:     "glci: success\n",
			stderrNone: true,
		},
		{
			name:      "a configuration that does not parse",
			config:    brokenConfig,
			code:      2,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "cfg.yaml: YAML syntax error",
		},
		{
			name:      "a file that is not there",
			missing:   true,
			code:      3,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "cfg.file: cannot read the configuration",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			if !tt.missing {
				writeFile(t, path, tt.config)
			}

			got := runCLI(t, []string{"lint", "-f", path})

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			if got.stdout != tt.stdout {
				t.Errorf("stdout = %q, want %q", got.stdout, tt.stdout)
			}
			if tt.stderrNone && got.stderr != "" {
				t.Errorf("stderr = %q, want nothing", got.stderr)
			}
			if tt.stderrHas != "" && !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
			}
			if tt.stderrHas != "" && !strings.HasPrefix(got.stderr, "glci: ") {
				t.Errorf("stderr = %q, want every line to carry the program name", got.stderr)
			}
		})
	}
}

func TestLintJSONStreamIsTheContract(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		want   []string
	}{
		{
			name:   "a configuration that resolves",
			config: okConfig,
			want: []string{
				`{"schema":"glci.v1","event":"run_started","ts":"TS","data":{"version":"VERSION","command":"lint","profile":"default","config_hash":"HASH"}}`,
				`{"schema":"glci.v1","event":"pipeline_finished","ts":"TS","data":{"status":"success","exit_code":0,"duration_ms":0,"counters":{"errors":0,"warnings":0}}}`,
			},
		},
		{
			name:   "a configuration that does not parse",
			config: brokenConfig,
			want: []string{
				`{"schema":"glci.v1","event":"run_started","ts":"TS","data":{"version":"VERSION","command":"lint","profile":"default","config_hash":"HASH"}}`,
				`{"schema":"glci.v1","event":"error","ts":"TS","data":{"code":"cfg.yaml","message":"YAML syntax error: ',' or ']' must be specified","severity":"block","pos":{"file":"FILE","line":2,"col":1}}}`,
				`{"schema":"glci.v1","event":"pipeline_finished","ts":"TS","data":{"status":"failed","exit_code":2,"duration_ms":0,"counters":{"errors":1,"warnings":0}}}`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, tt.config)

			got := runCLI(t, []string{"lint", "-f", path, "--output", "json"})

			if got.stderr != "" {
				t.Errorf("stderr = %q, want nothing structured beside the stream (SPEC §16.1)", got.stderr)
			}

			lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
			if len(lines) != len(tt.want) {
				t.Fatalf("stream holds %d lines, want %d:\n%s", len(lines), len(tt.want), got.stdout)
			}
			for i, line := range lines {
				var into map[string]any
				if err := json.Unmarshal([]byte(line), &into); err != nil {
					t.Fatalf("line %d does not parse as JSON: %v", i+1, err)
				}
				if got, want := normalise(line, path), tt.want[i]; got != want {
					t.Errorf("line %d =\n%s\nwant\n%s", i+1, got, want)
				}
			}
		})
	}
}

func TestLintRefusesAnOutputFormItDoesNotHave(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		value  string
		stderr string
	}{
		{
			name:   "a form that is not a form",
			value:  "yaml",
			stderr: "glci: invalid value \"yaml\" for --output: one of tui, pretty, plain, json, json-brief\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, okConfig)

			got := runCLI(t, []string{"lint", "-f", path, "--output", tt.value})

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

func TestLintStillRefusesAFlagItDoesNotHonour(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, okConfig)

	got := runCLI(t, []string{"lint", "-f", path, "--privileged"})

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if want := "glci: flag --privileged is not implemented in this release\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
}

func TestLintRefusesPositionalArguments(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, okConfig)

	got := runCLI(t, []string{"lint", "-f", path, "build"})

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

func TestLintReadsTheConfigurationFromTheProjectRoot(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), okConfig)

	got := runCLI(t, []string{"lint", "-C", dir})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if want := "glci: success\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
}

func TestLintReportsAProjectRootThatIsNotThere(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(testfs.TempDir(t), "nosuch")

	got := runCLI(t, []string{"lint", "-C", missing})

	if got.code != 3 {
		t.Fatalf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "cannot use the project root") {
		t.Errorf("stderr = %q, want it to say the project root cannot be used", got.stderr)
	}
	if !strings.Contains(got.stderr, "no such directory") {
		t.Errorf("stderr = %q, want it to say why", got.stderr)
	}
	if want := "glci: failed, errors 1\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q; the run reports itself even when it got nowhere", got.stdout, want)
	}
}

func TestLintFetchesLocalIncludes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		include   string
		code      int
		stderrHas string
	}{
		{
			name:    "an include that is there",
			include: "include: /ci/a.yml\n",
			code:    0,
		},
		{
			name:      "an include that is not there",
			include:   "include: /ci/nosuch.yml\n",
			code:      2,
			stderrHas: `inc.local: local file "ci/nosuch.yml" does not exist`,
		},
		{
			name:      "an include that walks out of the repository",
			include:   "include: ../outside.yml\n",
			code:      2,
			stderrHas: "escapes the repository root",
		},
		{
			name:      "a form this release does not fetch",
			include:   "include:\n  - project: zzz/group\n    file: /ci.yml\n",
			code:      0,
			stderrHas: "inc.skipped",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			root := filepath.Join(dir, "repo")
			if err := os.MkdirAll(filepath.Join(root, "ci"), 0o777); err != nil {
				t.Fatalf("creating the repository: %v", err)
			}
			writeFile(t, filepath.Join(dir, "outside.yml"), okConfig)
			writeFile(t, filepath.Join(root, "ci", "a.yml"), "extra:\n  stage: test\n  script:\n    - make extra\n")
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), tt.include+okConfig)

			got := runCLI(t, []string{"lint", "-C", root})

			if got.code != tt.code {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			if tt.stderrHas != "" && !strings.Contains(got.stderr, tt.stderrHas) {
				t.Errorf("stderr = %q, want it to contain %q", got.stderr, tt.stderrHas)
			}
		})
	}
}

func normalise(line, path string) string {
	quoted, err := json.Marshal(path)
	if err != nil {
		return line
	}
	line = strings.ReplaceAll(line, string(quoted[1:len(quoted)-1]), "FILE")
	line = tsRe.ReplaceAllString(line, `"ts":"TS"`)
	line = versionRe.ReplaceAllString(line, `"version":"VERSION"`)
	line = hashRe.ReplaceAllString(line, `"config_hash":"HASH"`)

	return durationRe.ReplaceAllString(line, `"duration_ms":0`)
}

var (
	tsRe       = regexp.MustCompile(`"ts":"[^"]*"`)
	versionRe  = regexp.MustCompile(`"version":"[^"]*"`)
	hashRe     = regexp.MustCompile(`"config_hash":"[^"]*"`)
	durationRe = regexp.MustCompile(`"duration_ms":[0-9]+`)
)

func writeFile(t *testing.T, path, src string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
