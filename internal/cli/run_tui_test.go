package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

func collapsed(kinds []string) []string {
	return slices.Compact(slices.DeleteFunc(slices.Clone(kinds), func(kind string) bool { return kind == "check_started" }))
}

func recordedKinds(rec *screenRecorder) []string {
	kinds := make([]string, len(rec.got))
	for i, ev := range rec.got {
		kinds[i] = string(ev.Type)
	}

	return kinds
}

func TestRunOutputTUIWhereThereIsNoScreenIsPlainAndNotCode3(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		args []string
		run  func(t *testing.T, args []string) cliRun
	}{
		{
			name: "off a terminal", why: "ADR-0324 D7: no terminal, no screen",
			args: []string{"--output", "tui"},
			run:  func(t *testing.T, args []string) cliRun { return runCLIWithScreen(t, args, false, refuseScreen(t)) },
		},
		{
			name: "unset --output off a terminal", why: "ADR-0324 D7: no terminal, no screen",
			run: func(t *testing.T, args []string) cliRun { return runCLIWithScreen(t, args, false, refuseScreen(t)) },
		},
		{
			name: "on a terminal with --explain", why: "ADR-0324 D7: the screen would swallow the trace",
			args: []string{"--output", "tui", "--explain"},
			run:  func(t *testing.T, args []string) cliRun { return runCLIWithScreen(t, args, true, refuseScreen(t)) },
		},
		{
			name: "on a console without VT", why: "ADR-0324 D7: a console that prints SGR as text gets no screen",
			args: []string{"--output", "tui"},
			run:  func(t *testing.T, args []string) cliRun { return runCLIOnConsoleWithoutVT(t, args, refuseScreen(t)) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig})
			base := runArgs(dir)
			if strings.Contains(strings.Join(tt.args, " "), "--explain") {
				base = append(base, "--explain")
			}
			plain := tt.run(t, append(slices.Clone(base), "--output", "plain"))
			if plain.code != 0 || plain.stdout == "" {
				t.Fatalf("control with --output plain: exit code %d, stdout %q\nstderr: %s", plain.code, plain.stdout, plain.stderr)
			}

			got := tt.run(t, append(slices.Clone(base), tt.args...))
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0: the code of the run, not a refusal\nstderr: %s", tt.why, got.code, got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("why: %s\nstdout (-plain +got):\n%s", tt.why, diff)
			}
			if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
				t.Errorf("why: %s\nstderr (-plain +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestRunOnATerminalOpensTheRunScreenAndFeedsItTheStream(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig})
	control := runCLI(t, runArgs(dir, "--output", "json"))
	if control.code != 0 {
		t.Fatalf("control with --output json: exit code %d\nstderr: %s", control.code, control.stderr)
	}
	want := collapsed(eventKinds(t, control.stdout))
	for _, kind := range []string{"checks_finished", "pipeline_finished"} {
		if !slices.Contains(want, kind) {
			t.Fatalf("control stream holds no %s, so the screen's feed below proves nothing: %v", kind, want)
		}
	}

	if i := slices.Index(want, "pipeline_resolved"); i >= 0 {
		want = slices.Insert(want, i+1, "")
	} else {
		t.Fatalf("control stream holds no pipeline_resolved: %v", want)
	}

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, runArgs(dir, "--output", "tui"), true, rec.run)

	if rec.calls != 1 || rec.opts.Start != tui.ScreenRun {
		t.Fatalf("why: ADR-0324 D5 the run opens on the Run screen\nruns = %d, Start = %d, want 1, %d", rec.calls, rec.opts.Start, tui.ScreenRun)
	}
	if got.code != 0 {
		t.Errorf("why: ADR-0324 D3 the code is the run's\nexit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if diff := cmp.Diff(want, collapsed(recordedKinds(rec))); diff != "" {
		t.Errorf("why: the screen gets the stream --output json writes\nevent kinds (-json +screen):\n%s", diff)
	}
	if got.stdout != "" || got.stderr != "" {
		t.Errorf("why: ADR-0324 D6 the screen owns the terminal, nothing is repeated after it\nstdout = %q\nstderr = %q", got.stdout, got.stderr)
	}
}

func TestRunOnATerminalKeepsTheExitCodeOfTheRun(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	plain := runCLI(t, runArgs(dir, "--output", "plain"))
	if plain.code != 3 {
		t.Fatalf("control with --output plain: exit code %d, want 3 (a job that cannot start)\nstderr: %s", plain.code, plain.stderr)
	}

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, runArgs(dir), true, rec.run)
	if rec.calls != 1 {
		t.Fatalf("the screen was opened %d times, want 1", rec.calls)
	}
	if got.code != plain.code {
		t.Errorf("why: ADR-0324 D3 the code comes from the run's result (3), not from the screen\nexit code = %d, want %d\nstderr: %s", got.code, plain.code, got.stderr)
	}
	refusal := false
	for _, ev := range rec.got {
		if e, ok := ev.Data.(events.Error); ok && strings.Contains(e.Message, jobStartRefusal) {
			refusal = true
		}
	}
	if !refusal {
		t.Errorf("why: the failure reaches the screen as an error event\nevent kinds: %v", recordedKinds(rec))
	}
}
