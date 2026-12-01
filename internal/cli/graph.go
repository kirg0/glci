package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/graph"
)

func runGraph(cmd *cobra.Command, _ []string) (err error) {
	write, err := graphFormat(cmd)
	if err != nil {
		return err
	}
	if err := graphRefusesStream(cmd); err != nil {
		return err
	}
	if _, err := checkFlags(cmd); err != nil {
		return err
	}

	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	sink, stream, err := diagnosticSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	em := events.NewEmitter(sink, nil)

	started := time.Now()
	res, runErr := app.Graph(cmd.Context(), opts, em)

	var writeErr error
	if runErr == nil && !res.Failed() {
		if err := write(cmd.OutOrStdout(), res.Graph); err != nil {
			writeErr = fmt.Errorf("cannot write the graph: %w", err)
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

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters:   graphCounters(res),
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

func graphFormat(cmd *cobra.Command) (func(io.Writer, *graph.Graph) error, error) {
	format, err := cmd.Flags().GetString("format")
	if err != nil {
		return nil, UsageError{Msg: err.Error()}
	}

	switch format {
	case "dot":
		return graph.WriteDOT, nil
	case "mermaid":
		return graph.WriteMermaid, nil
	case "ascii":
		return nil, NotImplementedError{Kind: NotImplementedValue, Name: "format", Value: format}
	case "":
		return nil, UsageError{Msg: "flag --format is required: one of dot, mermaid"}
	default:
		return nil, UsageError{Msg: fmt.Sprintf("invalid value %q for --format: one of dot, mermaid", format)}
	}
}

func graphRefusesStream(cmd *cobra.Command) error {
	form, err := cmd.Flags().GetString("output")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	if form == "json" {
		return NotImplementedError{Kind: NotImplementedValue, Name: "output", Value: form}
	}
	path, err := cmd.Flags().GetString("json")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	if path != "" {
		return NotImplementedError{Kind: NotImplementedFlag, Name: "json"}
	}

	return nil
}

func graphCounters(res app.GraphResult) map[string]int {
	var jobs, stages int
	if g := res.Graph; g != nil {
		jobs, stages = len(g.Nodes), len(g.Stages)
	}

	return map[string]int{
		"errors":   res.Diags.Len(),
		"warnings": res.Warnings.Len(),
		"jobs":     jobs,
		"stages":   stages,
	}
}
