package cli

import (
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/events"
)

func runClean(cmd *cobra.Command, _ []string) (err error) {
	honoured := []string{"cwd", "no-color", "output", "json"}
	if err := refuseFlags(cmd, "it removes the local caches and reads no configuration", func(spec FlagSpec) bool {
		return spec.Command == "" && !slices.Contains(honoured, spec.Name)
	}); err != nil {
		return err
	}
	all, err := cmd.Flags().GetBool("all")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	root, err := cmd.Flags().GetString("cwd")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}

	sink, stream, err := outputSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	em := events.NewEmitter(sink, nil)

	started := time.Now()
	res := app.Clean(cmd.Context(), commandPathOf(cmd), app.CleanOptions{
		Root:     root,
		All:      all,
		CacheDir: os.Getenv(config.CacheDirEnv),
	}, em)

	outcome := OutcomeSuccess
	if res.Err != nil {
		outcome = OutcomeEnvironment
	}
	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters: map[string]int{
			"errors":  res.Failed,
			"removed": len(res.Removed),
		},
	})

	if outcome == OutcomeSuccess {
		return nil
	}

	return ReportedError{Outcome: outcome}
}
