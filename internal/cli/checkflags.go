package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kirg0/glci/internal/app"
)

type commandFlags struct {
	check app.CheckFlags
	graph bool
}

func checkFlags(cmd *cobra.Command) (app.CheckFlags, error) {
	parsed, err := parseCommandFlags(cmd)

	return parsed.check, err
}

func parseCommandFlags(cmd *cobra.Command) (commandFlags, error) {
	check, err := parseCheckFlags(cmd)
	if err != nil {
		return commandFlags{}, err
	}
	graph, err := treeView(cmd)
	if err != nil {
		return commandFlags{}, err
	}

	return commandFlags{check: check, graph: graph}, nil
}

func treeView(cmd *cobra.Command) (bool, error) {
	view, err := cmd.Flags().GetString("tree-view")
	if err != nil {
		return false, UsageError{Msg: err.Error()}
	}
	switch view {
	case "", "stages":
		return false, nil
	case "graph":
		return true, nil
	default:
		return false, UsageError{Msg: fmt.Sprintf("invalid value %q for --tree-view: one of stages, graph", view)}
	}
}

func parseCheckFlags(cmd *cobra.Command) (app.CheckFlags, error) {
	nonInteractive, err := cmd.Flags().GetBool("non-interactive")
	if err != nil {
		return app.CheckFlags{}, UsageError{Msg: err.Error()}
	}
	flags := app.CheckFlags{NonInteractive: nonInteractive}
	if flags.SkipChecks, err = skipChecksFlag(cmd); err != nil {
		return app.CheckFlags{}, err
	}
	if flags.IgnoreVars, err = listFlag(cmd, "ignore-var"); err != nil {
		return app.CheckFlags{}, err
	}
	if cmd.Flags().Changed("fail-on") {
		raw, err := cmd.Flags().GetString("fail-on")
		if err != nil {
			return app.CheckFlags{}, UsageError{Msg: err.Error()}
		}
		if flags.FailOn, err = app.ParseFailOn(raw); err != nil {
			return app.CheckFlags{}, UsageError{Msg: err.Error()}
		}
	}
	if flags.Recheck, err = cmd.Flags().GetBool("recheck"); err != nil {
		return app.CheckFlags{}, UsageError{Msg: err.Error()}
	}
	if flags.NoCache, err = cmd.Flags().GetBool("no-cache"); err != nil {
		return app.CheckFlags{}, UsageError{Msg: err.Error()}
	}
	if flags.NoArtifacts, err = cmd.Flags().GetBool("no-artifacts"); err != nil {
		return app.CheckFlags{}, UsageError{Msg: err.Error()}
	}
	if flags.DockerHost, err = dockerHost(cmd); err != nil {
		return app.CheckFlags{}, err
	}
	if cmd.Flags().Changed("pull") {
		raw, err := cmd.Flags().GetString("pull")
		if err != nil {
			return app.CheckFlags{}, UsageError{Msg: err.Error()}
		}
		if flags.Pull, err = app.ParsePull(raw); err != nil {
			return app.CheckFlags{}, UsageError{Msg: err.Error()}
		}
	}
	if invalid := flags.Validate(); invalid != nil {
		return app.CheckFlags{}, UsageError{Msg: invalid.Error()}
	}

	return flags, nil
}

func dockerHost(cmd *cobra.Command) (string, error) {
	if !cmd.Flags().Changed("docker-host") {
		return "", nil
	}
	host, err := cmd.Flags().GetString("docker-host")
	if err != nil {
		return "", UsageError{Msg: err.Error()}
	}
	if strings.TrimSpace(host) == "" {
		return "", UsageError{Msg: "--docker-host needs an address"}
	}

	return host, nil
}

func listFlag(cmd *cobra.Command, name string) ([]string, error) {
	if !cmd.Flags().Changed(name) {
		return nil, nil
	}

	return arrayFlag(cmd, name)
}

// Not GetStringArray: it reads the value back through the CSV of String(), which turns a lone "" into no element
func arrayFlag(cmd *cobra.Command, name string) ([]string, error) {
	flag := cmd.Flags().Lookup(name)
	if flag == nil {
		return nil, UsageError{Msg: "flag accessed but not defined: " + name}
	}
	values, ok := flag.Value.(pflag.SliceValue)
	if !ok {
		return nil, UsageError{Msg: "flag --" + name + " is not a list"}
	}

	return values.GetSlice(), nil
}

func nonEmptyArrayFlag(cmd *cobra.Command, name, want string) ([]string, error) {
	values, err := arrayFlag(cmd, name)
	if err != nil {
		return nil, err
	}
	if slices.Contains(values, "") {
		return nil, UsageError{Msg: fmt.Sprintf(`invalid value "" for --%s: %s`, name, want)}
	}

	return values, nil
}

func skipChecksFlag(cmd *cobra.Command) ([]string, error) {
	values, err := listFlag(cmd, "skip-checks")
	if err != nil || values == nil {
		return nil, err
	}
	var ids []string
	for _, v := range values {
		ids = append(ids, strings.Split(v, ",")...)
	}

	return ids, nil
}
