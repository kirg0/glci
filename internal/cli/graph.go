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
	if _, err := checkFlags(cmd); err != nil {
		return err
	}

	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	sink, stream, err := graphSink(cmd)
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
		Counters:   listCounters(res.ListResult),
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
		return graph.WriteASCII, nil
	case "":
		return nil, UsageError{Msg: "flag --format is required: one of dot, mermaid, ascii"}
	default:
		return nil, UsageError{Msg: fmt.Sprintf("invalid value %q for --format: one of dot, mermaid, ascii", format)}
	}
}

func graphSink(cmd *cobra.Command) (events.Sink, *streamFile, error) {
	form, err := outputForm(cmd)
	if err != nil {
		return nil, nil, err
	}
	sink, err := sinkFor(cmd, form, cmd.ErrOrStderr())
	if err != nil {
		return nil, nil, err
	}
	if linear(form) {
		sink = shownOnly{next: sink}
	}

	return withStreamFile(cmd, sink)
}
