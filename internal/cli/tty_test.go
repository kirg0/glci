package cli_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

func TestUnsetOutputOnATerminalOpensTheWiredScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		args  func(t *testing.T) []string
		start tui.ScreenID
	}{
		{name: "check", args: func(t *testing.T) []string { return checkArgs(screenDir(t, treeConfig)) }, start: tui.ScreenChecks},
		{name: "show", args: func(t *testing.T) []string { return showArgs("build", showScreenDir(t)) }, start: tui.ScreenJob},
		{name: "matrix", args: func(t *testing.T) []string {
			return profileScreenArgs("matrix", profileScreenDir(t), "alpha", "zeta")
		}, start: tui.ScreenProfiles},
		{name: "diff", args: func(t *testing.T) []string {
			return profileScreenArgs("diff", profileScreenDir(t), "alpha", "zeta")
		}, start: tui.ScreenProfiles},
		{name: "run", args: func(t *testing.T) []string {
			return runArgs(treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig}))
		}, start: tui.ScreenRun},
		{name: "tree", args: func(t *testing.T) []string {
			return treeArgs(treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig}))
		}, start: tui.ScreenTree},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := tt.args(t)
			control := runCLI(t, append(slices.Clone(args), "--output", "plain"))

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, args, true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("why: SPEC §16, an unset --output is tui on a terminal\nthe runner was called %d times, want 1\nstdout: %q\nstderr: %q", rec.calls, got.stdout, got.stderr)
			}
			if rec.opts.Start != tt.start {
				t.Errorf("Start = %d, want %d", rec.opts.Start, tt.start)
			}
			if got.code != control.code {
				t.Errorf("why: ADR-0282 D2, the code is the run's\nexit code = %d, want %d\nstderr: %s", got.code, control.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: the screen owns the terminal\nstdout = %q", got.stdout)
			}
		})
	}
}

func TestUnsetOutputStaysPlainWhereTheScreenIsNotOpened(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		args     func(t *testing.T) []string
		terminal bool
	}{
		{name: "check off a terminal", why: "SPEC §8.5: off a terminal the output is plain", args: func(t *testing.T) []string { return checkArgs(screenDir(t, treeConfig)) }},
		{name: "show off a terminal", why: "SPEC §8.5: off a terminal the output is plain", args: func(t *testing.T) []string { return showArgs("build", showScreenDir(t)) }},
		{name: "matrix off a terminal", why: "SPEC §8.5: off a terminal the output is plain", args: func(t *testing.T) []string {
			return profileScreenArgs("matrix", profileScreenDir(t), "alpha", "zeta")
		}},
		{name: "check with --explain on a terminal", why: "ADR-0282: the screen would swallow the trace on stderr", terminal: true, args: func(t *testing.T) []string {
			return checkArgs(screenDir(t, treeConfig), "--explain")
		}},
		{name: "diff with --explain on a terminal", why: "ADR-0286 D1: the screen would swallow the trace on stderr", terminal: true, args: func(t *testing.T) []string {
			return profileScreenArgs("diff", profileScreenDir(t), "alpha", "zeta", "--explain")
		}},
		{name: "diff --baseline on a terminal", why: "ADR-0292 D2: diff --baseline has no screen, its default stays plain", terminal: true, args: func(t *testing.T) []string {
			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			writeBaselineWith(t, dir, "--to", baselineFile)

			return baselineDiffArgs(dir, baselineFile)
		}},
		{name: "bare profiles on a terminal", why: "tail 368: bare profiles has no matrix for the screen, its default stays plain", terminal: true, args: func(t *testing.T) []string {
			return profileScreenArgs("profiles", profileScreenDir(t))
		}},
		{name: "profiles list on a terminal", why: "SPEC §16: profiles list has no screen", terminal: true, args: func(t *testing.T) []string {
			return append(profileScreenArgs("profiles", profileScreenDir(t)), "list")
		}},
		{name: "baseline check on a terminal", why: "SPEC §16: baseline has no screen", terminal: true, args: func(t *testing.T) []string {
			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			recordBaseline(t, dir)

			return baselineArgs("check", dir, "--from", baselineFile)
		}},
		{name: "baseline write on a terminal", why: "SPEC §16: baseline has no screen", terminal: true, args: func(t *testing.T) []string {
			return baselineArgs("write", treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig}), "--to", baselineFile)
		}},
		{name: "run off a terminal", why: "ADR-0324 D7: off a terminal the output is plain", args: func(t *testing.T) []string {
			return runArgs(treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig}))
		}},
		{name: "run with --explain on a terminal", why: "ADR-0324 D7: the screen would swallow the trace on stderr", terminal: true, args: func(t *testing.T) []string {
			return runArgs(treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig}), "--explain")
		}},
		{name: "lint on a terminal", why: "ADR-0226: lint has no screen", terminal: true, args: func(t *testing.T) []string {
			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, okConfig)

			return append([]string{"lint", "-f", path}, listProfile...)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := tt.args(t)
			plain := runCLIWithScreen(t, append(slices.Clone(args), "--output", "plain"), tt.terminal, refuseScreen(t))
			if plain.stdout == "" {
				t.Fatalf("control with --output plain printed nothing, equal output would prove nothing\ncode %d\nstderr: %q", plain.code, plain.stderr)
			}

			got := runCLIWithScreen(t, args, tt.terminal, refuseScreen(t))
			if got.code != plain.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tt.why, got.code, plain.code, got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("why: %s\nstdout (-plain +unset):\n%s", tt.why, diff)
			}
			if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
				t.Errorf("why: %s\nstderr (-plain +unset):\n%s", tt.why, diff)
			}
		})
	}
}

type ttyCommand struct {
	name       string
	args       func(t *testing.T) []string
	colours    bool
	tuiRefused bool
}

func ttyCommands() []ttyCommand {
	lintPath := func(t *testing.T, config string) string {
		path := filepath.Join(testfs.TempDir(t), "ci.yml")
		writeFile(t, path, config)

		return path
	}

	return []ttyCommand{
		{name: "lint", args: func(t *testing.T) []string {
			return append([]string{"lint", "-f", lintPath(t, okConfig)}, listProfile...)
		}},
		{name: "list", args: func(t *testing.T) []string { return listArgs(lintPath(t, okConfig)) }},
		{name: "tree", colours: true, args: func(t *testing.T) []string {
			return treeArgs(treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig}))
		}},
		{name: "run", colours: true, args: func(t *testing.T) []string {
			return runArgs(treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig}))
		}},
		{name: "check", colours: true, args: func(t *testing.T) []string { return checkArgs(screenDir(t, treeConfig)) }},
		{name: "check of a broken configuration", colours: true, args: func(t *testing.T) []string { return checkArgs(screenDir(t, brokenConfig)) }},
		{name: "show", args: func(t *testing.T) []string { return showArgs("build", showScreenDir(t)) }},
		{name: "matrix", colours: true, args: func(t *testing.T) []string {
			return profileScreenArgs("matrix", profileScreenDir(t), "alpha", "zeta")
		}},
		{name: "diff", colours: true, args: func(t *testing.T) []string {
			return profileScreenArgs("diff", profileScreenDir(t), "alpha", "zeta")
		}},
		{name: "profiles", tuiRefused: true, args: func(t *testing.T) []string { return profileScreenArgs("profiles", profileScreenDir(t)) }},
	}
}

// Not parallel: the colour environment is set process-wide, TERM and COLORTERM tempting the deepest colour
func TestNoEscapeSequenceOffATerminal(t *testing.T) {
	variants := []struct {
		name    string
		extra   []string
		noColor string
	}{
		{name: "unset --output"},
		{name: "--output tui", extra: []string{"--output", "tui"}},
		{name: "--output pretty", extra: []string{"--output", "pretty"}},
		{name: "--output plain", extra: []string{"--output", "plain"}},
		{name: "--no-color", extra: []string{"--output", "pretty", "--no-color"}},
		{name: "NO_COLOR=1", extra: []string{"--output", "pretty"}, noColor: "1"},
	}
	for _, c := range ttyCommands() {
		t.Run(c.name, func(t *testing.T) {
			args := c.args(t)
			if c.colours {
				setColorEnvironment(t, "xterm-256color", "truecolor", "")
				control := runCLIOnTerminal(t, append(slices.Clone(args), "--output", "pretty"))
				if !strings.Contains(control.stdout, "\x1b[") {
					t.Fatalf("control with --output pretty on a terminal has no escape sequence, its absence below would prove nothing\ncode %d\nstdout: %q", control.code, control.stdout)
				}
			}
			for _, v := range variants {
				setColorEnvironment(t, "xterm-256color", "truecolor", v.noColor)
				got := runCLIWithScreen(t, append(slices.Clone(args), v.extra...), false, refuseScreen(t))
				if refused := c.tuiRefused && v.name == "--output tui"; (got.code == 3) != refused {
					t.Errorf("%s: exit code 3, the run did not print what it would\nstderr: %s", v.name, got.stderr)
				}
				if strings.Contains(got.stdout, "\x1b[") || strings.Contains(got.stderr, "\x1b[") {
					t.Errorf("why: SPEC §8.5, off a terminal the output is plain\n%s: escape sequence in the output\nstdout: %q\nstderr: %q", v.name, got.stdout, got.stderr)
				}
			}
		})
	}
}
