package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
)

const agentNotRunning = "glci agent is not running"

type agentPlaceKey struct{}

// Only Execute puts a place into the context: a command built by NewRootCommand alone has no agent to ask
type agentPlace struct {
	dir string
	err error
}

func agentPlaceOf(ctx context.Context) agentPlace {
	if place, ok := ctx.Value(agentPlaceKey{}).(agentPlace); ok {
		return place
	}

	return agentPlace{err: errors.New("no place for the socket of the agent is set")}
}

func keyAgentOf(ctx context.Context) app.KeyAgent {
	place := agentPlaceOf(ctx)
	if place.err != nil {
		return nil
	}

	return app.AgentAt(place.dir)
}

func agentUsage(cmd *cobra.Command) error {
	honoured := []string{"non-interactive", "no-color", "output"}
	if err := refuseFlags(cmd, "one agent serves every project of the user", func(spec FlagSpec) bool {
		return spec.Command == "" && !slices.Contains(honoured, spec.Name)
	}); err != nil {
		return err
	}

	return textOnlyOutput(cmd)
}

func runAgentStart(cmd *cobra.Command, _ []string) error {
	if err := agentUsage(cmd); err != nil {
		return err
	}
	text, err := cmd.Flags().GetString("ttl")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	ttl, err := app.ParseAgentTTL(text)
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	foreground, err := cmd.Flags().GetBool("foreground")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	place := agentPlaceOf(cmd.Context())
	if place.err != nil {
		return place.err
	}

	if foreground {
		var printed error
		err := app.ServeAgent(cmd.Context(), os.Environ(), place.dir, ttl, func(st app.AgentState) {
			_, printed = fmt.Fprintf(cmd.OutOrStdout(), "glci agent started: pid %d, keys are kept until %s\n", st.PID, agentUntil(st))
		})

		return errors.Join(err, printed)
	}

	line, already, err := app.SpawnAgent(cmd.Context(), os.Environ(), place.dir, ttl)
	if err != nil {
		return err
	}
	if line == "" {
		line = "glci agent is already running: " + agentLine(already)
		if cmd.Flags().Changed("ttl") {
			line += "; --ttl is not applied"
		}
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), line)

	return err
}

func runAgentStatus(cmd *cobra.Command, _ []string) error {
	if err := agentUsage(cmd); err != nil {
		return err
	}
	place := agentPlaceOf(cmd.Context())
	if place.err != nil {
		return errors.New(agentNotRunning)
	}
	st, running, err := app.AgentStatus(cmd.Context(), place.dir)
	if err != nil {
		return err
	}
	if !running {
		return errors.New(agentNotRunning)
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "glci agent is running: "+agentLine(st))

	return err
}

func runAgentStop(cmd *cobra.Command, _ []string) error {
	if err := agentUsage(cmd); err != nil {
		return err
	}
	line := agentNotRunning
	if place := agentPlaceOf(cmd.Context()); place.err == nil {
		stopped, err := app.StopAgent(cmd.Context(), place.dir)
		if err != nil {
			return err
		}
		if stopped {
			line = "glci agent stopped"
		}
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), line)

	return err
}

func agentLine(st app.AgentState) string {
	return fmt.Sprintf("pid %d, keys %d, until %s", st.PID, st.Keys, agentUntil(st))
}

func agentUntil(st app.AgentState) string { return st.Until.Local().Format(time.RFC3339) }
