package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

func TestTreeOnATerminalOpensTheTreeScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		config string
		code   int
	}{
		{name: "resolves", why: "control: a pipeline with jobs", config: treeConfig, code: 0},
		{name: "every job excluded", why: "SPEC §4.6: pipe.empty is a block failure", config: treeAllExcludedConfig, code: 4},
		{name: "workflow creates no pipeline", why: "SPEC §4.6: pipe.empty is a block failure", config: notCreatedConfig, code: 4},
		{name: "broken YAML", why: "SPEC §4.3: a resolve error is code 2", config: brokenConfig, code: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tt.config})
			control := runCLI(t, treeArgs(dir, "--output", "plain"))
			if control.code != tt.code {
				t.Fatalf("why: %s\ncontrol: --output plain exit code = %d, want %d\nstderr: %s", tt.why, control.code, tt.code, control.stderr)
			}

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, treeArgs(dir), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("why: %s\nthe runner was called %d times, want 1\nstdout: %q\nstderr: %q", tt.why, rec.calls, got.stdout, got.stderr)
			}
			if rec.opts.Start != tui.ScreenTree {
				t.Errorf("Start = %d, want %d", rec.opts.Start, tui.ScreenTree)
			}
			if rec.opts.TreeGraph {
				t.Error("TreeGraph = true without --tree-view, want the stages view")
			}
			if got.code != tt.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tt.why, got.code, tt.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: nothing is repeated on stdout after the screen\nstdout = %q", got.stdout)
			}
			if !rec.closed || !slices.Contains(typesOf(rec.got), "pipeline_finished") {
				t.Errorf("why: the screen learns the end from pipeline_finished\nclosed = %v, events = %v", rec.closed, typesOf(rec.got))
			}
		})
	}
}

// The screen drops its hidden row on pipeline_resolved, so the hidden jobs have to come after it
func TestTreeScreenStreamListsHiddenJobsAfterThePipeline(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": ".zzz-hidden:\n  script: [x]\n" + treeConfig})
	rec := &screenRecorder{drain: true}
	if got := runCLIWithScreen(t, treeArgs(dir, "--as-template"), true, rec.run); got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}

	var order []string
	for _, ev := range rec.got {
		switch d := ev.Data.(type) {
		case events.PipelineResolved:
			order = append(order, "pipeline_resolved")
		case events.HiddenJobListed:
			order = append(order, "hidden_job_listed "+d.Name)
		}
	}
	if diff := cmp.Diff([]string{"pipeline_resolved", "hidden_job_listed .zzz-hidden"}, order); diff != "" {
		t.Errorf("events on the channel (-want +got):\n%s", diff)
	}
}

func TestTreeTUIOffTerminalOrExplainIsPlain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		terminal bool
	}{
		{name: "off a terminal"},
		{name: "--explain on a terminal", args: []string{"--explain"}, terminal: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			plain := runCLIWithScreen(t, treeArgs(dir, append(slices.Clone(tt.args), "--output", "plain")...), tt.terminal, refuseScreen(t))
			if !strings.Contains(plain.stdout, "compile") {
				t.Fatalf("control with --output plain draws no tree: %q", plain.stdout)
			}
			got := runCLIWithScreen(t, treeArgs(dir, append(slices.Clone(tt.args), "--output", "tui")...), tt.terminal, refuseScreen(t))
			if got.code != plain.code {
				t.Errorf("exit code = %d, want %d\nstderr: %s", got.code, plain.code, got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("stdout (-plain +tui):\n%s", diff)
			}
			if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
				t.Errorf("stderr (-plain +tui):\n%s", diff)
			}
		})
	}
}

func TestTreeTUITreeViewSetsTheStartingView(t *testing.T) {
	t.Parallel()

	for view, graph := range map[string]bool{"graph": true, "stages": false} {
		t.Run(view, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			rec := &screenRecorder{drain: true}
			if got := runCLIWithScreen(t, treeArgs(dir, "--tree-view", view), true, rec.run); got.code != 0 || rec.calls != 1 {
				t.Fatalf("code %d, calls %d\nstderr: %s", got.code, rec.calls, got.stderr)
			}
			if rec.opts.TreeGraph != graph {
				t.Errorf("TreeGraph = %v, want %v", rec.opts.TreeGraph, graph)
			}
		})
	}

	t.Run("unknown value", func(t *testing.T) {
		t.Parallel()

		dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
		got := runCLIWithScreen(t, treeArgs(dir, "--tree-view", "zzz"), true, refuseScreen(t))
		if got.code != 3 {
			t.Errorf("why: SPEC §4.3: a bad flag value is a usage error\nexit code = %d, want 3", got.code)
		}
		if want := `invalid value "zzz" for --tree-view: one of stages, graph`; !strings.Contains(got.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, got.stderr)
		}
		if got.stdout != "" {
			t.Errorf("stdout = %q, want nothing", got.stdout)
		}
	})
}

var junitMachine = regexp.MustCompile(`(time|timestamp|hostname)="[^"]*"`)

func TestTreeTUIKeepsTheFileOutputs(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	out := testfs.TempDir(t)
	files := func(form string) (string, string) {
		return filepath.Join(out, form+".ndjson"), filepath.Join(out, form+".xml")
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("reading %s: %v", filepath.Base(path), err)
		}

		return string(data)
	}

	plainJSON, plainJUnit := files("plain")
	if got := runCLI(t, treeArgs(dir, "--output", "plain", "--json", plainJSON, "--junit", plainJUnit)); got.code != 0 {
		t.Fatalf("control: exit code = %d\nstderr: %s", got.code, got.stderr)
	}
	tuiJSON, tuiJUnit := files("tui")
	rec := &screenRecorder{drain: true}
	if got := runCLIWithScreen(t, treeArgs(dir, "--output", "tui", "--json", tuiJSON, "--junit", tuiJUnit), true, rec.run); got.code != 0 || rec.calls != 1 {
		t.Fatalf("code %d, calls %d\nstderr: %s", got.code, rec.calls, got.stderr)
	}

	want := streamEventNames(t, read(plainJSON))
	if !slices.Contains(want, "pipeline_resolved") {
		t.Fatalf("control: the plain stream holds no pipeline_resolved: %v", want)
	}
	if diff := cmp.Diff(want, streamEventNames(t, read(tuiJSON))); diff != "" {
		t.Errorf("events of --json (-plain +tui):\n%s", diff)
	}
	junit := junitMachine.ReplaceAllString(read(plainJUnit), `$1=X`)
	if !strings.Contains(junit, "<testcase") {
		t.Fatalf("control: the plain JUnit holds no test case:\n%s", junit)
	}
	if diff := cmp.Diff(junit, junitMachine.ReplaceAllString(read(tuiJUnit), `$1=X`)); diff != "" {
		t.Errorf("--junit (-plain +tui):\n%s", diff)
	}
}

func TestTreeTUIQuitBeforeTheEndCancelsTheRun(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	rec := &screenRecorder{}
	got := runCLIWithScreen(t, treeArgs(dir, "--json", file), true, rec.run)

	if rec.calls != 1 {
		t.Fatalf("the runner was called %d times, want 1", rec.calls)
	}
	if got.code != 3 {
		t.Errorf("why: ADR-0377 D3: q before the end cancels the run\nexit code = %d, want 3\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "glci: canceling the run\n") {
		t.Errorf("why: ADR-0377 D4\nstderr = %q", got.stderr)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing", got.stdout)
	}
	requireCanceledStreamEnd(t, readStream(t, file))
}

func TestProfilesTUIWithABrokenConfigFileOpensTheScreen(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"matrix", "diff"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": "profiles: [\n"})
			args := profileScreenArgs(command, dir, "alpha", "zeta")
			control := runCLI(t, append(slices.Clone(args), "--output", "plain"))
			if control.code != 3 {
				t.Fatalf("control: --output plain exit code = %d, want 3\nstderr: %s", control.code, control.stderr)
			}

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, args, true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("why: a configuration that does not load is the run's to report\nthe runner was called %d times\nstderr: %q", rec.calls, got.stderr)
			}
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
			}
			if !slices.Contains(typesOf(rec.got), "error") {
				t.Errorf("no error on the channel: %v", typesOf(rec.got))
			}
		})
	}
}
