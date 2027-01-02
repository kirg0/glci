package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func runLint(cmd *cobra.Command, _ []string) (err error) {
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

	sink, stream, err := outputSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	em := events.NewEmitter(sink, nil)

	started := time.Now()
	res, runErr := app.Lint(cmd.Context(), app.LintOptions{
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
	}, em)

	writeErr := writeExplain(cmd, res.Explain)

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
		Counters: map[string]int{
			"errors":   res.Diags.Len(),
			"warnings": res.Warnings.Len(),
		},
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

func writeExplain(cmd *cobra.Command, trace []byte) error {
	if len(trace) == 0 {
		return nil
	}
	if _, err := cmd.ErrOrStderr().Write(trace); err != nil {
		return fmt.Errorf("cannot write the resolution trace: %w", err)
	}

	return nil
}

func statusOf(o Outcome) string {
	if o == OutcomeSuccess {
		return "success"
	}

	return "failed"
}

func outputSink(cmd *cobra.Command) (events.Sink, *streamFile, error) {
	return eventSink(cmd, cmd.OutOrStdout())
}

func eventSink(cmd *cobra.Command, out io.Writer) (events.Sink, *streamFile, error) {
	sink, err := formSink(cmd, out)
	if err != nil {
		return nil, nil, err
	}

	return withStreamFile(cmd, sink)
}

func withStreamFile(cmd *cobra.Command, sink events.Sink) (events.Sink, *streamFile, error) {
	path, err := cmd.Flags().GetString("json")
	if err != nil {
		return nil, nil, UsageError{Msg: err.Error()}
	}
	if path == "" {
		return sink, nil, nil
	}
	stream, err := createStream(path)
	if err != nil {
		return nil, nil, err
	}

	return events.Tee(sink, watchStream(cmd, events.NewNDJSON(stream), stream)), stream, nil
}

func outputForm(cmd *cobra.Command) (string, error) {
	form, err := cmd.Flags().GetString("output")
	if err != nil {
		return "", UsageError{Msg: err.Error()}
	}
	if form == "tui" && !hasScreen(cmd) {
		form = "plain"
	}

	return form, nil
}

func formSink(cmd *cobra.Command, out io.Writer) (events.Sink, error) {
	form, err := outputForm(cmd)
	if err != nil {
		return nil, err
	}

	return sinkFor(cmd, form, out)
}

func sinkFor(cmd *cobra.Command, form string, out io.Writer) (events.Sink, error) {
	switch form {
	case "", "plain", "pretty":
		l, err := lookOf(cmd, form, out)
		if err != nil {
			return nil, err
		}

		return report.NewPretty(out, cmd.ErrOrStderr(), l.style, l.depth), nil
	case "json":
		return watchStream(cmd, events.NewNDJSON(out), nil), nil
	case formJSONBrief:
		return watchStream(cmd, events.Brief(events.NewNDJSON(out)), nil), nil
	case "tui":
		return nil, NotImplementedError{Kind: NotImplementedValue, Name: "output", Value: form}
	default:
		return nil, UsageError{Msg: fmt.Sprintf("invalid value %q for --output: one of tui, pretty, plain, json, json-brief", form)}
	}
}
