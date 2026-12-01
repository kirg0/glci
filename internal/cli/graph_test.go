package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

const graphGoldenDir = "../../testdata/graph/cli"

const graphConfig = "stages: [build, test, deploy]\n" +
	"compile:\n  stage: build\n  script: [make]\n" +
	"lint:\n  stage: build\n  script: [make lint]\n" +
	"unit:\n  stage: test\n  needs: [compile]\n  script: [make test]\n" +
	"e2e:\n  stage: test\n  script: [make e2e]\n" +
	"prod:\n  stage: deploy\n  script: [make deploy]\n"

const graphUndefinedNeedConfig = "a:\n  script: [make]\n  needs: [nosuch]\n"

func graphArgs(path string, extra ...string) []string {
	args := append([]string{"graph", "-f", path}, listProfile...)

	return append(args, extra...)
}

type graphGolden struct {
	name   string
	why    string
	config string
	format string
}

func graphGoldens() []graphGolden {
	return []graphGolden{
		{name: "stages_and_needs.dot", why: "three stages, a DAG need and stage edges reduced, as DOT", config: graphConfig, format: "dot"},
		{name: "stages_and_needs.mmd", why: "the same pipeline as Mermaid", config: graphConfig, format: "mermaid"},
		{name: "not_created.dot", why: "workflow:rules create no pipeline: the empty graph and code 0", config: notCreatedConfig, format: "dot"},
		{name: "not_created.mmd", why: "the empty graph as Mermaid", config: notCreatedConfig, format: "mermaid"},
	}
}

func TestGraphPrintsTheGraphToStdout(t *testing.T) {
	t.Parallel()

	for _, row := range graphGoldens() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, row.config)

			first := runCLI(t, graphArgs(path, "--format", row.format))
			if first.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", first.code, first.stdout, first.stderr)
			}
			second := runCLI(t, graphArgs(path, "--format", row.format))
			if diff := cmp.Diff(first.stdout, second.stdout); diff != "" {
				t.Errorf("two runs over the same input differ (-first +second):\n%s", diff)
			}
			if strings.Contains(first.stdout, "glci:") {
				t.Errorf("stdout carries a line of the event stream; it is the graph only (ADR-0124):\n%s", first.stdout)
			}
			if !strings.Contains(first.stderr, "glci: success") {
				t.Errorf("stderr = %q, want the summary of the run there", first.stderr)
			}

			golden := filepath.Join(filepath.FromSlash(graphGoldenDir), row.name)
			if *update {
				if err := os.WriteFile(golden, []byte(first.stdout), 0o644); err != nil {
					t.Fatalf("writing the golden: %v", err)
				}

				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestGraphPrintsTheGraphToStdout -update`", err)
			}
			if diff := cmp.Diff(string(want), first.stdout); diff != "" {
				t.Errorf("stdout (-golden +got):\n%s\nthe row is for: %s", diff, row.why)
			}
		})
	}
}

func TestEveryGraphGoldenIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table []string
	for _, row := range graphGoldens() {
		table = append(table, row.name)
	}
	slices.Sort(table)

	entries, err := os.ReadDir(filepath.FromSlash(graphGoldenDir))
	if err != nil {
		t.Fatalf("reading %s: %v", graphGoldenDir, err)
	}
	var disk []string
	for _, e := range entries {
		disk = append(disk, e.Name())
	}
	slices.Sort(disk)

	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("goldens the table asks for against %s (-table +disk):\n%s", graphGoldenDir, diff)
	}
}

func TestGraphExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		config    string
		missing   bool
		code      int
		stderrHas string
	}{
		{name: "a cycle of needs fails phase 12 and prints no graph", config: cycleConfig, code: 2, stderrHas: "cfg.needs: "},
		{name: "a need on a job that does not exist", config: graphUndefinedNeedConfig, code: 2, stderrHas: "cfg.needs: "},
		{name: "a configuration that does not parse", config: brokenConfig, code: 2, stderrHas: "cfg.yaml: YAML syntax error"},
		{name: "a file that is not there", missing: true, code: 3, stderrHas: "cfg.file: cannot read the configuration"},
	}

	allowed := commandCodes(t, "graph")
	for _, tt := range tests {
		for _, format := range []string{"dot", "mermaid"} {
			t.Run(tt.name+"/"+format, func(t *testing.T) {
				t.Parallel()

				if !slices.Contains(allowed, tt.code) {
					t.Fatalf("the row expects code %d, which SPEC §4.6 does not allow graph (%v)", tt.code, allowed)
				}

				path := filepath.Join(testfs.TempDir(t), "ci.yml")
				if !tt.missing {
					writeFile(t, path, tt.config)
				}

				got := runCLI(t, graphArgs(path, "--format", format))

				if got.code != tt.code {
					t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
				}
				if got.stdout != "" {
					t.Errorf("stdout = %q, want nothing; a run that failed prints no graph", got.stdout)
				}
				if !strings.Contains(got.stderr, tt.stderrHas) {
					t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
				}
			})
		}
	}
}

func TestGraphRefusesBeforeTheResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		extra  []string
		stderr string
	}{
		{
			name:   "no format",
			why:    "graph has no default form",
			stderr: "glci: flag --format is required: one of dot, mermaid\n",
		},
		{
			name:   "an empty format",
			why:    "--format= is the same as no format",
			extra:  []string{"--format="},
			stderr: "glci: flag --format is required: one of dot, mermaid\n",
		},
		{
			name:   "ascii",
			why:    "SPEC §4.2.1 names ascii; this release does not draw it",
			extra:  []string{"--format", "ascii"},
			stderr: "glci: --format \"ascii\" is not implemented in this release\n",
		},
		{
			name:   "svg",
			why:    "a value SPEC §4.2.1 does not name",
			extra:  []string{"--format", "svg"},
			stderr: "glci: invalid value \"svg\" for --format: one of dot, mermaid\n",
		},
		{
			name:   "the JSON stream on stdout",
			why:    "stdout is the graph; a stream there would mix two documents",
			extra:  []string{"--format", "dot", "--output", "json"},
			stderr: "glci: --output \"json\" is not implemented in this release\n",
		},
		{
			name:   "the JSON stream to a file",
			why:    "graph writes no glci.v1 stream in this release",
			extra:  []string{"--format", "mermaid", "--json", "JSONFILE"},
			stderr: "glci: flag --json is not implemented in this release\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			path := filepath.Join(dir, "ci.yml")
			writeFile(t, path, brokenConfig)
			jsonFile := filepath.Join(dir, "stream.ndjson")
			extra := slices.Clone(tt.extra)
			for i, a := range extra {
				if a == "JSONFILE" {
					extra[i] = jsonFile
				}
			}

			got := runCLI(t, graphArgs(path, extra...))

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
