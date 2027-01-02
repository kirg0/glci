package cli

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui"
)

func runDiff(cmd *cobra.Command, args []string) (err error) {
	if cmd.Flags().Changed("baseline") {
		return runBaselineDiff(cmd)
	}
	switch {
	case cmd.Flags().Changed("profile"):
		return UsageError{Msg: "--profile and profile arguments are mutually exclusive"}
	case len(args) != 2:
		return UsageError{Msg: "diff needs two profiles: glci diff A B"}
	case args[0] == args[1]:
		return UsageError{Msg: "diff needs two different profiles"}
	}
	if _, err := checkFlags(cmd); err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	opts.Config = app.ReadConfig(cmd.Context(), opts)
	if err := refuseUndefinedProfiles(cmd, opts.Config, args); err != nil {
		return err
	}

	sink, stream, screen, err := profilesSink(cmd, &tui.DiffPair{A: args[0], B: args[1]}, func(sink events.Sink, out io.Writer, l look) events.Sink {
		return &diffTableSink{next: sink, out: out, letters: l.style == report.Letters, depth: l.depth}
	})
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	screen.takeJobs(&opts)

	run := func() error {
		return diffRun(screen.runContext(cmd), cmd, opts, args[0], args[1], events.NewEmitter(sink, nil))
	}
	if screen == nil {
		return run()
	}

	return screen.run(cmd, run)
}

func diffRun(ctx context.Context, cmd *cobra.Command, opts app.LintOptions, a, b string, em *events.Emitter) error {
	started := time.Now()
	res := app.Diff(ctx, opts, a, b, em)

	counters := map[string]int{
		"errors":   res.Diags.Len(),
		"warnings": res.Warnings.Len(),
		"profiles": len(res.Columns),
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
		if col.Err != nil {
			outcomes = append(outcomes, runOutcome(col.Err))
		}
		if col.Failed() {
			outcomes = append(outcomes, OutcomeConfigInvalid)
		}
		counters["errors"] += col.Diags.Len()
		counters["warnings"] += col.Warnings.Len()
	}
	writeErr := writeExplain(cmd, traces.text())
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

// Profile sections have nothing to show without checks; their diagnostics follow the table
type diffTableSink struct {
	mu       sync.Mutex
	next     events.Sink
	out      io.Writer
	letters  bool
	depth    report.ColorDepth
	diff     *events.ProfileDiff
	resolved map[string]*events.PipelineResolved
	held     []events.Event
}

func (s *diffTableSink) Emit(ev events.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch d := ev.Data.(type) {
	case events.RunStarted:
		s.next.Emit(ev)
	case events.ProfileStarted:
	case events.PipelineResolved:
		if s.resolved == nil {
			s.resolved = map[string]*events.PipelineResolved{}
		}
		s.resolved[d.Profile] = &d
	case events.ProfileDiff:
		s.diff = &d
	case events.PipelineFinished:
		if s.diff != nil {
			table := tui.RenderDiffColored(*s.diff, s.resolved[s.diff.A], s.resolved[s.diff.B], s.letters, s.depth)
			_, _ = io.WriteString(s.out, table+"\n")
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
