package fsguard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func ProjectRoot(dir string) (string, error) {
	given := dir
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", &PathError{Reason: ReasonUnusableRoot, Path: given, Err: err}
		}
		dir = wd
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", &PathError{Reason: ReasonUnusableRoot, Path: given, Err: err}
	}

	info, err := os.Stat(abs)
	if err != nil {
		reason := ReasonUnusableRoot
		if errors.Is(err, fs.ErrNotExist) {
			reason = ReasonRootMissing
		}

		return "", &PathError{Reason: reason, Path: given, Err: err}
	}
	if !info.IsDir() {
		return "", &PathError{Reason: ReasonRootNotDirectory, Path: given}
	}

	return abs, nil
}
