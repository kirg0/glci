//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package config

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestStateFilesAsFIFO(t *testing.T) {
	t.Parallel()

	t.Run("state.json", func(t *testing.T) {
		t.Parallel()

		f := StateFile{Paths: ResolveCachePaths("", lockTempDir(t)), LockTimeout: helperGuard}
		if err := syscall.Mkfifo(f.Paths.State, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}

		type loaded struct {
			records map[string]StateRecord
			err     error
		}
		done := make(chan loaded, 1)
		go func() {
			r, err := f.Load(t.Context())
			done <- loaded{r, err}
		}()
		select {
		case got := <-done:
			if got.err != nil || len(got.records) != 0 {
				t.Errorf("Load of a FIFO = %v, %v; want an empty state", got.records, got.err)
			}
		case <-time.After(helperGuard):
			t.Fatalf("Load of a FIFO blocked for %s", helperGuard)
		}
	})

	t.Run("state.lock", func(t *testing.T) {
		t.Parallel()

		f := StateFile{Paths: ResolveCachePaths("", lockTempDir(t)), LockTimeout: helperGuard}
		if err := syscall.Mkfifo(f.Paths.Lock, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}

		done := make(chan error, 1)
		go func() {
			done <- f.Save(t.Context(), map[string]StateRecord{"url:https://fifo.example/ci.yml": record(1)})
		}()
		select {
		case err := <-done:
			if !errors.Is(err, errLockNotRegular) {
				t.Errorf("Save with a FIFO at state.lock = %v, want %v", err, errLockNotRegular)
			}
		case <-time.After(helperGuard):
			t.Fatalf("Save with a FIFO at state.lock blocked for %s", helperGuard)
		}
	})
}
