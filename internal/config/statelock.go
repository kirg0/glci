package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

var ErrStateLocked = errors.New("state file is locked by another process")

var ErrLocked = errors.New("file is locked by another process")

var errLockNotRegular = errors.New("not a regular file")

var errLockHeld = errors.New("lock held")

const lockPollInterval = 50 * time.Millisecond

func LockFile(ctx context.Context, path string, timeout time.Duration) (unlock func(), err error) {
	return waitLock(ctx, path, timeout, ErrLocked)
}

func lockFile(ctx context.Context, path string, timeout time.Duration) (func(), error) {
	return waitLock(ctx, path, timeout, ErrStateLocked)
}

func waitLock(ctx context.Context, path string, timeout time.Duration, locked error) (func(), error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock, busy, err := tryLock(path)
		if err != nil {
			return nil, err
		}
		if busy == nil {
			return unlock, nil
		}

		step := time.NewTimer(lockPollInterval)
		select {
		case <-step.C:
		case <-deadline.C:
			step.Stop()
			if !errors.Is(busy, errLockHeld) {
				return nil, fmt.Errorf("%s: permission denied after %s: %w", path, timeout, busy)
			}

			return nil, fmt.Errorf("%s: %w after %s", path, locked, timeout)
		case <-ctx.Done():
			step.Stop()

			return nil, ctx.Err()
		}
	}
}

// The window between this Lstat and the open is accepted: ADR-0187
func checkLockFile(path string) error {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().IsRegular() {
		return nil
	}

	return fmt.Errorf("lock %s: %w", path, errLockNotRegular)
}
