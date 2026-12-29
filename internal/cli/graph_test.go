package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const graphGoldenDir = "../../testdata/graph/cli"

const graphConfig = "stages: [build, test, deploy]\n" +
	"compile:\n  stage: build\n  script: [make]\n" +
	"lint:\n  stage: build\n  script: [make lint]\n" +
	"unit:\n  stage: test\n  needs: [compile]\n  script: [make test]\n" +
	"e2e:\n  stage: test\n  script: [make e2e]\n" +
	"prod:\n  stage: deploy\n  script: [make deploy]\n"

const graphAllExcludedConfig = "a:\n  script: [make]\n  rules:\n    - when: never\n"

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
		{name: "stages_and_needs.txt", why: "the same pipeline as the text list", config: graphConfig, format: "ascii"},
		{name: "not_created.dot", why: "workflow:rules create no pipeline: the empty graph and code 0", config: notCreatedConfig, format: "dot"},
		{name: "not_created.mmd", why: "the empty graph as Mermaid", config: notCreatedConfig, format: "mermaid"},
		{name: "not_created.txt", why: "the empty graph as text is a line, not an empty document", config: notCreatedConfig, format: "ascii"},
		{name: "all_excluded.txt", why: "a pipeline that is created with every job excluded", config: graphAllExcludedConfig, format: "ascii"},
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
		for _, format := range []string{"dot", "mermaid", "ascii"} {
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
			stderr: "glci: flag --format is required: one of dot, mermaid, ascii\n",
		},
		{
			name:   "an empty format",
			why:    "--format= is the same as no format",
			extra:  []string{"--format="},
			stderr: "glci: flag --format is required: one of dot, mermaid, ascii\n",
		},
		{
			name:   "svg",
			why:    "a value SPEC §4.2.1 does not name",
			extra:  []string{"--format", "svg"},
			stderr: "glci: invalid value \"svg\" for --format: one of dot, mermaid, ascii\n",
		},
		{
			name:   "no format under the JSON stream",
			why:    "the stream does not replace the document, so --format stays required and no file is opened",
			extra:  []string{"--output", "json", "--json", "JSONFILE"},
			stderr: "glci: flag --format is required: one of dot, mermaid, ascii\n",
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

func TestGraphWritesTheStreamBesideTheDocument(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"dot", "mermaid", "ascii"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			path := filepath.Join(dir, "ci.yml")
			writeFile(t, path, listConfig)
			file := filepath.Join(dir, "stream.ndjson")

			plain := runCLI(t, graphArgs(path, "--format", format, "--json", file))
			stream := runCLI(t, graphArgs(path, "--format", format, "--output", "json"))
			list := runCLI(t, listArgs(path, "--output", "json"))
			if plain.code != 0 || stream.code != 0 || list.code != 0 {
				t.Fatalf("exit codes = %d, %d, %d, want 0\nstderr: %s", plain.code, stream.code, list.code, stream.stderr)
			}

			if stream.stdout == "" || stream.stdout != plain.stdout {
				t.Errorf("stdout under --output json is not the document of a plain run (-plain +json):\n%s", cmp.Diff(plain.stdout, stream.stdout))
			}
			if diff := cmp.Diff(normaliseGoldenStream(t, stream.stderr, dir), normaliseGoldenStream(t, readStreamFile(t, file), dir)); diff != "" {
				t.Errorf("the --json file differs from the stream on stderr (-stderr +file):\n%s", diff)
			}

			var names []string
			for _, ev := range eventsOf(t, stream.stderr) {
				if ev.Event != "error" {
					names = append(names, ev.Event)
				}
			}
			if diff := cmp.Diff([]string{"run_started", "pipeline_resolved", "pipeline_finished"}, names); diff != "" {
				t.Errorf("events of the stream, error aside (-want +got):\n%s", diff)
			}
			want := eventData[map[string]any](t, list.stdout, "pipeline_resolved")
			if diff := cmp.Diff(want, eventData[map[string]any](t, stream.stderr, "pipeline_resolved")); diff != "" {
				t.Errorf("pipeline_resolved of graph against the one of list (-list +graph):\n%s", diff)
			}
			if diff := cmp.Diff(finishedCounters(t, list.stdout), finishedCounters(t, stream.stderr)); diff != "" {
				t.Errorf("counters of graph against the ones of list (-list +graph):\n%s", diff)
			}
		})
	}
}

func TestGraphPlainPrintsNoJobListing(t *testing.T) {
	t.Parallel()

	const reason = "glci: workflow:rules created no pipeline for this profile\n"
	for _, tt := range []struct {
		name, config string
		says         bool
	}{
		{name: "created", config: graphConfig},
		{name: "all excluded", config: graphAllExcludedConfig},
		{name: "not created", config: notCreatedConfig, says: true},
	} {
		for _, form := range []string{"plain", "pretty", "tui"} {
			t.Run(tt.name+"/"+form, func(t *testing.T) {
				t.Parallel()

				path := filepath.Join(testfs.TempDir(t), "ci.yml")
				writeFile(t, path, tt.config)

				got := runCLI(t, graphArgs(path, "--format", "ascii", "--output", form))
				if got.code != 0 {
					t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
				}
				if strings.Contains(got.stderr, "on_success") {
					t.Errorf("stderr holds the job listing of list:\n%s", got.stderr)
				}
				if said := strings.Contains(got.stderr, reason); said != tt.says {
					t.Errorf("stderr names the workflow:rules reason: %v, want %v\n%s", said, tt.says, got.stderr)
				}
			})
		}
	}
}

func TestGraphStreamOfAFailedResolveHoldsNoPipeline(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, cycleConfig)

	got := runCLI(t, graphArgs(path, "--format", "ascii", "--output", "json"))
	if got.code != 2 || got.stdout != "" {
		t.Errorf("code %d, stdout %q; want 2 and nothing", got.code, got.stdout)
	}
	for _, ev := range eventsOf(t, got.stderr) {
		if ev.Event == "pipeline_resolved" {
			t.Errorf("the stream holds pipeline_resolved under a blocking diagnostic:\n%s", got.stderr)
		}
	}
}
