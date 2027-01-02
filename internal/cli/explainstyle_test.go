package cli_test

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
)

func TestExplainArrowFollowsTheStreamOfTheTrace(t *testing.T) {
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": explainConfig, ".glci/config.yml": setExplainConfig})
	traceOf := func(t *testing.T, args []string, out io.Writer, errOut fmt.Stringer) string {
		t.Helper()
		stderr := errOut.(io.Writer)
		root := newTree(t)
		root.SetArgs(pinVersion(append(slices.Clone(args), "-C", dir, "--no-git", "--explain")))
		root.SetOut(out)
		root.SetErr(stderr)
		if code := cli.Report(stderr, root.Execute()); code != 0 {
			t.Fatalf("exit code = %d, want 0\nstderr: %s", code, errOut)
		}
		rows := slices.DeleteFunc(strings.Split(errOut.String(), "\n"), func(line string) bool { return !strings.HasPrefix(line, "  ") })

		return strings.Join(rows, "\n")
	}

	tests := []struct {
		name            string
		noColor         string
		flag            string
		outWithoutVT    bool
		errOutWithoutVT bool
		letters         bool
	}{
		{name: "pipes"},
		{name: "NO_COLOR", noColor: "1", letters: true},
		{name: "the flag", flag: "--no-color", letters: true},
		{name: "the flag off over NO_COLOR", noColor: "1", flag: "--no-color=false"},
		{name: "stderr on a console without VT", errOutWithoutVT: true, letters: true},
		{name: "stdout on a console without VT", outWithoutVT: true},
	}
	for _, command := range []string{"lint", "dump --form merged", "show build", "matrix"} {
		t.Run(command, func(t *testing.T) {
			args := strings.Fields(command)
			setColorEnvironment(t, "xterm-256color", "truecolor", "")
			symbols := traceOf(t, args, io.Discard, &strings.Builder{})
			if !strings.Contains(symbols, " ← ") {
				t.Fatalf("the control run printed no trace: %q", symbols)
			}

			for _, tt := range tests {
				for _, form := range []string{"plain", "json"} {
					t.Run(tt.name+"/"+form, func(t *testing.T) {
						t.Setenv("NO_COLOR", tt.noColor)
						var out io.Writer = &strings.Builder{}
						if tt.outWithoutVT {
							out = &consoleWithoutVT{}
						}
						var errOut fmt.Stringer = &strings.Builder{}
						if tt.errOutWithoutVT {
							errOut = &consoleWithoutVT{}
						}
						run := append(slices.Clone(args), "--output", form)
						if tt.flag != "" {
							run = append(run, tt.flag)
						}

						want := symbols
						if tt.letters {
							want = strings.ReplaceAll(symbols, "←", "<-")
						}
						if diff := cmp.Diff(want, traceOf(t, run, out, errOut)); diff != "" {
							t.Errorf("trace (-want +got):\n%s", diff)
						}
					})
				}
			}
		})
	}
}
