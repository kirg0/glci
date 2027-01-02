package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/report"
)

func Execute() (code int) {
	root := NewRootCommand()
	root.SetOut(os.Stdout)
	root.SetErr(os.Stderr)
	root.SetIn(os.Stdin)
	defer enableVT(os.Stdout)()
	defer enableVT(os.Stderr)()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The second signal meets the default handler again and ends the process at once
	go func() {
		<-ctx.Done()
		stop()
	}()
	dir, err := app.AgentDir(os.Environ())
	root.SetContext(context.WithValue(ctx, agentPlaceKey{}, agentPlace{dir: dir, err: err}))

	return execute(root)
}

func execute(root *cobra.Command) (code int) {
	open := &openStreams{}
	root.SetContext(withOpenStreams(root.Context(), open))
	defer func() {
		if r := recover(); r != nil {
			_, _ = fmt.Fprintf(root.ErrOrStderr(), "glci: internal error: %v\n", r)
			// Code 5, not the runtime's 2: the result was never produced in full, ARCHITECTURE §6
			code = ExitCode(OutcomeSecretStore)
			open.internalError(r)
		}
		if err := open.close(); err != nil {
			if late := Report(root.ErrOrStderr(), err); code != ExitCode(OutcomeSecretStore) {
				code = late
			}
		}
	}()

	return Report(root.ErrOrStderr(), root.Execute())
}

func Report(w io.Writer, err error) int {
	if err == nil {
		return ExitCode(OutcomeSuccess)
	}
	var reported ReportedError
	if errors.As(err, &reported) {
		return ExitCode(reported.Outcome)
	}
	for _, line := range strings.Split(err.Error(), "\n") {
		_, _ = fmt.Fprintf(w, "glci: %s\n", report.EscapeControl(line))
	}
	return ExitCode(outcomeOf(err))
}

func outcomeOf(err error) Outcome {
	var exit exitError
	if errors.As(err, &exit) {
		return exit.outcome
	}
	var list errs.List
	if errors.As(err, &list) {
		return OutcomeConfigInvalid
	}
	return OutcomeEnvironment
}

func NewRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "glci",
		Short:         "Validate and run GitLab CI/CD pipelines locally",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		RunE:          runDefaultCommand,
	}

	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return UsageError{Msg: err.Error()}
	})

	registerFlags(root.PersistentFlags(), globalFlags())
	registerCommands(root)

	return root
}

func registerCommands(root *cobra.Command) {
	byPath := map[string]*cobra.Command{"": root}

	for _, spec := range Commands() {
		parentPath, leaf := splitCommandPath(spec.Name)
		parent, ok := byPath[parentPath]
		if !ok {
			panic("cli: command " + spec.Name + " has no parent " + parentPath)
		}

		cmd := &cobra.Command{
			Use:           usageLine(leaf, spec.Args),
			Short:         spec.Short,
			Args:          skipOnVersion(argsRuleFor(spec)),
			SilenceUsage:  true,
			SilenceErrors: true,
			RunE:          runnerFor(spec),
		}
		parent.AddCommand(cmd)
		byPath[spec.Name] = cmd
	}

	for _, spec := range subcommandFlags() {
		cmd, ok := byPath[spec.Command]
		if !ok {
			panic("cli: flag --" + spec.Name + " names an unknown command " + spec.Command)
		}
		registerFlags(cmd.Flags(), []FlagSpec{spec})
	}
}

func registerFlags(set *pflag.FlagSet, specs []FlagSpec) {
	for _, spec := range specs {
		switch spec.Type {
		case FlagString:
			set.StringP(spec.Name, spec.Shorthand, defaultString(spec), spec.Usage)
		case FlagBool:
			set.BoolP(spec.Name, spec.Shorthand, defaultBool(spec), spec.Usage)
		case FlagInt:
			set.IntP(spec.Name, spec.Shorthand, defaultInt(spec), spec.Usage)
		case FlagStringArray:
			set.StringArrayP(spec.Name, spec.Shorthand, defaultStrings(spec), spec.Usage)
		default:
			panic("cli: flag --" + spec.Name + " has an unknown type " + string(spec.Type))
		}
	}
}

func argsRuleFor(spec CommandSpec) cobra.PositionalArgs {
	if spec.Args == "" {
		return func(cmd *cobra.Command, args []string) error {
			if err := cobra.NoArgs(cmd, args); err != nil {
				return UsageError{Msg: err.Error()}
			}

			return nil
		}
	}
	if spec.ExactArgs > 0 {
		return func(cmd *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(spec.ExactArgs)(cmd, args); err != nil {
				return UsageError{Msg: err.Error()}
			}

			return nil
		}
	}
	if spec.MaxArgs > 0 {
		return func(cmd *cobra.Command, args []string) error {
			if err := cobra.MaximumNArgs(spec.MaxArgs)(cmd, args); err != nil {
				return UsageError{Msg: err.Error()}
			}

			return nil
		}
	}

	return cobra.ArbitraryArgs
}

func skipOnVersion(rule cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if versionRequested(cmd) {
			return nil
		}

		return rule(cmd, args)
	}
}

func versionRequested(cmd *cobra.Command) bool {
	on, err := cmd.Flags().GetBool("version")

	return err == nil && on
}

func runnerFor(spec CommandSpec) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		// Not cobra's Version field: its template runs text/template, whose MethodByName keeps every method in the binary
		if versionRequested(cmd) {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "glci %s\n", app.Version())

			return err
		}
		if !spec.Implemented {
			return NotImplementedError{Kind: NotImplementedCommand, Name: spec.Name}
		}
		if name := firstUnimplementedFlag(cmd); name != "" {
			return NotImplementedError{Kind: NotImplementedFlag, Name: name}
		}
		if spec.Name == "diff" {
			if err := diffBaselineUsage(cmd, args); err != nil {
				return err
			}
		}
		if err := offlineRefreshUsage(cmd); err != nil {
			return err
		}
		if err := refuseCheckReport(cmd, spec); err != nil {
			return err
		}
		if !runsSections(cmd, spec) && cmd.Flags().Changed("fixtures") {
			return NotImplementedError{Kind: NotImplementedFlag, Name: "fixtures"}
		}
		if spec.Name != "check" && cmd.Flags().Changed("check-baseline") {
			return NotImplementedError{Kind: NotImplementedFlag, Name: "check-baseline"}
		}
		for _, name := range []string{"docker-host", "pull", "no-cache", "no-artifacts"} {
			if spec.Name != "check" && spec.Name != "run" && cmd.Flags().Changed(name) {
				return NotImplementedError{Kind: NotImplementedFlag, Name: name}
			}
		}
		for _, name := range []string{"concurrency", "no-delay", "workspace", "workspace-source", "pipeline-id", "stage", "no-needs", "manual", "keep-containers", "privileged", "password-command"} {
			if spec.Name != "run" && cmd.Flags().Changed(name) {
				return NotImplementedError{Kind: NotImplementedFlag, Name: name}
			}
		}
		run, ok := runners()[spec.Name]
		if !ok {
			panic("cli: command " + spec.Name + " is marked implemented and has no runner")
		}

		return run(cmd, args)
	}
}

func runners() map[string]func(*cobra.Command, []string) error {
	return map[string]func(*cobra.Command, []string) error{
		"agent start":      runAgentStart,
		"agent status":     runAgentStatus,
		"agent stop":       runAgentStop,
		"baseline check":   runBaselineCheck,
		"baseline write":   runBaselineWrite,
		"check":            runCheck,
		"clean":            runClean,
		"diff":             runDiff,
		"dump":             runDump,
		"graph":            runGraph,
		"includes list":    runIncludesList,
		"includes pin":     runIncludesPin,
		"includes refresh": runIncludesRefresh,
		"includes test":    runIncludesTest,
		"includes why":     runIncludesWhy,
		"init":             runInit,
		"lint":             runLint,
		"list":             runList,
		"matrix":           runMatrix,
		"profiles":         runProfiles,
		"profiles list":    runProfiles,
		"profiles suggest": runProfileSuggest,
		"run":              runRun,
		"secrets export":   secretsCommand(parseSecretsExport),
		"secrets list":     secretsCommand(parseSecretsList),
		"secrets passwd":   secretsCommand(parseSecretsPasswd),
		"secrets rotate":   secretsCommand(parseSecretsRotate),
		"secrets set":      secretsCommand(parseSecretsSet),
		"secrets unset":    secretsCommand(parseSecretsUnset),
		"show":             runShow,
		"tree":             runTree,
		"vars":             runVars,
	}
}

// The set of fixtures and templates of check, ADR-0240; the baseline is keyed by it, SPEC §4.5
func runsSections(cmd *cobra.Command, spec CommandSpec) bool {
	switch spec.Name {
	case "check", "baseline write", "baseline check":
		return true
	case "diff":
		return cmd.Flags().Changed("baseline")
	default:
		return false
	}
}

// Code 4 is the threshold of the checks, SPEC §4.6: a command that cannot return it runs none
func runsChecks(spec CommandSpec) bool {
	return slices.Contains(spec.Codes, ExitCode(OutcomeThreshold))
}

func offlineRefreshUsage(cmd *cobra.Command) error {
	offline, err := cmd.Flags().GetBool("offline")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	refresh, err := cmd.Flags().GetBool("refresh-includes")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	if offline && refresh {
		return UsageError{Msg: "--offline and --refresh-includes are mutually exclusive: --refresh-includes fetches every include, --offline fetches none"}
	}

	return nil
}

func refuseCheckReport(cmd *cobra.Command, spec CommandSpec) error {
	if runsChecks(spec) {
		return nil
	}
	path, err := cmd.Flags().GetString("junit")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	if path != "" {
		return NotImplementedError{Kind: NotImplementedFlag, Name: "junit"}
	}

	return nil
}

// A word that names no command is a job name, SPEC §4.1, ADR-0068
func runDefaultCommand(cmd *cobra.Command, args []string) error {
	for _, spec := range Commands() {
		if spec.Name == DefaultCommand() {
			return runnerFor(spec)(cmd, args)
		}
	}
	panic("cli: the default command " + DefaultCommand() + " is not in the command table")
}

func firstUnimplementedFlag(cmd *cobra.Command) string {
	honoured := make(map[string]bool)
	for _, spec := range Flags() {
		if spec.Implemented {
			honoured[flagKey(spec.Command, spec.Name)] = true
		}
	}
	path := commandPathOf(cmd)

	var names []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if honoured[flagKey(path, f.Name)] || honoured[flagKey("", f.Name)] {
			return
		}
		names = append(names, f.Name)
	})
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return names[0]
}

func flagKey(command, name string) string {
	return command + "\x00" + name
}

func commandPathOf(cmd *cobra.Command) string {
	path := cmd.CommandPath()
	if i := strings.Index(path, " "); i >= 0 {
		return path[i+1:]
	}
	return ""
}

func splitCommandPath(path string) (parent, leaf string) {
	i := strings.LastIndex(path, " ")
	if i < 0 {
		return "", path
	}
	return path[:i], path[i+1:]
}

func usageLine(leaf, args string) string {
	if args == "" {
		return leaf
	}
	return leaf + " " + args
}

func defaultString(spec FlagSpec) string {
	v, ok := spec.Default.(string)
	if !ok {
		panic("cli: flag --" + spec.Name + " is a string with a non-string default")
	}
	return v
}

func defaultBool(spec FlagSpec) bool {
	v, ok := spec.Default.(bool)
	if !ok {
		panic("cli: flag --" + spec.Name + " is a bool with a non-bool default")
	}
	return v
}

func defaultInt(spec FlagSpec) int {
	v, ok := spec.Default.(int)
	if !ok {
		panic("cli: flag --" + spec.Name + " is an int with a non-int default")
	}
	return v
}

func defaultStrings(spec FlagSpec) []string {
	v, ok := spec.Default.([]string)
	if !ok {
		panic("cli: flag --" + spec.Name + " is a list with a non-list default")
	}
	return v
}
