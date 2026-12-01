package cli_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
)

type cliRun struct {
	code   int
	stdout string
	stderr string
}

func runCLI(t *testing.T, args []string) cliRun {
	t.Helper()

	return runCLIAsGiven(t, askGitInRepos(pinVersion(args)))
}

var pinnedVersion = gitlabver.LatestKnown().String()

var resolvingCommands = map[string]bool{"lint": true, "dump": true, "list": true, "show": true, "tree": true, "graph": true, "vars": true, "check": true, "matrix": true, "diff": true, "run": true}

// Inside a GitLab job the chain would take CI_SERVER_VERSION and cfg.version would go quiet, SPEC §9.9
func pinVersion(args []string) []string {
	if len(args) == 0 || !resolvingCommands[args[0]] {
		return args
	}
	for _, a := range args {
		if a == "--gitlab-version" || strings.HasPrefix(a, "--gitlab-version=") {
			return args
		}
	}
	out := make([]string, 0, len(args)+1)
	out = append(out, args[0], "--gitlab-version="+pinnedVersion)

	return append(out, args[1:]...)
}

func runCLIAsGiven(t *testing.T, args []string) cliRun {
	t.Helper()

	// Never nil: cobra then reads os.Args[1:], the flags of the test binary
	if args == nil {
		args = []string{}
	}

	var out, errOut strings.Builder
	root := newTree(t)
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errOut)

	code := cli.Report(&errOut, root.Execute())

	return ranCLI(code, out.String(), errOut.String())
}

// env.disk prints the free space of the volume, which other processes move between two runs of one test
func ranCLI(code int, stdout, stderr string) cliRun {
	return cliRun{code: code, stdout: withoutFreeSpace(stdout), stderr: withoutFreeSpace(stderr)}
}

func TestCommandLineBehaviour(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		code       int
		stderr     string
		substr     string
		wantStdout bool
	}{
		{
			name:   "flags without a command go to the default command",
			args:   []string{"--concurrency", "0"},
			code:   3,
			stderr: "glci: flag --concurrency must be at least 1, got 0\n",
		},
		{
			name:   "run names the default command explicitly",
			args:   []string{"run", "--concurrency", "0"},
			code:   3,
			stderr: "glci: flag --concurrency must be at least 1, got 0\n",
		},
		{
			name:   "a group command of the secrets family",
			args:   []string{"secrets"},
			code:   3,
			stderr: "glci: command \"secrets\" is not implemented in this release\n",
		},
		{
			name:   "an unimplemented flag before an unimplemented command reports the command",
			args:   []string{"--pull", "always", "includes"},
			code:   3,
			stderr: "glci: command \"includes\" is not implemented in this release\n",
		},
		{
			name:   "a word that is no command goes to the default command",
			args:   []string{"nosuchcommand", "--concurrency", "0"},
			code:   3,
			stderr: "glci: flag --concurrency must be at least 1, got 0\n",
		},
		{
			name:   "an unknown flag",
			args:   []string{"--nosuchflag"},
			code:   3,
			substr: "unknown flag",
		},
		{
			name:   "a subcommand with a subcommand flag",
			args:   []string{"profiles", "suggest", "--max", "-1"},
			code:   3,
			stderr: "glci: flag --max must not be negative, got -1\n",
		},
		{
			name:   "a group command without a subcommand",
			args:   []string{"baseline"},
			code:   3,
			stderr: "glci: command \"baseline\" is not implemented in this release\n",
		},
		{
			name:       "--help succeeds and says nothing on stderr",
			args:       []string{"--help"},
			code:       0,
			stderr:     "",
			wantStdout: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, tt.args)

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
			}
			switch {
			case tt.substr != "":
				if !strings.Contains(got.stderr, tt.substr) {
					t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.substr)
				}
				if !strings.HasPrefix(got.stderr, "glci: ") {
					t.Errorf("stderr = %q, want it to start with %q", got.stderr, "glci: ")
				}
			default:
				if got.stderr != tt.stderr {
					t.Errorf("stderr = %q, want %q", got.stderr, tt.stderr)
				}
			}
			if n := strings.Count(got.stderr, "\n"); tt.code != 0 && n != 1 {
				t.Errorf("stderr holds %d lines, want exactly one: %q", n, got.stderr)
			}
			if tt.wantStdout && got.stdout == "" {
				t.Error("stdout is empty, want the help text")
			}
			if !tt.wantStdout && got.stdout != "" {
				t.Errorf("stdout = %q, want nothing; diagnostics belong on stderr", got.stdout)
			}
		})
	}
}

func TestEveryCommandReportsItself(t *testing.T) {
	t.Parallel()

	for _, spec := range cli.Commands() {
		t.Run(spec.Name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, strings.Split(spec.Name, " "))

			want := fmt.Sprintf("glci: command %q is not implemented in this release\n", spec.Name)
			switch {
			case spec.Implemented:
				if got.stderr == want {
					t.Errorf("command %q is marked implemented and still reports itself as not implemented", spec.Name)
				}
			default:
				if got.stderr != want {
					t.Errorf("stderr = %q, want %q", got.stderr, want)
				}
				if got.code != 3 {
					t.Errorf("exit code = %d, want 3 (ADR-0026)", got.code)
				}
			}
			if !slices.Contains(spec.Codes, got.code) {
				t.Errorf("command %q returned %d, which is not in its row of the matrix of SPEC §4.6: %v", spec.Name, got.code, spec.Codes)
			}
		})
	}
}

func TestReportClassifiesErrors(t *testing.T) {
	t.Parallel()

	one := errs.List{Errs: []errs.Error{errs.New("cfg.parse", errs.Position{File: ".gitlab-ci.yml", Line: 1, Col: 1}, "not a mapping")}}

	tests := []struct {
		name   string
		err    error
		code   int
		stderr string
	}{
		{
			name:   "nil is success and prints nothing",
			err:    nil,
			code:   0,
			stderr: "",
		},
		{
			name:   "a diagnostic list is a configuration error",
			err:    one,
			code:   2,
			stderr: "glci: .gitlab-ci.yml:1:1: cfg.parse: not a mapping\n",
		},
		{
			name:   "a wrapped diagnostic list is still a configuration error",
			err:    fmt.Errorf("phase 1: %w", one),
			code:   2,
			stderr: "glci: phase 1: .gitlab-ci.yml:1:1: cfg.parse: not a mapping\n",
		},
		{
			name:   "an unimplemented command is an environment error",
			err:    cli.NotImplementedError{Kind: cli.NotImplementedCommand, Name: "run"},
			code:   3,
			stderr: "glci: command \"run\" is not implemented in this release\n",
		},
		{
			name:   "an unimplemented flag is an environment error",
			err:    cli.NotImplementedError{Kind: cli.NotImplementedFlag, Name: "pull"},
			code:   3,
			stderr: "glci: flag --pull is not implemented in this release\n",
		},
		{
			name:   "a usage error is an environment error, not a configuration error",
			err:    cli.UsageError{Msg: "unknown command"},
			code:   3,
			stderr: "glci: unknown command\n",
		},
		{
			name:   "anything else is an environment error",
			err:    errors.New("no access to the container runtime"),
			code:   3,
			stderr: "glci: no access to the container runtime\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out strings.Builder
			if got := cli.Report(&out, tt.err); got != tt.code {
				t.Errorf("Report() = %d, want %d", got, tt.code)
			}
			if got := out.String(); got != tt.stderr {
				t.Errorf("Report() wrote %q, want %q", got, tt.stderr)
			}
		})
	}
}
