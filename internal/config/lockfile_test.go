package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

const lockWait = 40 * time.Millisecond

func TestLockFileSecondHolderTimesOutWithErrLocked(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "zzz.lock")
	unlock, err := config.LockFile(t.Context(), path, time.Second)
	if err != nil {
		t.Fatalf("first LockFile = %v, want nil", err)
	}
	defer unlock()

	start := time.Now()
	second, err := config.LockFile(t.Context(), path, lockWait)
	if err == nil {
		second()
		t.Fatal("second LockFile = nil, want ErrLocked while the first holder is alive")
	}
	if !errors.Is(err, config.ErrLocked) {
		t.Errorf("second LockFile error = %v, want errors.Is ErrLocked", err)
	}
	if waited := time.Since(start); waited < lockWait {
		t.Errorf("second LockFile returned after %s, want it to wait at least %s", waited, lockWait)
	}
}

func TestLockFileIsFreeAfterUnlock(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "zzz.lock")
	first, err := config.LockFile(t.Context(), path, time.Second)
	if err != nil {
		t.Fatalf("first LockFile = %v, want nil", err)
	}
	first()

	second, err := config.LockFile(t.Context(), path, lockWait)
	if err != nil {
		t.Fatalf("LockFile after unlock = %v, want nil", err)
	}
	second()
}

func TestLockFileWaiterTakesTheLockWhenTheHolderLetsGo(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "zzz.lock")
	first, err := config.LockFile(t.Context(), path, time.Second)
	if err != nil {
		t.Fatalf("first LockFile = %v, want nil", err)
	}

	type result struct {
		unlock func()
		err    error
	}
	got := make(chan result, 1)
	go func() {
		unlock, err := config.LockFile(t.Context(), path, 30*time.Second)
		got <- result{unlock, err}
	}()
	time.Sleep(lockWait)
	first()

	r := <-got
	if r.err != nil {
		t.Fatalf("waiting LockFile = %v, want nil after the holder unlocked", r.err)
	}
	r.unlock()
}

func TestLockFileStopsWaitingWhenTheContextIsCancelled(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "zzz.lock")
	unlock, err := config.LockFile(t.Context(), path, time.Second)
	if err != nil {
		t.Fatalf("first LockFile = %v, want nil", err)
	}
	defer unlock()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		second, err := config.LockFile(ctx, path, 30*time.Second)
		if err == nil {
			second()
		}
		done <- err
	}()
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("LockFile = nil, want an error after cancel")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("LockFile error = %v, want errors.Is context.Canceled", err)
		}
		if errors.Is(err, config.ErrLocked) {
			t.Errorf("LockFile error = %v, a cancel is not a timeout and must not read as ErrLocked", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("LockFile kept waiting 10s after the context was cancelled")
	}
}

func TestLockFileLeavesTheFileAfterUnlock(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "zzz.lock")
	unlock, err := config.LockFile(t.Context(), path, time.Second)
	if err != nil {
		t.Fatalf("LockFile = %v, want nil", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("lock file while held: %v", err)
	}
	unlock()

	if _, err := os.Stat(path); err != nil {
		t.Errorf("lock file after unlock: %v, want it to stay (removing it races with the next holder)", err)
	}
}

func TestLockFileDistinctPathsDoNotExcludeEachOther(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	a, err := config.LockFile(t.Context(), filepath.Join(dir, "zzz-a.lock"), time.Second)
	if err != nil {
		t.Fatalf("LockFile a = %v, want nil", err)
	}
	defer a()

	b, err := config.LockFile(t.Context(), filepath.Join(dir, "zzz-b.lock"), lockWait)
	if err != nil {
		t.Fatalf("LockFile b = %v, want nil: another path is another lock", err)
	}
	b()
}
