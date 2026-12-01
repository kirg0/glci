package cli

import (
	"context"
	"time"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/tui"
)

func runShow(cmd *cobra.Command, args []string) (err error) {
	if _, err := checkFlags(cmd); err != nil {
		return err
	}

	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	sink, stream, screen, err := showScreenSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()

	run := func() error { return showJob(screen.runContext(cmd), cmd, opts, args[0], sink) }
	if screen == nil {
		return run()
	}

	return screen.run(cmd, run)
}

func showJob(ctx context.Context, cmd *cobra.Command, opts app.LintOptions, name string, sink events.Sink) error {
	em := events.NewEmitter(sink, nil)

	started := time.Now()
	res, runErr := app.Show(ctx, opts, name, em)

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

func showScreenSink(cmd *cobra.Command) (events.Sink, *streamFile, *screenRun, error) {
	form, err := screenForm(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	if form != "tui" {
		sink, err := sinkFor(cmd, form, cmd.OutOrStdout())
		if err != nil {
			return nil, nil, nil, err
		}
		if linear(form) {
			sink = shownOnly{next: sink}
		}
		sink, stream, err := withStreamFile(cmd, sink)

		return sink, stream, nil, err
	}

	screen, err := newScreenRun(cmd, cmd.OutOrStdout(), tui.ScreenJob)
	if err != nil {
		return nil, nil, nil, err
	}
	sink, stream, err := withStreamFile(cmd, screen)

	return sink, stream, screen, err
}

type shownOnly struct {
	next events.Sink
}

func (s shownOnly) Emit(ev events.Event) {
	if r, ok := ev.Data.(events.PipelineResolved); ok && r.Created {
		return
	}
	s.next.Emit(ev)
}
