package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui"
)

func runMatrix(cmd *cobra.Command, args []string) (err error) {
	if cmd.Flags().Changed("profile") && len(args) > 0 {
		return UsageError{Msg: "--profile and profile arguments are mutually exclusive"}
	}
	// Before the output files: a usage error must not truncate the report of the previous run
	flags, err := checkFlags(cmd)
	if err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}
	names := args
	if cmd.Flags().Changed("profile") {
		names = []string{opts.Profile}
	}

	opts.Config = app.ReadConfig(cmd.Context(), opts)
	if err := refuseUndefinedProfiles(cmd, opts.Config, names); err != nil {
		return err
	}

	sink, stream, screen, err := matrixSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	screen.takeJobs(&opts)

	junit, err := junitReport(cmd, "matrix")
	if err != nil {
		return err
	}
	defer junit.discard()
	em := events.NewEmitter(events.Tee(sink, junit.sink()), nil)

	run := func() error { return matrixRun(screen.runContext(cmd), cmd, opts, flags, names, junit, em) }
	if screen == nil {
		return run()
	}

	return screen.run(cmd, run)
}

func matrixRun(ctx context.Context, cmd *cobra.Command, opts app.LintOptions, flags app.CheckFlags, names []string, junit *junitFile, em *events.Emitter) error {
	started := time.Now()
	res := app.Matrix(ctx, opts, flags, names, em)

	counters := map[string]int{
		"errors":        res.Diags.Len(),
		"warnings":      res.Warnings.Len(),
		"checks_failed": 0,
		"profiles":      len(res.Columns),
	}
	var outcomes []Outcome
	if !res.Diags.IsEmpty() {
		outcomes = append(outcomes, OutcomeConfigInvalid)
	}
	if res.Err != nil {
		outcomes = append(outcomes, runOutcome(res.Err))
	}
	var traces setTraces
	for _, col := range res.Columns {
		traces.add(profileLabel(col.Profile), col.Explain)
		outcomes = append(outcomes, checkOutcomes(col.CheckResult, col.Err)...)
		counters["checks_failed"] += checksFailed(col.CheckResult)
		counters["errors"] += col.Diags.Len()
		counters["warnings"] += col.Warnings.Len()
	}
	outcomes = append(outcomes, checkOutcomes(res.Set, res.SetErr)...)
	counters["checks_failed"] += checksFailed(res.Set)
	writeErr := errors.Join(writeExplain(cmd, traces.text()), junit.write(app.CheckResultCrosses(res.FailOn()), app.BaselineDiffDrifts(app.BaselineVerdict{}), res.Mask()))
	if writeErr != nil {
		outcomes = append(outcomes, OutcomeEnvironment)
	}
	outcome := CombinedOutcome(outcomes...)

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

func matrixSink(cmd *cobra.Command) (events.Sink, *streamFile, *screenRun, error) {
	return profilesSink(cmd, nil, func(sink events.Sink, out io.Writer, l look) events.Sink {
		return &tableSink{next: sink, out: out, letters: l.style == report.Letters, depth: l.depth}
	})
}

// The screen would swallow the refusal on stderr, ADR-0286 D1; plain output reports it from the run as before
func refuseUndefinedProfiles(cmd *cobra.Command, conf *app.ConfigSnapshot, names []string) error {
	form, err := screenForm(cmd)
	if err != nil || form != "tui" {
		return err
	}
	missing := conf.Undefined(names)
	if missing.IsEmpty() {
		return nil
	}
	msgs := make([]string, 0, missing.Len())
	for _, e := range missing.Errs {
		msgs = append(msgs, e.Msg)
	}

	return UsageError{Msg: strings.Join(msgs, "\n")}
}

func profilesSink(cmd *cobra.Command, pair *tui.DiffPair, table func(events.Sink, io.Writer, look) events.Sink) (events.Sink, *streamFile, *screenRun, error) {
	out := cmd.OutOrStdout()
	form, err := screenForm(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	if form == "tui" {
		screen, err := newScreenRun(cmd, out, tui.ScreenProfiles)
		if err != nil {
			return nil, nil, nil, err
		}
		screen.opts.Diff = pair
		sink, stream, err := withStreamFile(cmd, screen)

		return sink, stream, screen, err
	}
	sink, err := sinkFor(cmd, form, out)
	if err != nil {
		return nil, nil, nil, err
	}
	if table != nil && linear(form) {
		l, lookErr := lookOf(cmd, form, out)
		if lookErr != nil {
			return nil, nil, nil, lookErr
		}
		sink = table(sink, out, l)
	}
	sink, stream, err := withStreamFile(cmd, sink)

	return sink, stream, nil, err
}

// The table needs every column, so the sections are held until the end of the run and follow the table
type tableSink struct {
	mu      sync.Mutex
	next    events.Sink
	out     io.Writer
	letters bool
	depth   report.ColorDepth
	columns []tui.MatrixColumn
	held    []events.Event
}

func (s *tableSink) Emit(ev events.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch d := ev.Data.(type) {
	case events.RunStarted:
		s.next.Emit(ev)
	case events.ProfileStarted:
		s.columns = append(s.columns, tui.MatrixColumn{Profile: d.Profile})
		s.held = append(s.held, ev)
	case events.PipelineResolved:
		if n := len(s.columns); n > 0 && s.columns[n-1].Profile == d.Profile {
			s.columns[n-1].Resolved = &d
		}
	case events.PipelineFinished:
		if len(s.columns) > 0 {
			_, _ = io.WriteString(s.out, tui.RenderMatrixColored(s.columns, s.letters, s.depth)+"\n")
		}
		for _, held := range s.held {
			s.next.Emit(held)
		}
		s.held = nil
		s.next.Emit(ev)
	default:
		s.held = append(s.held, ev)
	}
}
