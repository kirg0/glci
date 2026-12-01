package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/cli"
)

const builtinHelpCommand = "help"

const builtinHelpFlag = "help"

const programName = "glci"

func newTree(t *testing.T) *cobra.Command {
	t.Helper()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("NewRootCommand panicked: %v\nthe command table and the flag table disagree; the tests that name the disagreement are in the same package and report it directly", r)
		}
	}()

	return cli.NewRootCommand()
}

func executedTree(t *testing.T) *cobra.Command {
	t.Helper()

	root := newTree(t)
	var out, errOut strings.Builder
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs([]string{"secrets"})

	if err := root.Execute(); err == nil {
		t.Fatal("Execute(secrets) returned no error; the command is unimplemented in this release and must say so")
	}
	if got := errOut.String(); got != "" {
		t.Errorf("cobra wrote to stderr by itself: %q; SilenceErrors is what keeps glci in charge of its own diagnostics", got)
	}

	return root
}

func walkCommands(root *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, child := range cmd.Commands() {
			out = append(out, child)
			walk(child)
		}
	}
	walk(root)

	return out
}

func commandPath(cmd *cobra.Command) string {
	return strings.TrimPrefix(cmd.CommandPath(), programName+" ")
}

func tableCommandPaths() []string {
	specs := cli.Commands()
	paths := make([]string, 0, len(specs))
	for _, spec := range specs {
		paths = append(paths, spec.Name)
	}

	return paths
}

func parentPath(path string) string {
	i := strings.LastIndex(path, " ")
	if i < 0 {
		return ""
	}

	return path[:i]
}

func missingFrom(want, got []string) []string {
	var out []string
	for _, w := range want {
		if !slices.Contains(got, w) {
			out = append(out, w)
		}
	}
	slices.Sort(out)

	return slices.Compact(out)
}

func sortedCopy(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)

	return out
}
