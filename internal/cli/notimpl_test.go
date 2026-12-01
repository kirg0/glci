package cli_test

import (
	"errors"
	"testing"

	"github.com/kiril/glci/internal/cli"
)

func TestNotImplementedErrorText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  cli.NotImplementedError
		want string
	}{
		{
			name: "command, quoted",
			err:  cli.NotImplementedError{Kind: cli.NotImplementedCommand, Name: "run"},
			want: `command "run" is not implemented in this release`,
		},
		{
			name: "command with a subcommand path",
			err:  cli.NotImplementedError{Kind: cli.NotImplementedCommand, Name: "baseline write"},
			want: `command "baseline write" is not implemented in this release`,
		},
		{
			name: "flag, with its dashes put back",
			err:  cli.NotImplementedError{Kind: cli.NotImplementedFlag, Name: "pull"},
			want: `flag --pull is not implemented in this release`,
		},
		{
			name: "flag of a subcommand",
			err:  cli.NotImplementedError{Kind: cli.NotImplementedFlag, Name: "kdf-memory"},
			want: `flag --kdf-memory is not implemented in this release`,
		},
		{
			name: "the zero value is about a command",
			err:  cli.NotImplementedError{Name: "run"},
			want: `command "run" is not implemented in this release`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q (ADR-0026, verbatim)", got, tt.want)
			}
		})
	}
}

func TestNotImplementedErrorIsComparable(t *testing.T) {
	t.Parallel()

	err := error(cli.NotImplementedError{Kind: cli.NotImplementedFlag, Name: "pull"})

	var target cli.NotImplementedError
	if !errors.As(err, &target) {
		t.Fatal("errors.As did not recognise a NotImplementedError")
	}
	if target.Kind != cli.NotImplementedFlag || target.Name != "pull" {
		t.Errorf("errors.As produced %+v, want {Kind: NotImplementedFlag, Name: pull}", target)
	}
	if err != error(cli.NotImplementedError{Kind: cli.NotImplementedFlag, Name: "pull"}) {
		t.Error("two NotImplementedError values with the same fields are not equal; the type must stay comparable")
	}
}

func TestUsageErrorText(t *testing.T) {
	t.Parallel()

	const msg = `unknown command "nosuchcommand" for "glci"`
	if got := (cli.UsageError{Msg: msg}).Error(); got != msg {
		t.Errorf("Error() = %q, want %q", got, msg)
	}
}
