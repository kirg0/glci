package exec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type WorkspaceMode string

const (
	WorkspaceIsolated WorkspaceMode = "isolated"
	WorkspaceShared   WorkspaceMode = "shared"
)

func ParseWorkspaceMode(s string) (WorkspaceMode, error) {
	switch m := WorkspaceMode(s); m {
	case WorkspaceIsolated, WorkspaceShared:
		return m, nil
	}
	return "", fmt.Errorf("--workspace: unknown value %q, expected %q or %q", s, WorkspaceIsolated, WorkspaceShared)
}

type WorkspaceSource string

const (
	SourceHead     WorkspaceSource = "head"
	SourceWorktree WorkspaceSource = "worktree"
)

func ParseWorkspaceSource(s string) (WorkspaceSource, error) {
	switch src := WorkspaceSource(s); src {
	case SourceHead, SourceWorktree:
		return src, nil
	}
	return "", fmt.Errorf("--workspace-source: unknown value %q, expected %q or %q", s, SourceHead, SourceWorktree)
}

// Concurrency never refuses: a non-nil error is a warning to print next to the
// value it returns.
func Concurrency(mode WorkspaceMode, requested int) (int, error) {
	if mode != WorkspaceShared {
		return requested, nil
	}
	if requested != 1 {
		return 1, fmt.Errorf("--workspace shared forces --concurrency 1, requested %d", requested)
	}
	return 1, nil
}

type JobIsolation struct {
	Job           string
	ArtifactPaths bool
	Dependencies  bool
	CachePolicy   bool
}

func SharedWarnings(mode WorkspaceMode, jobs []JobIsolation) []error {
	if mode != WorkspaceShared {
		return nil
	}
	var warnings []error
	for _, j := range jobs {
		for _, k := range []struct {
			set bool
			key string
		}{
			{j.ArtifactPaths, "artifacts:paths"},
			{j.Dependencies, "dependencies"},
			{j.CachePolicy, "cache:policy"},
		} {
			if k.set {
				warnings = append(warnings, fmt.Errorf("job %q: %s: isolation is disabled by --workspace shared", j.Job, k.key))
			}
		}
	}
	return warnings
}

func (w Workspace) sharedDir() (string, error) {
	if !filepath.IsAbs(w.Repo) {
		return "", fmt.Errorf("source repository %q is not an absolute path", w.Repo)
	}
	dir := filepath.Clean(w.Repo)
	if err := isDir(dir); err != nil {
		return "", fmt.Errorf("source repository %q: %w", w.Repo, err)
	}
	return dir, nil
}

func isDir(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	info, err := root.Stat(".")
	if err == nil && !info.IsDir() {
		err = errors.New("not a directory")
	}
	return errors.Join(err, root.Close())
}

func (w Workspace) unknownMode() error {
	return fmt.Errorf("unknown workspace mode %q of job %q", string(w.Mode), w.Job)
}
