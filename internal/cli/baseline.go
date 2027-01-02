package cli

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

func runBaselineWrite(cmd *cobra.Command, _ []string) error {
	return runComposition(cmd, "baseline write", flagSource(cmd, "to"), func(_ context.Context, em *events.Emitter, src app.BaselineSource, run app.CompositionRun, counters map[string]int) []Outcome {
		if failed(run) {
			return nil
		}
		entries := run.Compositions()
		if err := app.WriteBaseline(src, entries, em); err != nil {
			counters["errors"]++

			return []Outcome{OutcomeEnvironment}
		}
		counters["entries"] = len(entries)

		return nil
	})
}

func runBaselineCheck(cmd *cobra.Command, _ []string) error {
	return runComposition(cmd, "baseline check", flagSource(cmd, "from"), func(ctx context.Context, em *events.Emitter, src app.BaselineSource, run app.CompositionRun, counters map[string]int) []Outcome {
		entries := run.Compositions()
		counters["entries"] = len(entries)
		verdict, err := app.CompareBaseline(ctx, src, entries, run.Err, em)

		return baselineOutcomes(verdict, err, counters)
	})
}

type compositionStep func(context.Context, *events.Emitter, app.BaselineSource, app.CompositionRun, map[string]int) []Outcome

type compositionSource func(app.LintOptions) (app.BaselineSource, error)

func flagSource(cmd *cobra.Command, pathFlag string) compositionSource {
	return func(opts app.LintOptions) (app.BaselineSource, error) {
		flag, err := baselineFlag(cmd, pathFlag)
		if err != nil {
			return app.BaselineSource{}, err
		}
		src, problems := app.BaselineSourceFor(cmd.Context(), opts, flag)
		if !problems.IsEmpty() {
			return app.BaselineSource{}, errors.New(problems.Error())
		}
		if !src.Set() && !src.Unread {
			return app.BaselineSource{}, UsageError{Msg: "--" + pathFlag + " is required: .glci/config.yml sets no template.baseline"}
		}

		return src, nil
	}
}

func runComposition(cmd *cobra.Command, command string, source compositionSource, step compositionStep) (err error) {
	if _, err := checkFlags(cmd); err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}
	patterns, err := fixturesFlag(cmd)
	if err != nil {
		return err
	}
	opts.Config = app.ReadConfig(cmd.Context(), opts)
	src, err := source(opts)
	if err != nil {
		return err
	}

	if cmd.Flags().Changed("profile") {
		if err := refuseUndefinedProfiles(cmd, opts.Config, []string{opts.Profile}); err != nil {
			return err
		}
	}

	sink, stream, screen, err := checkScreenSink(cmd, tui.ScreenProfiles)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	screen.takeJobs(&opts)

	run := func() error {
		return compositionRun(screen.runContext(cmd), cmd, command, opts, patterns, src, step, events.NewEmitter(sink, nil))
	}
	if screen == nil {
		return run()
	}
	screen.opts.Baseline = src.Shown

	return screen.run(cmd, run)
}

func compositionRun(ctx context.Context, cmd *cobra.Command, command string, opts app.LintOptions, patterns []string, src app.BaselineSource, step compositionStep, em *events.Emitter) error {
	started := time.Now()
	run := app.Compositions(ctx, command, opts, patterns, everyProfile(cmd), em)

	counters := map[string]int{"errors": run.Diags.Len(), "warnings": run.Warnings.Len()}
	outcomes := compositionOutcomes(run)
	var traces setTraces
	for _, sec := range run.Sections {
		label := profileLabel(sec.Profile)
		if sec.Fixture != "" {
			label = "fixture " + strconv.Quote(sec.Fixture) + " " + label
		}
		traces.add(label, sec.Explain)
		counters["errors"] += sec.Diags.Len()
		counters["warnings"] += sec.Warnings.Len()
	}
	writeErr := writeExplain(cmd, traces.text())
	if writeErr != nil {
		outcomes = append(outcomes, OutcomeEnvironment)
	}
	outcomes = append(outcomes, step(ctx, em, src, run, counters)...)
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

// Any flag of the profile names one: the run is that profile alone, ADR-0256 D1
func everyProfile(cmd *cobra.Command) bool {
	flags := cmd.Flags()

	return !flags.Changed("profile") && !flags.Changed("source") && !flags.Changed("ref")
}

func compositionOutcomes(run app.CompositionRun) []Outcome {
	var outcomes []Outcome
	if !run.Diags.IsEmpty() {
		outcomes = append(outcomes, OutcomeConfigInvalid)
	}
	if run.Err != nil {
		outcomes = append(outcomes, runOutcome(run.Err))
	}
	for _, sec := range run.Sections {
		if sec.Err != nil {
			outcomes = append(outcomes, runOutcome(sec.Err))
		}
		if sec.Failed() {
			outcomes = append(outcomes, OutcomeConfigInvalid)
		}
	}

	return outcomes
}

// A baseline of part of the sections would silently drop the pairs that failed
func failed(run app.CompositionRun) bool {
	return len(compositionOutcomes(run)) > 0
}

// Every problem of the file went out as an error event, and counts as one
func baselineOutcomes(v app.BaselineVerdict, err error, counters map[string]int) []Outcome {
	if errors.Is(err, context.Canceled) {
		return []Outcome{OutcomeEnvironment}
	}
	if err != nil {
		var format app.BaselineFormatError
		if errors.As(err, &format) {
			counters["errors"] += len(format.Problems)

			return []Outcome{OutcomeConfigInvalid}
		}
		counters["errors"]++

		return []Outcome{OutcomeEnvironment}
	}
	if !v.Compared {
		return nil
	}
	counters["baseline_diffs"] = v.Diffs
	if v.Drift {
		return []Outcome{OutcomeBaselineDrift}
	}

	return nil
}

func baselineFlag(cmd *cobra.Command, name string) (string, error) {
	if !cmd.Flags().Changed(name) {
		return "", nil
	}
	path, err := cmd.Flags().GetString(name)
	if err != nil {
		return "", UsageError{Msg: err.Error()}
	}
	if path == "" {
		return "", UsageError{Msg: "--" + name + " needs a path"}
	}

	return path, nil
}
