package cli

import (
	"errors"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func runInit(cmd *cobra.Command, _ []string) error {
	honoured := []string{"cwd", "non-interactive", "no-color", "output", "file"}
	if err := refuseFlags(cmd, "it sets up the project from the terminal and GLCI_MASTER_PASSWORD", func(spec FlagSpec) bool {
		return spec.Command == "" && !slices.Contains(honoured, spec.Name)
	}); err != nil {
		return err
	}
	if err := textOnlyOutput(cmd); err != nil {
		return err
	}
	store, err := secretStore(cmd)
	if err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}
	l, err := outputLook(cmd, cmd.OutOrStdout())
	if err != nil {
		return err
	}

	err = app.Init{
		Store: store,
		Lint:  opts,
		Em:    events.NewEmitter(report.NewPretty(cmd.OutOrStdout(), cmd.ErrOrStderr(), l.style, l.depth), nil),
		Ctx:   cmd.Context(),
	}.Run()
	switch {
	case err == nil:
		return nil
	case app.IsSecretStoreError(err):
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "glci: %s\n", err)

		return ReportedError{Outcome: OutcomeSecretStore}
	case errors.As(err, new(errs.List)):
		return ReportedError{Outcome: OutcomeEnvironment}
	default:
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "glci: %s\n", err)

		return ReportedError{Outcome: OutcomeEnvironment}
	}
}
