package cli

import "github.com/spf13/cobra"

type CommandSpec struct {
	Name        string
	Short       string
	Args        string
	ExactArgs   int
	MaxArgs     int
	Codes       []int
	Implemented bool
	Screen      bool
}

func Commands() []CommandSpec {
	return []CommandSpec{
		{Name: "init", Short: "Set up the project interactively", Codes: []int{0, 3, 5}, Implemented: true, Screen: true},
		{Name: "check", Short: "Run the checks and show the checklist", Codes: []int{0, 2, 3, 4, 5, 6}, Implemented: true, Screen: true},
		{Name: "run", Short: "Run jobs locally", Args: "[job...]", Codes: []int{0, 1, 2, 3, 4, 5}, Implemented: true, Screen: true},
		{Name: "tree", Short: "Show the pipeline tree of a profile without running it", Codes: []int{0, 2, 3, 4}, Implemented: true, Screen: true},
		{Name: "matrix", Short: "Show a table of jobs across profiles", Args: "[profile...]", Codes: []int{0, 2, 3, 4}, Implemented: true, Screen: true},
		{Name: "list", Short: "List the jobs with their stage, when and needs", Codes: []int{0, 2, 3}, Implemented: true},
		{Name: "show", Short: "Show a resolved job and explain its rules decision", Args: "<job>", ExactArgs: 1, Codes: []int{0, 2, 3}, Implemented: true, Screen: true},
		{Name: "dump", Short: "Print the resolved pipeline as YAML", Codes: []int{0, 2, 3}, Implemented: true},
		{Name: "diff", Short: "Show the differences between two profiles, or against a baseline", Args: "A B", Codes: []int{0, 2, 3}, Implemented: true, Screen: true},
		{Name: "lint", Short: "Resolve and validate the configuration only", Codes: []int{0, 2, 3}, Implemented: true},

		{Name: "baseline", Short: "Record and verify the pipeline composition baseline", Codes: []int{0, 2, 3, 6}},
		{Name: "baseline write", Short: "Record the baseline of the pipeline composition", Codes: []int{0, 2, 3}, Implemented: true},
		{Name: "baseline check", Short: "Compare the pipeline composition against a baseline", Codes: []int{0, 2, 3, 6}, Implemented: true},

		{Name: "graph", Short: "Print the job DAG as DOT, Mermaid or ASCII", Codes: []int{0, 2, 3}, Implemented: true},

		{Name: "profiles", Short: "List the profiles", Codes: []int{0, 3, 5}, Implemented: true, Screen: true},
		{Name: "profiles list", Short: "List the profiles with their source, ref and unset variables", Codes: []int{0, 3, 5}, Implemented: true},
		{Name: "profiles suggest", Short: "Generate profiles from the rules of the configuration", Codes: []int{0, 2, 3}, Implemented: true},

		{Name: "vars", Short: "List the variables and where each comes from", Codes: []int{0, 2, 3}, Implemented: true},

		{Name: "secrets", Short: "Manage the encrypted secret store", Codes: []int{0, 3, 5}},
		{Name: "secrets list", Short: "List the secret names", Codes: []int{0, 3, 5}, Implemented: true},
		{Name: "secrets set", Short: "Set a secret", Args: "NAME", ExactArgs: 1, Codes: []int{0, 3, 5}, Implemented: true},
		{Name: "secrets unset", Short: "Remove a secret", Args: "NAME", ExactArgs: 1, Codes: []int{0, 3, 5}, Implemented: true},
		{Name: "secrets rotate", Short: "Re-encrypt the store under a fresh data key", Codes: []int{0, 3, 5}, Implemented: true},
		{Name: "secrets passwd", Short: "Change the master password of the store", Codes: []int{0, 3, 5}, Implemented: true},
		{Name: "secrets export", Short: "Export the secrets", Codes: []int{0, 3, 5}, Implemented: true},

		{Name: "includes", Short: "Inspect and pin the resolved includes", Codes: []int{0, 2, 3, 5}},
		{Name: "includes list", Short: "List the includes of the configuration", Codes: []int{0, 2, 3, 5}, Implemented: true},
		{Name: "includes test", Short: "Check that every include can be fetched", Codes: []int{0, 2, 3, 5}, Implemented: true},
		{Name: "includes pin", Short: "Pin an include to a local copy", Args: "URL FILE", ExactArgs: 2, Codes: []int{0, 2, 3, 5}, Implemented: true},
		{Name: "includes refresh", Short: "Refresh the cache of fetched includes", Args: "[URL]", MaxArgs: 1, Codes: []int{0, 2, 3, 5}, Implemented: true},
		{Name: "includes why", Short: "Explain why an include is part of the configuration", Args: "URL", ExactArgs: 1, Codes: []int{0, 2, 3, 5}, Implemented: true},

		{Name: "agent", Short: "Keep the key of the secret store between commands", Codes: []int{0, 3}},
		{Name: "agent start", Short: "Start the password agent", Codes: []int{0, 3}, Implemented: true},
		{Name: "agent status", Short: "Show whether the agent runs, how many keys it holds and until when", Codes: []int{0, 3}, Implemented: true},
		{Name: "agent stop", Short: "Wipe the keys and end the agent", Codes: []int{0, 3}, Implemented: true},

		{Name: "clean", Short: "Remove caches, artifacts, job workspaces, logs and state.json", Codes: []int{0, 3, 5}, Implemented: true},
	}
}

func DefaultCommand() string { return "run" }

func hasScreen(cmd *cobra.Command) bool {
	path := commandPathOf(cmd)
	if path == "" {
		path = DefaultCommand()
	}
	for _, spec := range Commands() {
		if spec.Name == path {
			return spec.Screen
		}
	}

	return false
}
