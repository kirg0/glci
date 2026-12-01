package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/app"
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
		Term:           app.StdTerminal(cmd.Context()),
		StdoutTerminal: app.StdoutIsTerminal,
		In:             cancelReader{ctx: cmd.Context(), r: cmd.InOrStdin()},
		Out:            cmd.OutOrStdout(),
		Prompt:         cmd.ErrOrStderr(),
		Now:            time.Now,
		Ctx:            cmd.Context(),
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

func secretsCommand(run func(cmd *cobra.Command, args []string, store app.SecretStore) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		honoured := []string{"cwd", "non-interactive", "no-color", "output"}
		if err := refuseFlags(cmd, "it manages the secret store", func(spec FlagSpec) bool {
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
		err = run(cmd, args, store)
		if err != nil && app.IsSecretStoreError(err) {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "glci: %s\n", err)

			return ReportedError{Outcome: OutcomeSecretStore}
		}

		return err
	}
}

func runSecretsList(_ *cobra.Command, _ []string, store app.SecretStore) error {
	return store.List()
}

func runSecretsSet(cmd *cobra.Command, args []string, store app.SecretStore) error {
	fromFile, err := cmd.Flags().GetString("from-file")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	if cmd.Flags().Changed("from-file") && fromFile == "" {
		return UsageError{Msg: "invalid value \"\" for --from-file: a path is required"}
	}

	return store.Set(args[0], fromFile)
}

func runSecretsUnset(_ *cobra.Command, args []string, store app.SecretStore) error {
	return store.Unset(args[0])
}

func runSecretsPasswd(cmd *cobra.Command, _ []string, store app.SecretStore) error {
	if !cmd.Flags().Changed("kdf-memory") {
		return store.Passwd(nil)
	}
	memory, err := cmd.Flags().GetInt("kdf-memory")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}

	return store.Passwd(&memory)
}

func runSecretsRotate(_ *cobra.Command, _ []string, store app.SecretStore) error {
	return store.Rotate()
}

func runSecretsExport(cmd *cobra.Command, _ []string, store app.SecretStore) error {
	format, err := cmd.Flags().GetString("format")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}

	return store.Export(format)
}

func textOnlyOutput(cmd *cobra.Command) error {
	if _, err := formSink(cmd, io.Discard); err != nil {
		return err
	}
	form, err := outputForm(cmd)
	if err != nil {
		return err
	}
	if form == "json" {
		return NotImplementedError{Kind: NotImplementedValue, Name: "output", Value: form}
	}

	return nil
}
