package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func runExecute(t *testing.T, run func(*cobra.Command, []string) error) (code int, stdout, stderr string) {
	t.Helper()

	var out, errOut strings.Builder
	root := &cobra.Command{Use: "glci", SilenceUsage: true, SilenceErrors: true, RunE: run}
	root.SetArgs([]string{})
	root.SetOut(&out)
	root.SetErr(&errOut)

	code = execute(root)

	return code, out.String(), errOut.String()
}

func TestExecuteTurnsAPanicIntoCode5(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		run    func(*cobra.Command, []string) error
		code   int
		stderr string
	}{
		{
			name:   "control: a command that returns",
			why:    "the same seam without a panic reports success and prints nothing",
			run:    func(*cobra.Command, []string) error { return nil },
			code:   0,
			stderr: "",
		},
		{
			name:   "a panic with a string",
			why:    "ARCHITECTURE §6: recover only at the top of the command, with code 5",
			run:    func(*cobra.Command, []string) error { panic("zzz broken invariant") },
			code:   5,
			stderr: "glci: internal error: zzz broken invariant\n",
		},
		{
			name:   "a panic with an error",
			why:    "ARCHITECTURE §6: the panic value's type does not change the code",
			run:    func(*cobra.Command, []string) error { panic(errors.New("zzz broken error")) },
			code:   5,
			stderr: "glci: internal error: zzz broken error\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			code, stdout, stderr := runExecute(t, tt.run)

			if code != tt.code {
				t.Errorf("why: %s\nexit code = %d, want %d", tt.why, code, tt.code)
			}
			if stderr != tt.stderr {
				t.Errorf("why: %s\nstderr = %q, want %q", tt.why, stderr, tt.stderr)
			}
			if stdout != "" {
				t.Errorf("why: %s\nstdout = %q, want nothing", tt.why, stdout)
			}
		})
	}
}
