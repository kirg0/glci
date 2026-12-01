package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/tui/tree"
)

const treeNeedsConfig = "stages: [build, test, deploy]\n" +
	"compile:\n  stage: build\n  script: [make]\n" +
	"docs:\n  stage: build\n  script: [make docs]\n" +
	"unit:\n  stage: test\n  needs: [compile]\n  script: [make test]\n" +
	"ship:\n  stage: deploy\n  needs: [unit, docs]\n  script: [make ship]\n"

func resolvedOf(t *testing.T, args []string) events.PipelineResolved {
	t.Helper()

	got := runCLI(t, append(args, "--output", "json"))
	if got.code != 0 {
		t.Fatalf("json run: exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("stream line %q is not JSON: %v", line, err)
		}
		if env.Event != "pipeline_resolved" {
			continue
		}
		var r events.PipelineResolved
		if err := json.Unmarshal(env.Data, &r); err != nil {
			t.Fatalf("pipeline_resolved data: %v", err)
		}

		return r
	}
	t.Fatalf("the stream holds no pipeline_resolved:\n%s", got.stdout)

	return events.PipelineResolved{}
}

func treePartOf(t *testing.T, stdout string) string {
	t.Helper()

	head, _, ok := strings.Cut(stdout, "Configuration\n")
	if !ok {
		t.Fatalf("stdout has no checklist after the tree:\n%s", stdout)
	}

	return strings.TrimSuffix(head, "\n")
}

func TestTreeViewStagesIsTheDefault(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	unset := runCLI(t, treeArgs(dir, "--output", "plain"))
	explicit := runCLI(t, treeArgs(dir, "--output", "plain", "--tree-view", "stages"))

	for name, got := range map[string]cliRun{"unset": unset, "stages": explicit} {
		if got.code != 0 {
			t.Fatalf("%s: exit code = %d, want 0\nstderr: %s", name, got.code, got.stderr)
		}
		checkTreeChecklist(t, splitTreeOutput(t, got.stdout, treeGlyphs))
	}
	if diff := cmp.Diff(unset.stdout, explicit.stdout); diff != "" {
		t.Errorf("--tree-view stages differs from no flag at width 120 (-unset +stages):\n%s", diff)
	}
}

func TestTreeViewGraphDrawsTheNeedsGraph(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeNeedsConfig})
	r := resolvedOf(t, treeArgs(dir))

	tests := []struct {
		name    string
		extra   []string
		letters bool
	}{
		{name: "glyphs", extra: []string{"--output", "plain"}},
		{name: "letters under --no-color", extra: []string{"--output", "plain", "--no-color"}, letters: true},
	}

	stages := runCLI(t, treeArgs(dir, "--output", "plain"))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			want := tree.RenderGraph(r, tc.letters)
			if want == "" {
				t.Fatal("the control RenderGraph is empty")
			}
			got := runCLI(t, treeArgs(dir, append(tc.extra, "--tree-view", "graph")...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			checkTreeChecklist(t, splitTreeOutput(t, got.stdout, want))
			if tc.letters {
				for i := range len(got.stdout) {
					if got.stdout[i] >= 0x80 || got.stdout[i] == 0x1b {
						t.Errorf("byte %#x at offset %d; NO_COLOR graph is plain ASCII", got.stdout[i], i)

						break
					}
				}
			}
			if !tc.letters && treePartOf(t, stages.stdout) == treePartOf(t, got.stdout) {
				t.Error("--tree-view graph drew what the stage view draws; the control shows no effect of the flag")
			}
		})
	}
}

func TestTreeViewGraphDrawsHiddenJobsAfterTheGraph(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"tpl.yml": tplMixed})
	args := templateArgs("tree", dir, "tpl.yml", "--as-template", "--output", "plain")
	stages := runCLI(t, args)
	graph := runCLI(t, append(args, "--tree-view", "graph"))
	if stages.code != 0 || graph.code != 0 {
		t.Fatalf("exit codes = %d, %d, want 0\nstderr: %q, %q", stages.code, graph.code, stages.stderr, graph.stderr)
	}

	stagesTree := treePartOf(t, stages.stdout)
	bands := strings.Split(strings.TrimSuffix(stagesTree, "\n"), "\n\n")
	hiddenBand := bands[len(bands)-1]
	if !strings.Contains(hiddenBand, ".a") || !strings.Contains(hiddenBand, ".b") {
		t.Fatalf("the control stage view holds no hidden band:\n%s", stagesTree)
	}

	r := resolvedOf(t, args[:len(args)-2])
	graphTree := treePartOf(t, graph.stdout)
	if !strings.HasPrefix(graphTree, tree.RenderGraph(r, false)) {
		t.Errorf("the graph view does not open with RenderGraph:\n%s", graphTree)
	}
	if !strings.HasSuffix(strings.TrimSuffix(graphTree, "\n"), hiddenBand) {
		t.Errorf("the graph view does not end with the hidden row (want suffix):\n%s\ngot:\n%s", hiddenBand, graphTree)
	}
}

func TestTreeViewRefusesAnUnknownValue(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	ref := runCLI(t, treeArgs(dir, "--output", "yaml"))
	if ref.code == 0 {
		t.Fatal("the control --output yaml succeeded")
	}

	for _, value := range []string{"bogus", "Graph", "tree"} {
		for _, output := range []string{"plain", "json"} {
			got := runCLI(t, treeArgs(dir, "--output", output, "--tree-view", value))
			if got.code != ref.code {
				t.Errorf("--tree-view %s --output %s: exit code = %d, want %d as for an invalid --output", value, output, got.code, ref.code)
			}
			if want := "glci: invalid value \"" + value + "\" for --tree-view: one of stages, graph\n"; got.stderr != want {
				t.Errorf("--tree-view %s --output %s: stderr = %q, want %q", value, output, got.stderr, want)
			}
			if got.stdout != "" {
				t.Errorf("--tree-view %s --output %s: stdout = %q, want nothing; the run never started", value, output, got.stdout)
			}
		}
	}
}

func TestTreeViewJSONDrawsNoTree(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeNeedsConfig})
	for _, view := range []string{"stages", "graph"} {
		got := runCLI(t, treeArgs(dir, "--output", "json", "--tree-view", view))
		if got.code != 0 {
			t.Fatalf("%s: exit code = %d, want 0\nstderr: %s", view, got.code, got.stderr)
		}
		if !strings.Contains(got.stdout, `"event":"pipeline_resolved"`) {
			t.Fatalf("%s: the stream holds no pipeline_resolved, so the absence of a drawing proves nothing", view)
		}
		for i, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
			if !json.Valid([]byte(line)) {
				t.Errorf("%s: stdout line %d is not JSON: %q", view, i+1, line)
			}
		}
	}
}

func TestEveryCommandRefusesAnUnknownTreeView(t *testing.T) {
	t.Parallel()

	commands := append(commandsWithoutChecks(), diffCommand(), includesPinCommand(),
		failOnCommand{name: "tree", args: func(dir string) []string { return treeArgs(dir) }},
		failOnCommand{name: "check", args: func(dir string) []string { return []string{"check", "-C", dir, "--no-git"} }},
		failOnCommand{name: "matrix", args: func(dir string) []string { return []string{"matrix", "-C", dir, "--no-git"} }},
	)
	for _, c := range commands {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, append(c.args(failOnDir(t)), "--tree-view", "bogus"))
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3", got.code)
			}
			if want := "glci: invalid value \"bogus\" for --tree-view: one of stages, graph\n"; got.stderr != want {
				t.Errorf("stderr = %q, want %q", got.stderr, want)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing", got.stdout)
			}
		})
	}
}

func TestLintAcceptsTreeViewWithoutEffect(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
	args := []string{"lint", "-C", dir, "--no-git"}
	plain := runCLI(t, args)
	for _, view := range []string{"graph", "stages"} {
		got := runCLI(t, append(args, "--tree-view", view))
		if got.code != plain.code || got.stdout != plain.stdout || got.stderr != plain.stderr {
			t.Errorf("lint --tree-view %s differs from plain lint:\ncode %d vs %d\nstdout %q vs %q\nstderr %q vs %q",
				view, got.code, plain.code, got.stdout, plain.stdout, got.stderr, plain.stderr)
		}
	}
	if plain.stdout == "" {
		t.Error("plain lint printed nothing; the comparison proves little")
	}
}
