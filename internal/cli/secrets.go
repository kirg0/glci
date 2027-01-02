package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

func secretStore(cmd *cobra.Command) (app.SecretStore, error) {
	root, err := cmd.Flags().GetString("cwd")
	if err != nil {
		return app.SecretStore{}, UsageError{Msg: err.Error()}
	}
	nonInteractive, err := cmd.Flags().GetBool("non-interactive")
	if err != nil {
		return app.SecretStore{}, UsageError{Msg: err.Error()}
	}

	return app.SecretStore{
		Root:           root,
		Environ:        os.Environ(),
		NonInteractive: nonInteractive,
		Term:           terminalOf(cmd.Context()),
		StdoutTerminal: app.StdoutIsTerminal,
		In:             cancelReader{ctx: cmd.Context(), r: cmd.InOrStdin()},
		Out:            cmd.OutOrStdout(),
		Prompt:         cmd.ErrOrStderr(),
		Now:            time.Now,
		Ctx:            cmd.Context(),
		Agent:          keyAgentOf(cmd.Context()),
	}, nil
}

// A read blocked on the terminal is abandoned on cancellation, the bytes it gets later are dropped
type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (c cancelReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	type read struct {
		n   int
		err error
	}
	buf := make([]byte, len(p))
	done := make(chan read, 1)
	go func() {
		n, err := c.r.Read(buf)
		done <- read{n: n, err: err}
	}()
	select {
	case r := <-done:
		copy(p, buf[:r.n])

		return r.n, r.err
	case <-c.ctx.Done():
		return 0, c.ctx.Err()
	}
}

type secretsAction func(app.SecretStore) error

// parse refuses the command line before the --json file is created: a usage error must not truncate the previous stream
func secretsCommand(parse func(cmd *cobra.Command, args []string) (secretsAction, error)) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		honoured := []string{"cwd", "non-interactive", "no-color", "output", "json"}
		if err := refuseFlags(cmd, "it manages the secret store", func(spec FlagSpec) bool {
			return spec.Command == "" && !slices.Contains(honoured, spec.Name)
		}); err != nil {
			return err
		}
		act, err := parse(cmd, args)
		if err != nil {
			return err
		}

		return runSecrets(cmd, act)
	}
}

func runSecrets(cmd *cobra.Command, act secretsAction) (err error) {
	store, err := secretStore(cmd)
	if err != nil {
		return err
	}
	form, err := outputForm(cmd)
	if err != nil {
		return err
	}
	sink, err := formSink(cmd, cmd.OutOrStdout())
	if err != nil {
		return err
	}
	if ndjson(form) {
		store.Out = io.Discard
	} else {
		sink = events.Tee()
	}
	sink, stream, err := withStreamFile(cmd, sink)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	store.Events = events.NewEmitter(sink, nil)

	started := time.Now()
	runErr := store.Run(commandPathOf(cmd), act)

	outcome, failures := OutcomeSuccess, 0
	switch {
	case runErr == nil:
	case app.IsSecretStoreError(runErr):
		outcome, failures = OutcomeSecretStore, 1
	case cmd.Context().Err() != nil:
		outcome = OutcomeEnvironment
	default:
		outcome, failures = OutcomeEnvironment, 1
	}
	store.Events.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters:   map[string]int{"errors": failures},
	})

	if runErr == nil {
		return nil
	}
	if !ndjson(form) {
		Report(cmd.ErrOrStderr(), runErr)
	}

	return ReportedError{Outcome: outcome}
}

func parseSecretsList(*cobra.Command, []string) (secretsAction, error) {
	return app.SecretStore.List, nil
}

func parseSecretsSet(cmd *cobra.Command, args []string) (secretsAction, error) {
	fromFile, err := cmd.Flags().GetString("from-file")
	if err != nil {
		return nil, UsageError{Msg: err.Error()}
	}
	if cmd.Flags().Changed("from-file") && fromFile == "" {
		return nil, UsageError{Msg: "invalid value \"\" for --from-file: a path is required"}
	}
	name := args[0]
	if err := app.CheckSecretName(name); err != nil {
		return nil, err
	}

	return func(s app.SecretStore) error { return s.Set(name, fromFile) }, nil
}

func parseSecretsUnset(_ *cobra.Command, args []string) (secretsAction, error) {
	return func(s app.SecretStore) error { return s.Unset(args[0]) }, nil
}

func parseSecretsPasswd(cmd *cobra.Command, _ []string) (secretsAction, error) {
	if !cmd.Flags().Changed("kdf-memory") {
		return func(s app.SecretStore) error { return s.Passwd(nil) }, nil
	}
	memory, err := cmd.Flags().GetInt("kdf-memory")
	if err != nil {
		return nil, UsageError{Msg: err.Error()}
	}
	if _, err := app.KDFMemory(memory); err != nil {
		return nil, err
	}

	return func(s app.SecretStore) error { return s.Passwd(&memory) }, nil
}

func parseSecretsRotate(*cobra.Command, []string) (secretsAction, error) {
	return app.SecretStore.Rotate, nil
}

func parseSecretsExport(cmd *cobra.Command, _ []string) (secretsAction, error) {
	form, err := outputForm(cmd)
	if err != nil {
		return nil, err
	}
	if ndjson(form) {
		return nil, UsageError{Msg: fmt.Sprintf("--output %s does not apply to command %q: it prints the secrets to a terminal only", form, commandPathOf(cmd))}
	}
	format, err := cmd.Flags().GetString("format")
	if err != nil {
		return nil, UsageError{Msg: err.Error()}
	}
	nonInteractive, err := cmd.Flags().GetBool("non-interactive")
	if err != nil {
		return nil, UsageError{Msg: err.Error()}
	}
	if err := app.CheckExport(format, nonInteractive); err != nil {
		return nil, err
	}

	return func(s app.SecretStore) error { return s.Export(format) }, nil
}

func textOnlyOutput(cmd *cobra.Command) error {
	form, err := outputForm(cmd)
	if err != nil {
		return err
	}

	return textOnlyForm(cmd, form)
}

func textOnlyForm(cmd *cobra.Command, form string) error {
	if _, err := sinkFor(cmd, form, io.Discard); err != nil {
		return err
	}
	if ndjson(form) {
		return NotImplementedError{Kind: NotImplementedValue, Name: "output", Value: form}
	}

	return nil
}
