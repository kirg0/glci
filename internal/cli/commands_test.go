package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
)

func specCommandArgs(commands []specCommand) map[string]string {
	out := map[string]string{
		"includes pin":     "URL FILE",
		"includes refresh": "[URL]",
		"includes why":     "URL",
		"secrets set":      "NAME",
		"secrets unset":    "NAME",
	}
	for _, c := range commands {
		if c.Args != "" {
			out[c.Name] = c.Args
		}
	}

	return out
}

func TestCommandTableMatchesSpec41(t *testing.T) {
	t.Parallel()

	commands := specCommands(t)

	var topLevel []string
	children := map[string][]string{}
	for _, spec := range cli.Commands() {
		if parent := parentPath(spec.Name); parent != "" {
			children[parent] = append(children[parent], spec.Name[len(parent)+1:])

			continue
		}
		topLevel = append(topLevel, spec.Name)
	}

	want := make([]string, 0, len(commands))
	for _, c := range commands {
		want = append(want, c.Name)
	}
	if !slices.Equal(topLevel, want) {
		t.Errorf("top-level commands of the table:\n\tgot  %v\n\twant %v (SPEC §4.1, in the order of the specification)", topLevel, want)
		if missing := missingFrom(want, topLevel); len(missing) > 0 {
			t.Errorf("commands of SPEC §4.1 missing from the table: %v", missing)
		}
		if extra := missingFrom(topLevel, want); len(extra) > 0 {
			t.Errorf("commands in the table that SPEC §4.1 does not list: %v", extra)
		}
	}

	t.Run("subcommands", func(t *testing.T) {
		t.Parallel()

		for _, c := range commands {
			if got := sortedCopy(children[c.Name]); !slices.Equal(got, sortedCopy(c.Subcommands)) {
				t.Errorf("command %q has subcommands %v in the table, want %v (SPEC §4.1, line %d)", c.Name, got, sortedCopy(c.Subcommands), c.Line)
			}
		}
	})

	t.Run("usage arguments", func(t *testing.T) {
		t.Parallel()

		want := specCommandArgs(commands)
		for _, spec := range cli.Commands() {
			if got := spec.Args; got != want[spec.Name] {
				t.Errorf("command %q takes args %q, want %q (SPEC §4.1)", spec.Name, got, want[spec.Name])
			}
		}
	})

	t.Run("default command", func(t *testing.T) {
		t.Parallel()

		if got := cli.DefaultCommand(); got != "run" {
			t.Errorf("DefaultCommand() = %q, want %q (SPEC §4.1)", got, "run")
		}
	})
}

func TestCommandTreeMatchesTable(t *testing.T) {
	t.Parallel()

	root := executedTree(t)

	var tree []string
	for _, cmd := range walkCommands(root) {
		tree = append(tree, commandPath(cmd))
	}
	table := tableCommandPaths()

	if missing := missingFrom(table, tree); len(missing) > 0 {
		t.Errorf("commands of the table that are not in the cobra tree: %v", missing)
	}

	extra := missingFrom(tree, table)
	if !slices.Equal(extra, []string{builtinHelpCommand}) {
		t.Errorf("commands in the cobra tree that the table does not hold: %v, want exactly [%s]", extra, builtinHelpCommand)
	}

	t.Run("no completion command", func(t *testing.T) {
		t.Parallel()

		if slices.Contains(tree, "completion") {
			t.Error("the cobra tree has a completion command; it is disabled on purpose and is not in SPEC §4.1")
		}
	})

	t.Run("usage lines", func(t *testing.T) {
		t.Parallel()

		byPath := map[string]string{}
		for _, cmd := range walkCommands(root) {
			byPath[commandPath(cmd)] = cmd.Use
		}
		for _, spec := range cli.Commands() {
			leaf := spec.Name
			if i := strings.LastIndex(leaf, " "); i >= 0 {
				leaf = leaf[i+1:]
			}
			want := leaf
			if spec.Args != "" {
				want = leaf + " " + spec.Args
			}
			if got := byPath[spec.Name]; got != want {
				t.Errorf("command %q has usage line %q, want %q", spec.Name, got, want)
			}
		}
	})
}

func specExitMatrix() map[string][]int {
	return map[string][]int{
		"lint":  {0, 2, 3},
		"dump":  {0, 2, 3},
		"list":  {0, 2, 3},
		"show":  {0, 2, 3},
		"graph": {0, 2, 3},

		"check":  {0, 2, 3, 4, 5, 6},
		"tree":   {0, 2, 3, 4},
		"matrix": {0, 2, 3, 4},
		"run":    {0, 1, 2, 3, 4, 5},

		"baseline write": {0, 2, 3},
		"baseline check": {0, 2, 3, 6},
		"diff":           {0, 2, 3},
		"vars":           {0, 2, 3},

		"profiles":         {0, 3, 5},
		"profiles suggest": {0, 2, 3},
		"includes":         {0, 2, 3, 5},
		"agent":            {0, 3},
		"secrets":          {0, 3, 5},
		"clean":            {0, 3, 5},
		"init":             {0, 3, 5},
	}
}

func groupsNamedByTheMatrix() []string {
	return []string{"profiles", "includes", "secrets", "agent"}
}

func groupsCarryingTheirChildren() []string {
	return []string{"baseline"}
}

func TestCommandCodesMatchSpec46(t *testing.T) {
	t.Parallel()

	matrix := specExitMatrix()
	codes := map[string][]int{}
	children := map[string][]string{}
	for _, spec := range cli.Commands() {
		codes[spec.Name] = spec.Codes
		if parent := parentPath(spec.Name); parent != "" {
			children[parent] = append(children[parent], spec.Name)
		}
	}

	for _, spec := range cli.Commands() {
		want, classified := matrix[spec.Name]

		switch {
		case classified:
		case slices.Contains(groupsCarryingTheirChildren(), spec.Name):
			var union []int
			for _, child := range children[spec.Name] {
				union = append(union, codes[child]...)
			}
			slices.Sort(union)
			want, classified = slices.Compact(union), true
		case slices.Contains(groupsNamedByTheMatrix(), parentPath(spec.Name)):
			want, classified = matrix[parentPath(spec.Name)], true
		}

		if !classified {
			t.Errorf("command %q is in no row of the matrix of SPEC §4.6 and matches neither group rule; classify it or add the row", spec.Name)

			continue
		}
		if !slices.Equal(spec.Codes, want) {
			t.Errorf("command %q has codes %v, want %v (SPEC §4.6)", spec.Name, spec.Codes, want)
		}
	}

	for name := range matrix {
		if _, ok := codes[name]; !ok {
			t.Errorf("the matrix of SPEC §4.6 has a row for %q and the command table does not", name)
		}
	}
}

func TestCommandCodesAreWellFormed(t *testing.T) {
	t.Parallel()

	for _, spec := range cli.Commands() {
		if len(spec.Codes) == 0 {
			t.Errorf("command %q lists no exit codes; every command can at least succeed", spec.Name)

			continue
		}
		for _, code := range spec.Codes {
			if code < 0 || code > 6 {
				t.Errorf("command %q can return code %d, which is outside the 0-6 of SPEC §4.3", spec.Name, code)
			}
		}
		if !slices.IsSorted(spec.Codes) {
			t.Errorf("command %q has unsorted codes %v", spec.Name, spec.Codes)
		}
		if len(slices.Compact(slices.Clone(spec.Codes))) != len(spec.Codes) {
			t.Errorf("command %q repeats a code: %v", spec.Name, spec.Codes)
		}
		if !slices.Contains(spec.Codes, 0) {
			t.Errorf("command %q cannot return 0; every command can succeed (SPEC §4.6)", spec.Name)
		}
	}
}

var implementedCommands = map[string]bool{
	"agent start":  true,
	"agent status": true,
	"agent stop":   true,

	"init":   true,
	"clean":  true,
	"dump":   true,
	"graph":  true,
	"lint":   true,
	"list":   true,
	"show":   true,
	"tree":   true,
	"vars":   true,
	"matrix": true,
	"check":  true,
	"diff":   true,
	"run":    true,

	"baseline write": true,
	"baseline check": true,

	"profiles":         true,
	"profiles list":    true,
	"profiles suggest": true,

	"includes list":    true,
	"includes test":    true,
	"includes pin":     true,
	"includes refresh": true,
	"includes why":     true,

	"secrets list":   true,
	"secrets set":    true,
	"secrets unset":  true,
	"secrets rotate": true,
	"secrets passwd": true,
	"secrets export": true,
}

func TestCommandTableHygiene(t *testing.T) {
	t.Parallel()

	seen := map[string]int{}
	for i, spec := range cli.Commands() {
		if first, dup := seen[spec.Name]; dup {
			t.Errorf("command %q is listed twice, at rows %d and %d", spec.Name, first, i)
		}
		seen[spec.Name] = i

		if spec.Short == "" {
			t.Errorf("command %q has no Short; it is what --help prints", spec.Name)
		}
		if spec.Implemented && !implementedCommands[spec.Name] {
			t.Errorf("command %q is marked implemented and is not in implementedCommands; give it a runner and a test, or unmark it (ADR-0026)", spec.Name)
		}

		parent := parentPath(spec.Name)
		if parent == "" {
			continue
		}
		if _, ok := seen[parent]; !ok {
			t.Errorf("command %q at row %d has no parent %q before it in the table; a parent is registered first or the flags of its children have nowhere to go (ADR-0026)", spec.Name, i, parent)
		}
	}
}
