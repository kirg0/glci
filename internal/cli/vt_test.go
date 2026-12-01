package cli_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
)

type consoleWithoutVT struct {
	strings.Builder
}

func (*consoleWithoutVT) IsTerminal() bool { return true }

func (*consoleWithoutVT) VirtualTerminal() bool { return false }

func runCLIOnConsoleWithoutVT(t *testing.T, args []string, run tuiFunc) cliRun {
	t.Helper()

	var out consoleWithoutVT
	var errOut strings.Builder
	root := newTree(t)
	root.SetArgs(pinVersion(args))
	root.SetOut(&out)
	root.SetErr(&errOut)
	ctx := cli.WithTUIRunner(context.Background(), run)

	code := cli.Report(&errOut, root.ExecuteContext(ctx))

	return ranCLI(code, out.String(), errOut.String())
}

func nonASCII(s string) []rune {
	var found []rune
	for _, r := range s {
		if r > unicode.MaxASCII && !slices.Contains(found, r) {
			found = append(found, r)
		}
	}

	return found
}

func TestPrettyOnAConsoleWithoutVTIsLettersAndASCII(t *testing.T) {
	for _, c := range markedCommands() {
		t.Run(c.name, func(t *testing.T) {
			args := append(c.args(t), "--output", "pretty")

			setColorEnvironment(t, "xterm-256color", "truecolor", "")
			control := runCLIOnTerminal(t, args)
			if control.code != 0 {
				t.Fatalf("control on a VT terminal: exit code = %d, want 0\nstderr: %q", control.code, control.stderr)
			}
			if !strings.Contains(control.stdout, "\x1b[") && len(nonASCII(control.stdout)) == 0 {
				t.Fatalf("the control run on a VT terminal holds neither an escape nor a glyph; the case below proves nothing:\n%q", control.stdout)
			}

			got := runCLIOnConsoleWithoutVT(t, args, refuseScreen(t))

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %q", got.code, got.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, "\x1b[") {
				t.Errorf("why: SPEC §8.5: a console without VT prints SGR as text\n%q", got.stdout)
			}
			if r := nonASCII(got.stdout); len(r) != 0 {
				t.Errorf("why: SPEC §8.5: a console without VT falls back to ASCII frames; found %q in\n%s", string(r), got.stdout)
			}
			if !strings.Contains(got.stdout, c.letter) {
				t.Errorf("why: SPEC §8.5: statuses are letters; stdout holds no %q:\n%s", c.letter, got.stdout)
			}

			setColorEnvironment(t, "xterm-256color", "truecolor", "1")
			noColor := runCLIOnTerminal(t, args)
			if diff := cmp.Diff(noColor.stdout, got.stdout); diff != "" {
				t.Errorf("a console without VT draws as NO_COLOR does (-NO_COLOR +without VT):\n%s", diff)
			}
		})
	}
}

func TestTUIOnAConsoleWithoutVTIsPlain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		dir  func(t *testing.T) string
		args func(dir string, extra ...string) []string
	}{
		{name: "check", dir: func(t *testing.T) string { return screenDir(t, treeConfig) }, args: checkArgs},
		{name: "show", dir: showScreenDir, args: func(dir string, extra ...string) []string { return showArgs("build", dir, extra...) }},
		{name: "matrix", dir: profileScreenDir, args: func(dir string, extra ...string) []string {
			return profileScreenArgs("matrix", dir, append([]string{"alpha", "zeta"}, extra...)...)
		}},
		{name: "diff", dir: profileScreenDir, args: func(dir string, extra ...string) []string {
			return profileScreenArgs("diff", dir, append([]string{"alpha", "zeta"}, extra...)...)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := tt.dir(t)
			plain := runCLIOnConsoleWithoutVT(t, tt.args(dir, "--output", "plain"), refuseScreen(t))
			if plain.stdout == "" {
				t.Fatalf("control with --output plain printed nothing on stdout, so equal output proves nothing\nstderr: %s", plain.stderr)
			}

			got := runCLIOnConsoleWithoutVT(t, tt.args(dir, "--output", "tui"), refuseScreen(t))

			if got.code != plain.code {
				t.Errorf("why: SPEC §8.5: the screen needs VT, a console without it gets plain\nexit code = %d, want %d\nstderr: %s", got.code, plain.code, got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("why: SPEC §8.5: byte for byte\nstdout (-plain +tui):\n%s", diff)
			}
			if r := nonASCII(got.stdout); len(r) != 0 {
				t.Errorf("why: SPEC §8.5: ASCII frames; found %q in\n%s", string(r), got.stdout)
			}
		})
	}
}
