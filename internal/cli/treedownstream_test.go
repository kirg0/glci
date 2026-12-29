package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
)

var treeDownstreamFiles = map[string]string{
	".gitlab-ci.yml": "stages: [test]\ndown:\n  stage: test\n  trigger:\n    include: child.yml\n",
	"child.yml":      "stages: [one]\na:\n  stage: one\n  script: [x]\n",
}

const (
	treeDownstreamBlockGlyphs = "child pipelines, not run:\n  ▸ down: child pipeline of local child.yml: 1 job in 1 stage, not run"
	treeDownstreamBlockLetter = "child pipelines, not run:\n  > down: child pipeline of local child.yml: 1 job in 1 stage, not run"
)

func checkTreeDownstreamPlacement(t *testing.T, stdout, block string) {
	t.Helper()

	at := strings.Index(stdout, block)
	if at < 0 {
		t.Fatalf("stdout lacks the block %q:\n%s", block, stdout)
	}
	if strings.Count(stdout, "child pipelines, not run:") != 1 {
		t.Errorf("the block is printed more than once:\n%s", stdout)
	}
	diagram := strings.Index(stdout, "down")
	if diagram < 0 || diagram > at {
		t.Errorf("the block does not come under the diagram (diagram at %d, block at %d):\n%s", diagram, at, stdout)
	}
	checklist := strings.Index(stdout, "Configuration\n")
	if checklist < at+len(block) {
		t.Errorf("the checklist (at %d) does not come after the block (ends at %d):\n%s", checklist, at+len(block), stdout)
	}
}

func TestTreePlainDrawsTheChildPipelinesBlock(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		extra []string
		block string
		why   string
	}{
		{name: "stages", extra: []string{"--output", "plain"}, block: treeDownstreamBlockGlyphs, why: "SPEC §13.4 the child is a branch of the tree marked as not run"},
		{name: "graph", extra: []string{"--output", "plain", "--tree-view", "graph"}, block: treeDownstreamBlockGlyphs, why: "the needs view draws the same block"},
		{name: "stages in letters", extra: []string{"--output", "plain", "--no-color"}, block: treeDownstreamBlockLetter, why: "SPEC §8.2 letters are ASCII"},
		{name: "graph in letters", extra: []string{"--output", "plain", "--tree-view", "graph", "--no-color"}, block: treeDownstreamBlockLetter, why: "SPEC §8.2 letters are ASCII"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, treeDownstreamFiles)
			got := runCLI(t, treeArgs(dir, tc.extra...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			checkTreeDownstreamPlacement(t, got.stdout, tc.block)
			if strings.ContainsRune(got.stdout, 0x1b) || strings.ContainsRune(got.stderr, 0x1b) {
				t.Errorf("plain output carries an escape (ADR-0221):\n%q", got.stdout)
			}
			if strings.Contains(tc.name, "letters") {
				for i := range len(got.stdout) {
					if got.stdout[i] >= utf8.RuneSelf {
						t.Errorf("stdout holds byte %#x at offset %d; under NO_COLOR the output is ASCII", got.stdout[i], i)

						break
					}
				}
			}

			again := runCLI(t, treeArgs(dir, tc.extra...))
			if diff := cmp.Diff(got.stdout, again.stdout); diff != "" {
				t.Errorf("two runs differ (-first +second):\n%s", diff)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}

func TestTreePlainDrawsNoBlockWithoutAChild(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, treeArgs(dir, "--output", "plain"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, "compile") {
		t.Fatalf("the control run draws no diagram:\n%s", got.stdout)
	}
	if strings.Contains(got.stdout, "child pipelines") {
		t.Errorf("a pipeline without a trigger job prints the block:\n%s", got.stdout)
	}
	withChild := runCLI(t, treeArgs(treeDir(t, treeDownstreamFiles), "--output", "plain"))
	if !strings.Contains(withChild.stdout, "child pipelines, not run:") {
		t.Errorf("the control with a child lacks the block:\n%s", withChild.stdout)
	}
}

func TestTreeAndListJSONCarryTheDownstream(t *testing.T) {
	t.Parallel()

	const pipelineLine = `{"schema":"glci.v1","event":"pipeline_resolved","ts":"TS","data":{"created":true,"stages":[".pre","test",".post"],"jobs":[` +
		`{"name":"down","stage":"test","when":"on_success","included":true,"bridge":true,"needs":[],"scheduling_type":"stage","allow_failure":false,` +
		`"rule_decision":{"kind":"default","matched":true,"index":-1},` +
		`"downstream":{"summary":"child pipeline of local child.yml: 1 job in 1 stage, not run","pipeline":{"created":true,"stages":[".pre","one",".post"],"jobs":[` +
		`{"name":"a","stage":"one","when":"on_success","included":true,"bridge":false,"needs":[],"scheduling_type":"stage","allow_failure":false,` +
		`"rule_decision":{"kind":"default","matched":true,"index":-1}}]}}}]}}`

	for _, command := range []string{"tree", "list"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, treeDownstreamFiles)
			args := []string{command, "-C", dir}
			args = append(args, listProfile...)
			got := runCLI(t, append(args, "--output", "json"))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			if strings.Contains(got.stdout, "child pipelines") {
				t.Errorf("the JSON stream holds the drawing:\n%s", got.stdout)
			}

			var line string
			for _, l := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
				if strings.Contains(l, `"event":"pipeline_resolved"`) {
					line = l
				}
			}
			if line == "" {
				t.Fatalf("the stream holds no pipeline_resolved:\n%s", got.stdout)
			}
			var env struct {
				TS string `json:"ts"`
			}
			if err := json.Unmarshal([]byte(line), &env); err != nil {
				t.Fatalf("pipeline_resolved is not JSON: %v", err)
			}
			if diff := cmp.Diff(pipelineLine, strings.Replace(line, `"ts":"`+env.TS+`"`, `"ts":"TS"`, 1)); diff != "" {
				t.Errorf("pipeline_resolved (-want +got):\n%s", diff)
			}
		})
	}
}
