package cli

import (
	"context"
	"io"
	"slices"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

// Ahead of the --junit refusal, which every command without checks shares, ADR-0255
func diffBaselineUsage(cmd *cobra.Command, args []string) error {
	if !cmd.Flags().Changed("baseline") {
		return nil
	}
	if len(args) > 0 {
		return UsageError{Msg: "--baseline and profile arguments are mutually exclusive"}
	}
	_, err := baselineFlag(cmd, "baseline")

	return err
}

func runBaselineDiff(cmd *cobra.Command) error {
	form, err := screenForm(cmd)
	if err != nil {
		return err
	}
	plain := linear(form)

	return runComposition(cmd, "diff", revisionSource(cmd), func(ctx context.Context, em *events.Emitter, src app.BaselineSource, run app.CompositionRun, counters map[string]int) []Outcome {
		entries := run.Compositions()
		counters["entries"] = len(entries)
		verdict, err := app.CompareBaseline(ctx, src, entries, run.Err, em)
		if plain && verdict.Compared && verdict.Diffs == 0 {
			_, _ = io.WriteString(cmd.OutOrStdout(), "no differences from baseline "+strconv.Quote(src.Shown)+"\n")
		}

		return slices.DeleteFunc(baselineOutcomes(verdict, err, counters), func(o Outcome) bool {
			return o == OutcomeBaselineDrift
		})
	})
}

func revisionSource(cmd *cobra.Command) compositionSource {
	return func(opts app.LintOptions) (app.BaselineSource, error) {
		value, err := baselineFlag(cmd, "baseline")
		if err != nil {
			return app.BaselineSource{}, err
		}
		src, problems := app.DiffBaselineSource(cmd.Context(), opts, value)
		if !problems.IsEmpty() {
			return app.BaselineSource{}, UsageError{Msg: problems.Error()}
		}

		return src, nil
	}
}
