package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
)

const privilegedRefusal = "glci: flag --privileged is not implemented in this release\n"

func TestCommandsThatStartNoServicesRefusePrivileged(t *testing.T) {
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
			args := append(strings.Fields(spec.Name), "-C", dir, "--no-git", "--privileged")
			for range spec.ExactArgs {
				args = append(args, "build")
			}
			got := runCLI(t, args)
			if got.code != 3 || got.stderr != privilegedRefusal || got.stdout != "" {
				t.Errorf("exit code %d, stderr %q, stdout %q; want 3, %q and nothing", got.code, got.stderr, got.stdout, privilegedRefusal)
			}
		})
	}
	if seen == 0 {
		t.Fatal("cli.Commands() holds no implemented command besides check; the gate checked nothing")
	}
}

func TestPrivilegedFlagIsAGlobalBoolFlagOfSpec(t *testing.T) {
	t.Parallel()

	i := slices.IndexFunc(cli.Flags(), func(f cli.FlagSpec) bool { return f.Name == "privileged" && f.Command == "" })
	if i < 0 {
		t.Fatal("cli.Flags() has no global --privileged")
	}
	if got := cli.Flags()[i]; got.Type != cli.FlagBool || got.Default != false {
		t.Errorf("--privileged = type %s default %v, want a bool flag defaulting to false", got.Type, got.Default)
	}
}
