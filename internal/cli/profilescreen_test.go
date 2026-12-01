package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

var profileScreenFiles = map[string]string{
	".gitlab-ci.yml":   "build:\n  script: [make]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"web\"\n",
	".glci/config.yml": "profiles:\n  zeta:\n    source: web\n    ref: main\n  alpha:\n    source: api\n    ref: main\n",
}

func profileScreenDir(t *testing.T) string {
	t.Helper()

	dir := testfs.TempDir(t)
	writeTree(t, dir, profileScreenFiles)

	return dir
}

func profileScreenArgs(command, dir string, args ...string) []string {
	return append([]string{command, "-C", dir, "--no-git"}, args...)
}

func TestProfilesTUIOffTerminalOrExplainIsPlain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		command  string
		args     []string
		terminal bool
		needle   string
	}{
		{name: "matrix off a terminal", why: "ADR-0282 D2 and ADR-0286 D1: off a terminal tui is plain", command: "matrix", args: []string{"alpha", "zeta"}, needle: "JOB"},
		{name: "diff off a terminal", why: "ADR-0282 D2 and ADR-0286 D1: off a terminal tui is plain", command: "diff", args: []string{"alpha", "zeta"}, needle: "build"},
		{name: "matrix with --explain on a terminal", why: "ADR-0282 D2 and ADR-0286 D1: --explain keeps plain", command: "matrix", args: []string{"alpha", "zeta", "--explain"}, terminal: true, needle: "JOB"},
		{name: "diff with --explain on a terminal", why: "ADR-0282 D2 and ADR-0286 D1: --explain keeps plain", command: "diff", args: []string{"alpha", "zeta", "--explain"}, terminal: true, needle: "build"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := profileScreenDir(t)
			plain := runCLIWithScreen(t, profileScreenArgs(tt.command, dir, append(slices.Clone(tt.args), "--output", "plain")...), tt.terminal, refuseScreen(t))
			if !strings.Contains(plain.stdout, tt.needle) {
				t.Fatalf("control with --output plain: stdout lacks %q, equal output would prove nothing\ncode %d\nstdout: %q\nstderr: %q", tt.needle, plain.code, plain.stdout, plain.stderr)
			}

			got := runCLIWithScreen(t, profileScreenArgs(tt.command, dir, append(slices.Clone(tt.args), "--output", "tui")...), tt.terminal, refuseScreen(t))
			if got.code != plain.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tt.why, got.code, plain.code, got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("why: %s\nstdout (-plain +tui):\n%s", tt.why, diff)
			}
			if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
				t.Errorf("why: %s\nstderr (-plain +tui):\n%s", tt.why, diff)
			}
		})
	}
}

func TestProfilesTUIOnTerminalOpensTheProfilesScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		command string
		args    []string
		diff    *tui.DiffPair
		started []string
	}{
		{name: "matrix of two", why: "ADR-0286 D1: matrix opens Profiles in the matrix view", command: "matrix", args: []string{"alpha", "zeta"}, started: []string{"alpha", "zeta"}},
		{name: "matrix keeps the order of the arguments", why: "ADR-0286 D1: the first profile is active", command: "matrix", args: []string{"zeta", "alpha"}, started: []string{"zeta", "alpha"}},
		{name: "diff A B", why: "ADR-0286 D1: active A, cursor B", command: "diff", args: []string{"alpha", "zeta"}, diff: &tui.DiffPair{A: "alpha", B: "zeta"}, started: []string{"alpha", "zeta"}},
		{name: "diff B A", why: "ADR-0286 D1: the pair follows the order of the arguments", command: "diff", args: []string{"zeta", "alpha"}, diff: &tui.DiffPair{A: "zeta", B: "alpha"}, started: []string{"zeta", "alpha"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := profileScreenDir(t)
			control := runCLI(t, profileScreenArgs(tt.command, dir, append(slices.Clone(tt.args), "--output", "plain")...))

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, profileScreenArgs(tt.command, dir, append(slices.Clone(tt.args), "--output", "tui")...), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("why: %s\nthe runner was called %d times, want 1", tt.why, rec.calls)
			}
			if rec.opts.Start != tui.ScreenProfiles {
				t.Errorf("why: %s\nStart = %d, want %d", tt.why, rec.opts.Start, tui.ScreenProfiles)
			}
			if diff := cmp.Diff(tt.diff, rec.opts.Diff); diff != "" {
				t.Errorf("why: %s\nOptions.Diff (-want +got):\n%s", tt.why, diff)
			}
			if got.code != control.code {
				t.Errorf("why: ADR-0282: the code is the run's\nexit code = %d, want %d\nstderr: %s", got.code, control.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: nothing is repeated on stdout after the screen\nstdout = %q", got.stdout)
			}
			if !rec.closed {
				t.Error("why: the channel closes when the run returns\nthe channel stayed open")
			}

			var started []string
			for _, ev := range rec.got {
				if p, ok := ev.Data.(events.ProfileStarted); ok {
					started = append(started, p.Profile)
				}
			}
			if diff := cmp.Diff(tt.started, started); diff != "" {
				t.Errorf("why: the screen takes its profiles from profile_started\nprofile_started on the channel (-want +got):\n%s", diff)
			}
			if !slices.Contains(typesOf(rec.got), "pipeline_finished") {
				t.Errorf("the channel lacks pipeline_finished: %v", typesOf(rec.got))
			}
		})
	}
}

func TestProfilesTUIUsageErrorsAreCode3BeforeTheScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		command string
		args    []string
		stderr  string
		inRun   bool
	}{
		{name: "matrix: an undefined profile", why: "ADR-0253 D1: the set is checked whole before any resolve", command: "matrix", args: []string{"alpha", "ghost"}, stderr: "glci: profile \"ghost\" is not defined in .glci/config.yml\n", inRun: true},
		{name: "matrix: --profile beside a profile argument", why: "ADR-0253 D1: the two ways of naming the set do not mix", command: "matrix", args: []string{"--profile", "alpha", "zeta"}, stderr: "glci: --profile and profile arguments are mutually exclusive\n"},
		{name: "diff: one profile", why: "ADR-0254 D1 (3)", command: "diff", args: []string{"alpha"}, stderr: "glci: diff needs two profiles: glci diff A B\n"},
		{name: "diff: the same profile twice", why: "ADR-0254 D1 (4)", command: "diff", args: []string{"alpha", "alpha"}, stderr: "glci: diff needs two different profiles\n"},
		{name: "diff: --profile beside two profiles", why: "ADR-0254 D1 (2)", command: "diff", args: []string{"--profile", "zeta", "alpha", "zeta"}, stderr: "glci: --profile and profile arguments are mutually exclusive\n"},
		{name: "diff: an undefined profile", why: "ADR-0254 D1 (5)", command: "diff", args: []string{"alpha", "ghost"}, stderr: "glci: profile \"ghost\" is not defined in .glci/config.yml\n", inRun: true},
		{name: "diff: --junit", why: "ADR-0286 D1: diff --junit is code 3, tui or not", command: "diff", args: []string{"alpha", "zeta", "--junit", "zzz-report.xml"}, stderr: "glci: flag --junit is not implemented in this release\n"},
	}
	for _, tt := range tests {
		for _, terminal := range []bool{true, false} {
			name := tt.name + " off a terminal"
			if terminal {
				name = tt.name + " on a terminal"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dir := profileScreenDir(t)
				got := runCLIWithScreen(t, profileScreenArgs(tt.command, dir, append(slices.Clone(tt.args), "--output", "tui")...), terminal, refuseScreen(t))
				if got.code != 3 {
					t.Errorf("why: %s\nexit code = %d, want 3\nstderr: %q", tt.why, got.code, got.stderr)
				}
				if !strings.HasPrefix(got.stderr, tt.stderr) {
					t.Errorf("why: %s\nstderr = %q, want it to open with %q", tt.why, got.stderr, tt.stderr)
				}
				if got.stdout != "" && !tt.inRun {
					t.Errorf("why: %s\nstdout = %q, want nothing: code 3 comes before the run", tt.why, got.stdout)
				}
			})
		}
	}
}

func TestBareProfilesStillRefusesTheTUIOnATerminal(t *testing.T) {
	t.Parallel()

	dir := profileScreenDir(t)
	got := runCLIWithScreen(t, profileScreenArgs("profiles", dir, "--output", "tui"), true, refuseScreen(t))

	if got.code != 3 {
		t.Errorf("why: ADR-0286 D1: bare profiles has no screen yet\nexit code = %d, want 3\nstderr: %q", got.code, got.stderr)
	}
	if want := "glci: --output \"tui\" is not implemented in this release\n"; got.stderr != want {
		t.Errorf("why: ADR-0286 D1\nstderr = %q, want %q", got.stderr, want)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing", got.stdout)
	}
}
