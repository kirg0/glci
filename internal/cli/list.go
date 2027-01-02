package cli

import (
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func runList(cmd *cobra.Command, _ []string) (err error) {
	if _, err := checkFlags(cmd); err != nil {
		return err
	}

	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	sink, stream, err := outputSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	em := events.NewEmitter(sink, nil)

	started := time.Now()
	res, runErr := app.List(cmd.Context(), opts, em)

	writeErr := writeExplain(cmd, res.Explain)
	if form, err := outputForm(cmd); err == nil && linear(form) {
		report.HiddenListing(cmd.OutOrStdout(), hiddenNames(res.Hidden))
	}

	outcome := OutcomeSuccess
	switch {
	case writeErr != nil:
		outcome = OutcomeEnvironment
	case runErr != nil:
		outcome = runOutcome(runErr)
	case res.Failed():
		outcome = OutcomeConfigInvalid
	}

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters:   listCounters(res),
	})

	switch {
	case writeErr != nil:
		return writeErr
	case outcome == OutcomeSuccess:
		return nil
	default:
		return ReportedError{Outcome: outcome}
	}
}

func listCounters(res app.ListResult) map[string]int {
	counters := map[string]int{
		"errors":   res.Diags.Len(),
		"warnings": res.Warnings.Len(),
		"jobs":     0,
		"stages":   0,
	}
	if r := res.Resolved; r != nil {
		included := 0
		for _, j := range r.Jobs {
			if j.Included {
				included++
			}
		}
		counters["jobs"] = included
		counters["stages"] = len(r.Stages)
	}

	return counters
}

func resolveOptions(cmd *cobra.Command) (app.LintOptions, error) {
	file, files, err := fileFlag(cmd)
	if err != nil {
		return app.LintOptions{}, err
	}
	root, err := cmd.Flags().GetString("cwd")
	if err != nil {
		return app.LintOptions{}, UsageError{Msg: err.Error()}
	}

	rawInputs, err := arrayFlag(cmd, "input")
	if err != nil {
		return app.LintOptions{}, err
	}
	inputs, err := inputValues(rawInputs)
	if err != nil {
		return app.LintOptions{}, err
	}
	inputFiles, err := nonEmptyArrayFlag(cmd, "input-file", "a path to a YAML file of spec:inputs values")
	if err != nil {
		return app.LintOptions{}, err
	}

	variables, err := variableFlags(cmd)
	if err != nil {
		return app.LintOptions{}, err
	}

	profile, err := profileFlags(cmd)
	if err != nil {
		return app.LintOptions{}, err
	}

	allowUnknown, err := cmd.Flags().GetBool("allow-unknown-keys")
	if err != nil {
		return app.LintOptions{}, UsageError{Msg: err.Error()}
	}
	asTemplate, err := asTemplateFlag(cmd)
	if err != nil {
		return app.LintOptions{}, err
	}
	explain, explainStyle, err := explainFlag(cmd)
	if err != nil {
		return app.LintOptions{}, err
	}
	gitlabVersion, err := cmd.Flags().GetString("gitlab-version")
	if err != nil {
		return app.LintOptions{}, UsageError{Msg: err.Error()}
	}
	refreshIncludes, err := cmd.Flags().GetBool("refresh-includes")
	if err != nil {
		return app.LintOptions{}, UsageError{Msg: err.Error()}
	}
	offline, err := cmd.Flags().GetBool("offline")
	if err != nil {
		return app.LintOptions{}, UsageError{Msg: err.Error()}
	}

	return app.LintOptions{
		File:             file,
		Files:            files,
		Root:             root,
		ProfileInput:     profile.input(),
		Inputs:           inputs.Values,
		InputsText:       inputs.Text,
		InputsOrder:      inputs.Order,
		InputFiles:       inputFiles,
		AllowUnknownKeys: allowUnknown,
		AsTemplate:       asTemplate,
		Explain:          explain,
		ExplainStyle:     explainStyle,
		Vars:             variables.Vars,
		VarFiles:         variables.VarFiles,
		NoGit:            variables.NoGit,
		StrictVars:       variables.StrictVars,
		HostEnv:          variables.HostEnv,
		Environ:          variables.Environ,
		GitLabVersion:    gitlabVersion,
		RefreshIncludes:  refreshIncludes,
		Offline:          offline,
		Agent:            keyAgentOf(cmd.Context()),
	}, nil
}

func asTemplateFlag(cmd *cobra.Command) (*bool, error) {
	if !cmd.Flags().Changed("as-template") {
		return nil, nil
	}
	on, err := cmd.Flags().GetBool("as-template")
	if err != nil {
		return nil, UsageError{Msg: err.Error()}
	}

	return &on, nil
}

func hiddenNames(hidden []app.HiddenJob) []string {
	names := make([]string, 0, len(hidden))
	for _, h := range hidden {
		names = append(names, h.Name)
	}

	return names
}

// One literal path is the run as before; anything else is a set, expanded once the root and the mode are known
func fileFlag(cmd *cobra.Command) (string, []string, error) {
	values, err := nonEmptyArrayFlag(cmd, "file", "a path or glob of the pipeline configuration")
	if err != nil {
		return "", nil, err
	}
	if len(values) == 1 && !strings.Contains(values[0], "*") {
		return values[0], nil, nil
	}

	return "", values, nil
}
