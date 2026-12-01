//go:build !docker

package app

import (
	"errors"
	"testing"
)

func TestNewRuntimeWithoutDockerBuild(t *testing.T) {
	t.Parallel()

	_, err := newRuntime().Ping(t.Context(), "tcp://127.0.0.1:1")
	if !errors.Is(err, errRuntimeNotInBuild) {
		t.Fatalf("Ping error = %v, want errRuntimeNotInBuild", err)
	}
	if got, want := err.Error(), "the container runtime is not implemented in this build"; got != want {
		t.Errorf("Ping error text = %q, want %q", got, want)
	}
}
