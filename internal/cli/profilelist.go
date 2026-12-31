package cli

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

func runProfiles(cmd *cobra.Command, _ []string) (err error) {
	if err := refuseRunProfile(cmd, "it lists the declared profiles"); err != nil {
		return err
	}
	if _, err := checkFlags(cmd); err != nil {
		return err
	}

	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	sink, stream, screen, err := profilesSink(cmd, nil, nil)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()

	run := func() error { return listProfiles(screen.runContext(cmd), cmd, opts, events.NewEmitter(sink, nil)) }
	if screen == nil {
		return run()
	}

	return screen.run(cmd, run)
}

func listProfiles(ctx context.Context, cmd *cobra.Command, opts app.LintOptions, em *events.Emitter) error {
	started := time.Now()
	res := app.ListProfiles(ctx, commandPathOf(cmd), opts, em)

	var outcomes []Outcome
	if !res.Diags.IsEmpty() {
		outcomes = append(outcomes, OutcomeConfigInvalid)
	}
	if res.Err != nil {
		outcomes = append(outcomes, runOutcome(res.Err))
	}
	outcome := CombinedOutcome(outcomes...)

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters: map[string]int{
			"errors":   res.Diags.Len(),
			"warnings": res.Warnings.Len(),
			"profiles": len(res.Listed),
		},
	})

	if outcome == OutcomeSuccess {
		return nil
	}

	return ReportedError{Outcome: outcome}
}

func refuseRunProfile(cmd *cobra.Command, reason string) error {
	runProfile := []string{"profile", "source", "ref", "base-ref", "changed"}

	return refuseFlags(cmd, reason, func(spec FlagSpec) bool { return slices.Contains(runProfile, spec.Name) })
}

func refuseFlags(cmd *cobra.Command, reason string, foreign func(FlagSpec) bool) error {
	for _, spec := range Flags() {
		// --version=true exits before any command runs, so only --version=false reaches here: an off switch, not a foreign flag
		if spec.Name == "version" {
			continue
		}
		if foreign(spec) && cmd.Flags().Changed(spec.Name) {
			return UsageError{Msg: fmt.Sprintf("flag --%s does not apply to command %q: %s", spec.Name, commandPathOf(cmd), reason)}
		}
	}

	return nil
}
