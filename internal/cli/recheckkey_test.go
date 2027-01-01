package cli_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/tui"
)

func TestCheckTUIRerunWithTheSameAnswersWritesNothingAgain(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	strategy := newStrategyWorld(t, 1)
	secretDir := formStoreDir(t)
	tests := []struct {
		name    string
		args    []string
		file    string
		answers []tui.Answer
	}{
		{
			name: "config.yml", args: strategyArgs(strategy), file: filepath.Join(strategy.dir, ".glci", "config.yml"),
			answers: []tui.Answer{strategyAnswer("includes.remote:"+strategy.one, "local_file", tui.AnswerField{Field: "path", Value: "vendor/a.yml"})},
		},
		{
			name: "secrets.enc", args: checkArgs(secretDir, "--output", "tui"), file: filepath.Join(secretDir, ".glci", "secrets.enc"),
			answers: []tui.Answer{passwordAnswer(checkStoreMaster), secretAnswer("secrets", "ZZZ_NOPE", formSecretValue)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before, _ := os.ReadFile(tc.file)
			old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
			var written, after []byte
			var stamp time.Time
			again := func() []tui.Answer {
				out := make([]tui.Answer, len(tc.answers))
				for i, a := range tc.answers {
					a.Secret = bytes.Clone(a.Secret)
					out[i] = a
				}

				return out
			}
			got := runCLIWithScreen(t, tc.args, true, func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
				if _, err := drainRunChannel(opts.Events); err != nil {
					return err
				}
				if _, err := drainRunChannel(opts.Recheck(again())); err != nil {
					return err
				}
				var err error
				if written, err = os.ReadFile(tc.file); err != nil {
					return err
				}
				if err := os.Chtimes(tc.file, old, old); err != nil {
					return err
				}
				if _, err := drainRunChannel(opts.Recheck(again())); err != nil {
					return err
				}
				info, err := os.Stat(tc.file)
				if err != nil {
					return err
				}
				stamp = info.ModTime()
				after, err = os.ReadFile(tc.file)

				return err
			})

			if len(written) == 0 || bytes.Equal(before, written) {
				t.Fatalf("control: the first recheck did not write %s (code %d)\nstderr: %s", tc.name, got.code, got.stderr)
			}
			if !bytes.Equal(written, after) || !stamp.Equal(old) {
				t.Errorf("why: ADR-0471 D7: a rerun with the same answers writes nothing\n%s changed = %v, mtime = %v", tc.name, !bytes.Equal(written, after), stamp)
			}
		})
	}
}
