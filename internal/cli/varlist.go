package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/events"
)

func runVars(cmd *cobra.Command, _ []string) (err error) {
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
	res, runErr := app.ListVariables(cmd.Context(), opts, em)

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
			"errors":    res.Diags.Len(),
			"warnings":  res.Warnings.Len(),
			"variables": len(res.Listed),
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
