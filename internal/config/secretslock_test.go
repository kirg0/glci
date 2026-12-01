package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

func TestSecretsLockFileName(t *testing.T) {
	t.Parallel()

	if got, want := config.SecretsLockFileName, "secrets.lock"; got != want {
		t.Errorf("SecretsLockFileName = %q, want %q", got, want)
	}
}

type lockResult struct {
	unlock func()
	err    error
}

func lockedSecretsRoot(t *testing.T) (root string, release func()) {
	t.Helper()

	root = testfs.TempDir(t)
	if err := os.MkdirAll(filepath.Join(root, ".glci"), 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := config.LockSecretsStore(t.Context(), root)
	if err != nil {
		t.Fatalf("first LockSecretsStore = %v, want nil", err)
	}

	return root, unlock
}

func TestLockSecretsStoreSecondHolderWaitsForTheFirst(t *testing.T) {
	t.Parallel()

	root, release := lockedSecretsRoot(t)
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	done := make(chan lockResult, 1)
	go func() {
		unlock, err := config.LockSecretsStore(t.Context(), root)
		done <- lockResult{unlock, err}
	}()

	select {
	case got := <-done:
		if got.err == nil {
			got.unlock()
		}
		t.Fatalf("second LockSecretsStore returned (%v) while the first holder was alive", got.err)
	case <-time.After(300 * time.Millisecond):
	}

	released = true
	release()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("second LockSecretsStore after release = %v, want nil", got.err)
		}
		got.unlock()
	case <-time.After(5 * time.Second):
		t.Fatal("second LockSecretsStore did not take the lock after the first released it")
	}
}

func TestLockSecretsStoreReturnsTheContextErrorOnCancel(t *testing.T) {
	t.Parallel()

	root, release := lockedSecretsRoot(t)
	defer release()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan lockResult, 1)
	go func() {
		unlock, err := config.LockSecretsStore(ctx, root)
		done <- lockResult{unlock, err}
	}()

	select {
	case got := <-done:
		if got.err == nil {
			got.unlock()
		}
		t.Fatalf("LockSecretsStore returned (%v) before the cancel", got.err)
	case <-time.After(200 * time.Millisecond):
	}
	cancel()
	select {
	case got := <-done:
		if got.err == nil {
			got.unlock()
			t.Fatal("LockSecretsStore after cancel = nil, want the context error")
		}
		if !errors.Is(got.err, context.Canceled) {
			t.Errorf("LockSecretsStore after cancel = %v, want context.Canceled", got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LockSecretsStore ignored the cancel")
	}
}
