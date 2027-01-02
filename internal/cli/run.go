package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

func runRun(cmd *cobra.Command, args []string) (err error) {
	flags, err := checkFlags(cmd)
	if err != nil {
		return err
	}
	rf, err := runFlags(cmd)
	if err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	sink, stream, screen, err := checkScreenSink(cmd, tui.ScreenRun)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	screen.takeJobs(&opts)
	opened, err := junitReport(cmd, "run")
	if err != nil {
		return err
	}
	defer opened.discard()
	nextReport := junitReports(cmd, "run", opened)

	ctx := screen.runContext(cmd)
	term := app.StdTerminal(ctx)
	flags.NonInteractive = flags.NonInteractive || !term.IsTerminal()
	// The screen owns the terminal: no prompt, and the job console would tear its alt screen
	if screen != nil {
		term, rf.Output = nil, nil
	}
	run := func(job string) error {
		names, rf := args, rf
		if job != "" {
			names, rf.PlayNamed = []string{job}, true
		}
		junit, err := nextReport()
		if err != nil {
			return err
		}
		defer junit.discard()

		return runCheckedWith(ctx, cmd, sink, junit, app.BaselineSource{}, func(em *events.Emitter) (app.CheckResult, checkedExtra, error) {
			res, err := app.Run(ctx, opts, flags, rf, names, term, em)
			extra := checkedExtra{testSuites: res.TestSuites}
			if res.FailedJobs > 0 {
				extra.outcomes = append(extra.outcomes, OutcomeJobFailed)
			}

			return res.CheckResult, extra, err
		})
	}
	if screen == nil {
		return run("")
	}

	return screen.repeat(cmd, run)
}

func runFlags(cmd *cobra.Command) (app.RunFlags, error) {
	var rf app.RunFlags
	if cmd.Flags().Changed("concurrency") {
		n, err := cmd.Flags().GetInt("concurrency")
		if err != nil {
			return app.RunFlags{}, UsageError{Msg: err.Error()}
		}
		if n < 1 {
			return app.RunFlags{}, UsageError{Msg: fmt.Sprintf("flag --concurrency must be at least 1, got %d", n)}
		}
		rf.Concurrency = n
	}
	noDelay, err := cmd.Flags().GetBool("no-delay")
	if err != nil {
		return app.RunFlags{}, UsageError{Msg: err.Error()}
	}
	rf.NoDelay = noDelay
	if cmd.Flags().Changed("stage") {
		if rf.Stage, err = cmd.Flags().GetString("stage"); err != nil {
			return app.RunFlags{}, UsageError{Msg: err.Error()}
		}
		if rf.Stage == "" {
			return app.RunFlags{}, UsageError{Msg: `invalid value "" for --stage: a stage name`}
		}
	}
	if rf.NoNeeds, err = cmd.Flags().GetBool("no-needs"); err != nil {
		return app.RunFlags{}, UsageError{Msg: err.Error()}
	}
	if rf.Manual, err = nonEmptyArrayFlag(cmd, "manual", "a job name"); err != nil {
		return app.RunFlags{}, err
	}
	if rf.KeepContainers, err = cmd.Flags().GetBool("keep-containers"); err != nil {
		return app.RunFlags{}, UsageError{Msg: err.Error()}
	}
	if rf.Privileged, err = cmd.Flags().GetBool("privileged"); err != nil {
		return app.RunFlags{}, UsageError{Msg: err.Error()}
	}
	if cmd.Flags().Changed("workspace") {
		raw, err := cmd.Flags().GetString("workspace")
		if err != nil {
			return app.RunFlags{}, UsageError{Msg: err.Error()}
		}
		if rf.Workspace, err = app.ParseWorkspaceMode(raw); err != nil {
			return app.RunFlags{}, UsageError{Msg: err.Error()}
		}
	}
	if cmd.Flags().Changed("workspace-source") {
		raw, err := cmd.Flags().GetString("workspace-source")
		if err != nil {
			return app.RunFlags{}, UsageError{Msg: err.Error()}
		}
		if rf.WorkspaceSource, err = app.ParseWorkspaceSource(raw); err != nil {
			return app.RunFlags{}, UsageError{Msg: err.Error()}
		}
	}
	if cmd.Flags().Changed("pipeline-id") {
		n, err := cmd.Flags().GetInt("pipeline-id")
		if err != nil {
			return app.RunFlags{}, UsageError{Msg: err.Error()}
		}
		if n < 1 {
			return app.RunFlags{}, UsageError{Msg: fmt.Sprintf("flag --pipeline-id must be at least 1, got %d", n)}
		}
		rf.PipelineID = n
	}
	form, err := outputForm(cmd)
	if err != nil {
		return app.RunFlags{}, err
	}
	if form != formJSONBrief {
		rf.Output = cmd.ErrOrStderr()
	}

	return rf, nil
}
