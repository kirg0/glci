package check_test

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/check"
)

func TestRedactedErrKeepsTheWrappedError(t *testing.T) {
	t.Parallel()

	const endpoint = "tcp://u:secretpw@127.0.0.1:2375"
	pathErr := &fs.PathError{Op: "dial", Path: endpoint, Err: errors.New("zzz-refused")}
	sentinel := errors.New("zzz-sentinel")
	wrapped := errors.Join(sentinel, pathErr)
	env := check.NewEnv(check.EnvOptions{Environ: rtEnviron(nil), GOOS: "linux"})

	got := check.RedactedErr(env, wrapped, endpoint)

	if strings.Contains(got.Error(), "secretpw") || !strings.Contains(got.Error(), "tcp://u:xxxxx@127.0.0.1:2375") {
		t.Errorf("text = %q, want the address with xxxxx and no password", got.Error())
	}
	if !errors.Is(got, sentinel) {
		t.Errorf("errors.Is(%v, sentinel) = false, want true", got)
	}
	var pe *fs.PathError
	if !errors.As(got, &pe) || pe != pathErr {
		t.Errorf("errors.As = %v (%p), want the original *fs.PathError %p", errors.As(got, &pe), pe, pathErr)
	}

	clean := errors.New("zzz-no-address here")
	if same := check.RedactedErr(env, clean, endpoint); same != clean {
		t.Errorf("an error without the address = %v, want the same error back", same)
	}
}

func TestRedactedErrCutsACanonicalisedAddress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		endpoint string
		text     string
		want     string
	}{
		{name: "host in another case", endpoint: "tcp://u:secretpw@Docker.Example:2375", text: "zzz-dial tcp://u:secretpw@docker.example:2375: refused", want: "zzz-dial tcp://u:xxxxx@docker.example:2375: refused"},
		{name: "port added", endpoint: "tcp://u:secretpw@127.0.0.1", text: "zzz-dial tcp://u:secretpw@127.0.0.1:2375: refused", want: "zzz-dial tcp://u:xxxxx@127.0.0.1:2375: refused"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sentinel := errors.New("zzz-sentinel")
			err := fmt.Errorf("%s: %w", tc.text, sentinel)
			env := check.NewEnv(check.EnvOptions{Environ: rtEnviron(nil), GOOS: "linux"})

			got := check.RedactedErr(env, err, tc.endpoint)

			if strings.Contains(got.Error(), "secretpw") {
				t.Errorf("text = %q, carries the password", got.Error())
			}
			if !strings.Contains(got.Error(), tc.want) {
				t.Errorf("text = %q, want it to hold %q", got.Error(), tc.want)
			}
			if !errors.Is(got, sentinel) {
				t.Errorf("errors.Is(%v, sentinel) = false, want true", got)
			}
		})
	}
}
