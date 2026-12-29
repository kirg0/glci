package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/secrets"
)

func TestSecretsStreamOfACancelledCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		canceled bool
		err      error
		outcome  Outcome
		error    events.Error
		errors   int
	}{
		{name: "cancelled", canceled: true, err: errors.New("zzz read aborted"), outcome: OutcomeEnvironment, error: events.Error{Message: "canceled"}},
		{name: "control: the same error without the cancellation", err: errors.New("zzz read aborted"), outcome: OutcomeEnvironment, error: events.Error{Message: "zzz read aborted"}, errors: 1},
		{
			name: "a store failure outranks the cancellation", canceled: true, err: secrets.ErrWrongPassword, outcome: OutcomeSecretStore,
			error: events.Error{Code: "sec.store", Severity: "block", Message: secrets.ErrWrongPassword.Error()}, errors: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.canceled {
				cancel()
			}
			cmd, _, err := NewRootCommand().Find([]string{"secrets", "list"})
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			cmd.SetContext(ctx)
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			if err := cmd.ParseFlags([]string{"--output", "json"}); err != nil {
				t.Fatal(err)
			}

			got := runSecrets(cmd, func(app.SecretStore) error { return tt.err })

			if want := (ReportedError{Outcome: tt.outcome}); !errors.Is(got, want) {
				t.Errorf("runSecrets = %v, want %v", got, want)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want nothing", stderr.String())
			}
			lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
			if len(lines) != 3 {
				t.Fatalf("the stream holds %d lines, want run_started, error and pipeline_finished:\n%s", len(lines), stdout.String())
			}
			var failure struct{ Data events.Error }
			var end struct{ Data events.PipelineFinished }
			if err := errors.Join(json.Unmarshal([]byte(lines[1]), &failure), json.Unmarshal([]byte(lines[2]), &end)); err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.error, failure.Data); diff != "" {
				t.Errorf("error (-want +got):\n%s", diff)
			}
			if end.Data.ExitCode != ExitCode(tt.outcome) || end.Data.Counters["errors"] != tt.errors {
				t.Errorf("pipeline_finished = %+v, want exit_code %d and errors %d", end.Data, ExitCode(tt.outcome), tt.errors)
			}
		})
	}
}
