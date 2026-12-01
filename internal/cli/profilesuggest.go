package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

// The document takes stdout, so the events go to stderr whole, ADR-0124
func runProfileSuggest(cmd *cobra.Command, _ []string) (err error) {
	if err := refuseRunProfile(cmd, "it generates the profiles from the rules"); err != nil {
		return err
	}
	if _, err := checkFlags(cmd); err != nil {
		return err
	}
	limit, err := cmd.Flags().GetInt("max")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	if limit < 0 {
		return UsageError{Msg: fmt.Sprintf("flag --max must not be negative, got %d", limit)}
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
	res := app.SuggestProfiles(cmd.Context(), commandPathOf(cmd), opts, limit, em)

	outcome := OutcomeSuccess
	switch {
	case res.Err != nil:
		outcome = OutcomeEnvironment
	case !res.Diags.IsEmpty():
		outcome = OutcomeConfigInvalid
	}

	var writeErr error
	if outcome == OutcomeSuccess {
		writeErr = writeSuggested(cmd, res.Suggested)
		if writeErr != nil {
			outcome = OutcomeEnvironment
		}
	}

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters: map[string]int{
			"errors":           res.Diags.Len(),
			"warnings":         res.Warnings.Len(),
			"profiles":         len(res.Suggested),
			"branches_covered": res.Covered,
			"branches_total":   res.Total,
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

func writeSuggested(cmd *cobra.Command, suggested []events.ProfileSuggested) error {
	doc, err := report.SuggestedProfiles(suggested)
	if err == nil {
		_, err = cmd.OutOrStdout().Write(doc)
	}
	if err != nil {
		return fmt.Errorf("cannot write the suggested profiles: %w", err)
	}

	return nil
}
