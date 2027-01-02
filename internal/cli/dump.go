package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

func runDump(cmd *cobra.Command, _ []string) (err error) {
	form, err := dumpForm(cmd)
	if err != nil {
		return err
	}
	if _, err := checkFlags(cmd); err != nil {
		return err
	}

	file, files, err := fileFlag(cmd)
	if err != nil {
		return err
	}
	root, err := cmd.Flags().GetString("cwd")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	rawInputs, err := arrayFlag(cmd, "input")
	if err != nil {
		return err
	}
	inputs, err := inputValues(rawInputs)
	if err != nil {
		return err
	}
	inputFiles, err := nonEmptyArrayFlag(cmd, "input-file", "a path to a YAML file of spec:inputs values")
	if err != nil {
		return err
	}

	variables, err := variableFlags(cmd)
	if err != nil {
		return err
	}
	profile, err := profileFlags(cmd)
	if err != nil {
		return err
	}

	allowUnknown, err := cmd.Flags().GetBool("allow-unknown-keys")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	asTemplate, err := asTemplateFlag(cmd)
	if err != nil {
		return err
	}
	explain, explainStyle, err := explainFlag(cmd)
	if err != nil {
		return err
	}
	gitlabVersion, err := cmd.Flags().GetString("gitlab-version")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	refreshIncludes, err := cmd.Flags().GetBool("refresh-includes")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	offline, err := cmd.Flags().GetBool("offline")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}

	sink, stream, err := diagnosticSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	em := events.NewEmitter(sink, nil)

	started := time.Now()
	res, runErr := app.Dump(cmd.Context(), app.DumpOptions{
		LintOptions: app.LintOptions{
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
		},
		Form: form,
	}, em)

	var writeErr error
	if runErr == nil && res.Document != nil {
		if _, err := cmd.OutOrStdout().Write(res.Document); err != nil {
			writeErr = fmt.Errorf("cannot write the dump: %w", err)
		}
	}
	if writeErr == nil {
		writeErr = writeExplain(cmd, res.Explain)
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

	counters := map[string]int{
		"errors":   res.Diags.Len(),
		"warnings": res.Warnings.Len(),
	}

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters:   counters,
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

func dumpForm(cmd *cobra.Command) (app.DumpForm, error) {
	form, err := cmd.Flags().GetString("form")
	if err != nil {
		return "", UsageError{Msg: err.Error()}
	}

	switch form {
	case string(app.FormMerged):
		return app.FormMerged, nil
	case "", string(app.FormTyped):
		return app.FormTyped, nil
	default:
		return "", UsageError{Msg: fmt.Sprintf("invalid value %q for --form: one of merged, typed", form)}
	}
}

func diagnosticSink(cmd *cobra.Command) (events.Sink, *streamFile, error) {
	return eventSink(cmd, cmd.ErrOrStderr())
}
