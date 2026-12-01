package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

const (
	BuildsDirName    = "builds"
	ArtifactsDirName = "artifacts"
	LogsDirName      = "logs"
)

type CleanTarget struct {
	Name string
	// Moves with GLCI_CACHE_DIR, SPEC §2: then both the copy there and the one left in .glci/ are removed
	Moves  bool
	Locked bool
	All    bool
	Keep   string
}

// An allow-list: whatever else lies in .glci/ is not glci clean's to remove, SPEC §4.1
func CleanTargets() []CleanTarget {
	return []CleanTarget{
		{Name: BuildsDirName},
		{Name: ArtifactsDirName},
		{Name: JobCacheDirName},
		{Name: LogsDirName},
		{Name: StateFileName, Moves: true, Locked: true},
		{Name: IncludesDirName, Moves: true, All: true, Keep: ManualDirName},
	}
}

type RemovedPath struct {
	Path string
	Dir  bool
}

// A symlink is removed, not followed
func RemovePath(target string) (RemovedPath, bool, error) {
	found, ok, err := lstatTarget(target)
	if !ok || err != nil {
		return RemovedPath{}, false, err
	}
	if err := os.RemoveAll(target); err != nil {
		return RemovedPath{}, false, fmt.Errorf("remove %s: %w", target, err)
	}

	return found, true, nil
}

func RemovePathKeeping(target, keep string) ([]RemovedPath, error) {
	found, ok, err := lstatTarget(target)
	if !ok || err != nil {
		return nil, err
	}
	var entries []os.DirEntry
	if found.Dir {
		if entries, err = os.ReadDir(target); err != nil {
			return nil, fmt.Errorf("remove %s: %w", target, err)
		}
	}
	if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == keep }) {
		gone, ok, err := RemovePath(target)
		if !ok || err != nil {
			return nil, err
		}

		return []RemovedPath{gone}, nil
	}
	var out []RemovedPath
	var problems []error
	for _, e := range entries {
		if e.Name() == keep {
			continue
		}
		gone, ok, err := RemovePath(filepath.Join(target, e.Name()))
		if err != nil {
			problems = append(problems, err)
		}
		if ok {
			out = append(out, gone)
		}
	}

	return out, errors.Join(problems...)
}

func (f StateFile) Remove(ctx context.Context) (RemovedPath, bool, error) {
	if _, ok, err := lstatTarget(f.Paths.State); !ok || err != nil {
		return RemovedPath{}, false, err
	}
	unlock, err := lockFile(ctx, f.Paths.Lock, f.lockTimeout())
	if err != nil {
		return RemovedPath{}, false, fmt.Errorf("remove %s: %w", f.Paths.State, err)
	}
	defer unlock()

	found, ok, err := lstatTarget(f.Paths.State)
	if !ok || err != nil {
		return RemovedPath{}, false, err
	}
	if err := os.Remove(f.Paths.State); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return RemovedPath{}, false, nil
		}

		return RemovedPath{}, false, fmt.Errorf("remove %s: %w", f.Paths.State, err)
	}

	return found, true, nil
}

func lstatTarget(target string) (RemovedPath, bool, error) {
	fi, err := os.Lstat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return RemovedPath{}, false, nil
	case err != nil:
		return RemovedPath{}, false, fmt.Errorf("remove %s: %w", target, err)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return RemovedPath{}, false, fmt.Errorf("remove %s: %w", target, err)
	}

	return RemovedPath{Path: abs, Dir: fi.IsDir()}, true, nil
}
