package cli_test

import (
	"testing"
)

func TestNonInteractiveChangesNothingWhereNothingNeedsInput(t *testing.T) {
	t.Parallel()

	commands := append([]failOnCommand{
		{name: "tree", args: func(dir string) []string { return treeArgs(dir) }},
	}, commandsWithoutChecks()...)

	for _, c := range commands {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			without := runCLI(t, c.args(dir))
			with := runCLI(t, append(c.args(dir), "--non-interactive"))
			if without.code != 0 {
				t.Fatalf("without --non-interactive: exit code = %d, want 0\nstderr: %s", without.code, without.stderr)
			}
			if with.code != 0 {
				t.Errorf("with --non-interactive: exit code = %d, want 0\nstderr: %s", with.code, with.stderr)
			}
			if with.stdout != without.stdout {
				t.Errorf("stdout differs with --non-interactive:\nwith:\n%s\nwithout:\n%s", with.stdout, without.stdout)
			}
			if with.stderr != without.stderr {
				t.Errorf("stderr differs with --non-interactive:\nwith: %q\nwithout: %q", with.stderr, without.stderr)
			}
		})
	}
}
