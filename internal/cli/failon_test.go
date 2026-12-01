package cli_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/cli"
)

type failOnCommand struct {
	name string
	args func(dir string) []string
}

func commandsWithoutChecks() []failOnCommand {
	profiled := func(head ...string) func(dir string) []string {
		return func(dir string) []string {
			args := append(append([]string{}, head...), "-C", dir)

			return append(args, listProfile...)
		}
	}

	return []failOnCommand{
		{name: "lint", args: func(dir string) []string { return []string{"lint", "-C", dir, "--no-git"} }},
		{name: "dump", args: func(dir string) []string { return []string{"dump", "-C", dir, "--no-git"} }},
		{name: "list", args: profiled("list")},
		{name: "show", args: profiled("show", "compile")},
		{name: "graph", args: profiled("graph", "--format", "dot")},
		{name: "vars", args: profiled("vars")},
		{name: "profiles", args: func(dir string) []string { return []string{"profiles", "-C", dir, "--no-git"} }},
		{name: "profiles list", args: func(dir string) []string { return []string{"profiles", "list", "-C", dir, "--no-git"} }},
		{name: "profiles suggest", args: func(dir string) []string { return []string{"profiles", "suggest", "-C", dir, "--no-git"} }},
		{name: "includes list", args: func(dir string) []string { return []string{"includes", "list", "-C", dir, "--no-git"} }},
		{name: "includes test", args: func(dir string) []string { return []string{"includes", "test", "-C", dir, "--no-git"} }},
		{name: "includes refresh", args: func(dir string) []string { return []string{"includes", "refresh", "-C", dir, "--no-git"} }},
		{name: "includes why", args: func(dir string) []string {
			seedLocalInclude(dir)

			return []string{"includes", "why", "zzz.yml", "-C", dir, "--no-git"}
		}},
	}
}

// Apart from commandsWithoutChecks: these take the set of fixtures and templates, its callers test one-file commands
func baselineCommands() []failOnCommand {
	return []failOnCommand{
		{name: "baseline write", args: func(dir string) []string {
			return append([]string{"baseline", "write", "-C", dir, "--to", "glci-baseline.json"}, listProfile...)
		}},
		{name: "baseline check", args: func(dir string) []string {
			writeBaseline(dir)

			return append([]string{"baseline", "check", "-C", dir, "--from", "glci-baseline.json"}, listProfile...)
		}},
	}
}

func writeBaseline(dir string) {
	root := cli.NewRootCommand()
	root.SetArgs(append([]string{"baseline", "write", "-C", dir, "--to", "glci-baseline.json"}, listProfile...))
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	_ = root.Execute()
}

func failOnDir(t *testing.T) string {
	t.Helper()

	return treeDir(t, map[string]string{".gitlab-ci.yml": string([]byte{0xEF, 0xBB, 0xBF}) + treeConfig})
}

func TestFailOnWarnLeavesCommandsWithoutChecksAlone(t *testing.T) {
	t.Parallel()

	t.Run("control: tree counts the warning", func(t *testing.T) {
		t.Parallel()

		got := runCLI(t, treeArgs(failOnDir(t), "--fail-on", "warn"))
		if got.code != 4 {
			t.Fatalf("exit code = %d, want 4: cfg.bom fails at warn, so the fixture below carries a warning for --fail-on warn to count\nstderr: %s", got.code, got.stderr)
		}
	})

	for _, c := range append(commandsWithoutChecks(), diffCommand(), includesPinCommand()) {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			dir := failOnDir(t)
			without := runCLI(t, c.args(dir))
			with := runCLI(t, append(c.args(dir), "--fail-on", "warn"))
			if without.code != 0 {
				t.Fatalf("without --fail-on: exit code = %d, want 0\nstderr: %s", without.code, without.stderr)
			}
			if with.code != 0 {
				t.Errorf("with --fail-on warn: exit code = %d, want 0; SPEC §4.6 gives %s no code 4\nstderr: %s", with.code, c.name, with.stderr)
			}
			if with.stdout != without.stdout {
				t.Errorf("stdout differs with --fail-on warn:\nwith:\n%s\nwithout:\n%s", with.stdout, without.stdout)
			}
			if with.stderr != without.stderr {
				t.Errorf("stderr differs with --fail-on warn:\nwith: %q\nwithout: %q", with.stderr, without.stderr)
			}
		})
	}
}

func TestCommandsWithoutChecksRefuseAnUnknownFailOn(t *testing.T) {
	t.Parallel()

	for _, c := range append(commandsWithoutChecks(), diffCommand(), includesPinCommand()) {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, append(c.args(failOnDir(t)), "--fail-on", "bogus"))
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3", got.code)
			}
			if want := "glci: unknown value \"bogus\" for --fail-on, expected one of block, warn\n"; got.stderr != want {
				t.Errorf("stderr = %q, want %q", got.stderr, want)
			}
		})
	}
}

func seedLocalInclude(dir string) {
	config := []byte("include:\n  - local: zzz.yml\n" + treeConfig)
	_ = os.WriteFile(filepath.Join(dir, ".gitlab-ci.yml"), config, 0o600)
	if _, err := os.Stat(filepath.Join(dir, "ci", "a.yml")); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "ci", "a.yml"), config, 0o600)
	}
	_ = os.WriteFile(filepath.Join(dir, "zzz.yml"), []byte("zzz_included:\n  stage: build\n  script: [make]\n"), 0o600)
}
