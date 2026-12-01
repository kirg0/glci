package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/cli"
	"github.com/kiril/glci/internal/testfs"
)

type terminalBuilder struct {
	strings.Builder
}

func (*terminalBuilder) IsTerminal() bool { return true }

func runCLIOnTerminal(t *testing.T, args []string) cliRun {
	t.Helper()

	var out terminalBuilder
	var errOut strings.Builder
	root := newTree(t)
	root.SetArgs(pinVersion(args))
	root.SetOut(&out)
	root.SetErr(&errOut)

	code := cli.Report(&errOut, root.Execute())

	return ranCLI(code, out.String(), errOut.String())
}

func setColorEnvironment(t *testing.T, termName, colorTerm, noColor string) {
	t.Helper()

	t.Setenv("TERM", termName)
	t.Setenv("COLORTERM", colorTerm)
	t.Setenv("NO_COLOR", noColor)
}

type prettyCommand struct {
	name   string
	args   func(t *testing.T) []string
	mark   string
	sgr    [3]string
	letter string
}

func prettyCommands() []prettyCommand {
	return []prettyCommand{
		{
			name: "lint",
			args: func(t *testing.T) []string {
				path := filepath.Join(testfs.TempDir(t), "ci.yml")
				writeFile(t, path, okConfig)

				return append([]string{"lint", "-f", path}, listProfile...)
			},
			mark:   "✓",
			sgr:    [3]string{"32", "38;5;34", "38;2;0;175;0"},
			letter: "OK",
		},
		{
			name: "tree",
			args: func(t *testing.T) []string {
				return treeArgs(treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig}))
			},
			mark:   "○",
			sgr:    [3]string{"90", "38;5;245", "38;2;138;138;138"},
			letter: "WAIT",
		},
		{
			name: "list",
			args: func(t *testing.T) []string {
				path := filepath.Join(testfs.TempDir(t), "ci.yml")
				writeFile(t, path, okConfig)

				return listArgs(path)
			},
			mark:   "✓",
			sgr:    [3]string{"32", "38;5;34", "38;2;0;175;0"},
			letter: "OK",
		},
		{
			name: "matrix",
			args: func(t *testing.T) []string {
				dir := treeDir(t, map[string]string{
					".gitlab-ci.yml":   "build:\n  script: [make]\n",
					".glci/config.yml": "profiles:\n  alpha:\n    source: web\n    ref: main\n",
				})

				return pmxArgs(dir, []string{"--source", "push", "--ref", "main"})
			},
			mark:   "✓",
			sgr:    [3]string{"32", "38;5;34", "38;2;0;175;0"},
			letter: "OK",
		},
	}
}

func markedCommands() []prettyCommand {
	var out []prettyCommand
	for _, c := range prettyCommands() {
		if c.name == "tree" || c.name == "matrix" {
			out = append(out, c)
		}
	}

	return out
}

func TestPrettyOffATerminalIsPlain(t *testing.T) {
	t.Parallel()

	for _, c := range prettyCommands() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			args := c.args(t)
			plain := runCLI(t, append(append([]string{}, args...), "--output", "plain"))
			pretty := runCLI(t, append(append([]string{}, args...), "--output", "pretty"))

			if pretty.code != 0 || plain.code != 0 {
				t.Fatalf("exit codes = %d plain, %d pretty, want 0 for both\nstderr: %q, %q", plain.code, pretty.code, plain.stderr, pretty.stderr)
			}
			if plain.stdout == "" {
				t.Fatal("the plain run printed nothing; an equal empty stream proves nothing")
			}
			if strings.Contains(pretty.stdout+pretty.stderr, "\x1b[") {
				t.Errorf("pretty without a terminal holds an escape (ADR-0221):\n%q", pretty.stdout)
			}
			if diff := cmp.Diff(plain.stdout, pretty.stdout); diff != "" {
				t.Errorf("stdout of --output pretty off a terminal differs from --output plain (-plain +pretty):\n%s", diff)
			}
		})
	}
}

func TestPrettyOnATerminal(t *testing.T) {
	for _, c := range markedCommands() {
		t.Run(c.name, func(t *testing.T) {
			args := append(c.args(t), "--output", "pretty")

			tests := []struct {
				name      string
				term      string
				colorTerm string
				want      string
			}{
				{"xterm is 16 colours", "xterm", "", "\x1b[" + c.sgr[0] + "m" + c.mark + "\x1b[0m"},
				{"256color TERM is 256 colours", "xterm-256color", "", "\x1b[" + c.sgr[1] + "m" + c.mark + "\x1b[0m"},
				{"COLORTERM truecolor is true colour", "xterm", "truecolor", "\x1b[" + c.sgr[2] + "m" + c.mark + "\x1b[0m"},
				{"empty TERM is 16 colours", "", "", "\x1b[" + c.sgr[0] + "m" + c.mark + "\x1b[0m"},
			}
			for _, tt := range tests {
				setColorEnvironment(t, tt.term, tt.colorTerm, "")

				got := runCLIOnTerminal(t, args)

				if got.code != 0 {
					t.Fatalf("%s: exit code = %d, want 0\nstderr: %q", tt.name, got.code, got.stderr)
				}
				if !strings.Contains(got.stdout, tt.want) {
					t.Errorf("%s: stdout holds no %q:\n%q", tt.name, tt.want, got.stdout)
				}
			}
		})
	}
}

func TestPrettyOnATerminalThatTakesNoColor(t *testing.T) {
	for _, c := range markedCommands() {
		t.Run(c.name, func(t *testing.T) {
			args := c.args(t)

			t.Setenv("TERM", "xterm")
			t.Setenv("COLORTERM", "")
			t.Setenv("NO_COLOR", "")
			control := runCLIOnTerminal(t, append(append([]string{}, args...), "--output", "pretty"))
			if !strings.Contains(control.stdout, "\x1b[") {
				t.Fatalf("the control run on a terminal holds no escape; the cases below prove nothing:\n%q", control.stdout)
			}

			tests := []struct {
				name    string
				term    string
				noColor string
				extra   []string
				letters bool
				symbols bool
			}{
				{name: "NO_COLOR=1", term: "xterm", noColor: "1", letters: true},
				{name: "--no-color", term: "xterm", extra: []string{"--no-color"}, letters: true},
				{name: "TERM=dumb", term: "dumb", symbols: true},
				{name: "--output plain on a terminal", term: "xterm", extra: []string{"--output", "plain"}, symbols: true},
			}
			for _, tt := range tests {
				t.Setenv("TERM", tt.term)
				t.Setenv("COLORTERM", "")
				t.Setenv("NO_COLOR", tt.noColor)
				extra := tt.extra
				if !strings.Contains(strings.Join(extra, " "), "--output") {
					extra = append([]string{"--output", "pretty"}, extra...)
				}

				got := runCLIOnTerminal(t, append(append([]string{}, args...), extra...))

				if got.code != 0 {
					t.Fatalf("%s: exit code = %d, want 0\nstderr: %q", tt.name, got.code, got.stderr)
				}
				if strings.Contains(got.stdout+got.stderr, "\x1b[") {
					t.Errorf("%s: output holds an escape (SPEC §8.5):\n%q", tt.name, got.stdout)
				}
				if tt.letters && !strings.Contains(got.stdout, c.letter) {
					t.Errorf("%s: stdout holds no letter %q:\n%s", tt.name, c.letter, got.stdout)
				}
				if tt.symbols && !strings.Contains(got.stdout, c.mark) {
					t.Errorf("%s: stdout holds no symbol %q:\n%s", tt.name, c.mark, got.stdout)
				}
				if tt.letters && strings.Contains(got.stdout, c.mark) {
					t.Errorf("%s: stdout holds the symbol %q although letters were asked for:\n%s", tt.name, c.mark, got.stdout)
				}
			}
		})
	}
}

func TestPrettyExplicitNoColorFalseOutranksNoColor(t *testing.T) {
	for _, c := range markedCommands() {
		t.Run(c.name, func(t *testing.T) {
			setColorEnvironment(t, "xterm", "", "1")
			want := "\x1b[" + c.sgr[0] + "m" + c.mark + "\x1b[0m"

			got := runCLIOnTerminal(t, append(c.args(t), "--output", "pretty", "--no-color=false"))

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %q", got.code, got.stderr)
			}
			if !strings.Contains(got.stdout, want) {
				t.Errorf("NO_COLOR=1 with --no-color=false: stdout holds no %q; the flag outranks the variable (SPEC §4.2):\n%q", want, got.stdout)
			}
		})
	}
}
