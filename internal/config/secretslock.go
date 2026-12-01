package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const SecretsLockFileName = "secrets.lock"

func LockSecretsStore(ctx context.Context, root string) (unlock func(), err error) {
	path := secretsLockPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}

	return LockFile(ctx, path, DefaultStateLockTimeout)
}

func ReadLockSecretsStore(ctx context.Context, root string) (unlock func(), err error) {
	unlock, err = LockFile(ctx, secretsLockPath(root), DefaultStateLockTimeout)
	if err != nil && (errors.Is(err, fs.ErrPermission) || readOnlyFS(err)) {
		return func() {}, nil
	}

	return unlock, err
}

func secretsLockPath(root string) string {
	return filepath.Join(root, DefaultDir, SecretsLockFileName)
}
