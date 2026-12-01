package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/cli"
)

const pullRefusal = "glci: flag --pull is not implemented in this release\n"

func TestCommandsThatRunNoJobRefusePull(t *testing.T) {
	t.Parallel()

	seen := 0
	for _, spec := range cli.Commands() {
		if !spec.Implemented || spec.Name == "check" || (spec.Name == "run" && runTakesRuntimeFlags) {
			continue
		}
		for _, value := range []string{"always", "never", "zzz-not-a-policy", ""} {
			seen++
			t.Run(spec.Name+"/"+value, func(t *testing.T) {
				t.Parallel()

				checkAllowed(t, spec.Name, 3)
				dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
				args := append(strings.Fields(spec.Name), "-C", dir, "--no-git", "--pull", value)
				for range spec.ExactArgs {
					args = append(args, "build")
				}
				got := runCLI(t, args)
				if got.code != 3 || got.stderr != pullRefusal || got.stdout != "" {
					t.Errorf("exit code %d, stderr %q, stdout %q; want 3, %q and nothing", got.code, got.stderr, got.stdout, pullRefusal)
				}
			})
		}
	}
	if seen == 0 {
		t.Fatal("cli.Commands() holds no implemented command besides check and run; the gate checked nothing")
	}
}

func TestPullFlagIsAGlobalFlagOfSpec(t *testing.T) {
	t.Parallel()

	i := slices.IndexFunc(cli.Flags(), func(f cli.FlagSpec) bool { return f.Name == "pull" && f.Command == "" })
	if i < 0 {
		t.Fatal("cli.Flags() has no global --pull")
	}
	if got := cli.Flags()[i]; got.Type != cli.FlagString || got.Default != "" {
		t.Errorf("--pull = type %s default %v, want a string flag with an empty default", got.Type, got.Default)
	}
}
