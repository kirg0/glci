package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/cli"
)

const dockerHostRefusal = "glci: flag --docker-host is not implemented in this release\n"

func TestCommandsThatRunNoJobRefuseDockerHost(t *testing.T) {
	t.Parallel()

	seen := 0
	for _, spec := range cli.Commands() {
		if !spec.Implemented || spec.Name == "check" || (spec.Name == "run" && runTakesRuntimeFlags) {
			continue
		}
		seen++
		t.Run(spec.Name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, spec.Name, 3)
			dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
			args := append(strings.Fields(spec.Name), "-C", dir, "--no-git", "--docker-host", "tcp://127.0.0.1:1")
			for range spec.ExactArgs {
				args = append(args, "build")
			}
			got := runCLI(t, args)
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3", got.code)
			}
			if got.stderr != dockerHostRefusal || got.stdout != "" {
				t.Errorf("stderr = %q, want %q; stdout = %q, want nothing", got.stderr, dockerHostRefusal, got.stdout)
			}
		})
	}
	if seen == 0 {
		t.Fatal("cli.Commands() holds no implemented command besides check and run; the gate checked nothing")
	}
}

func TestEmptyDockerHostOnAnotherCommandIsNotImplemented(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
	got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--docker-host", ""})
	if got.code != 3 || got.stderr != dockerHostRefusal || got.stdout != "" {
		t.Errorf("exit code %d, stderr %q, stdout %q; want 3, %q and nothing", got.code, got.stderr, got.stdout, dockerHostRefusal)
	}
}

func TestDockerHostFlagIsAGlobalFlagOfSpec(t *testing.T) {
	t.Parallel()

	i := slices.IndexFunc(cli.Flags(), func(f cli.FlagSpec) bool { return f.Name == "docker-host" && f.Command == "" })
	if i < 0 {
		t.Fatal("cli.Flags() has no global --docker-host")
	}
	if got := cli.Flags()[i]; got.Type != cli.FlagString || got.Default != "" {
		t.Errorf("--docker-host = type %s default %v, want a string flag with an empty default", got.Type, got.Default)
	}
}
