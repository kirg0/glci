package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/transfer"
)

func artifactsSizeWith(git gitctx.Runner) func(ctx context.Context, root string, a *model.Artifacts) (int64, error) {
	return func(ctx context.Context, root string, a *model.Artifacts) (int64, error) {
		own := *a
		own.Exclude = append(slices.Clone(a.Exclude), config.DefaultDir+"/**")
		var untracked []string
		if own.Untracked {
			list, err := untrackedIn(ctx, git, root)
			if err != nil {
				return 0, fmt.Errorf("untracked: %w", err)
			}
			untracked = list
		}
		collected, err := transfer.CollectArtifacts(root, &own, untracked)
		if err != nil {
			return 0, err
		}

		return regularFilesSize(root, collected.Names)
	}
}

func regularFilesSize(dir string, names []string) (int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, fmt.Errorf("artifacts: %w", err)
	}
	defer func() { _ = root.Close() }()

	var total int64
	for _, name := range names {
		info, err := root.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return 0, fmt.Errorf("artifacts: %w", err)
		case info.Mode().IsRegular():
			total += info.Size()
		}
	}

	return total, nil
}
