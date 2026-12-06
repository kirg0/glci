package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fsguard"
)

type CleanOptions struct {
	Root     string
	All      bool
	CacheDir string
}

type CleanResult struct {
	Removed []events.PathRemoved
	Failed  int
	Err     error
}

// config.yml is not read: what is removed does not depend on it, and a broken one must not stop the cleanup
func Clean(ctx context.Context, command string, opts CleanOptions, em *events.Emitter) CleanResult {
	em.Emit(events.TypeRunStarted, events.RunStarted{Version: Version(), Command: command})

	var out CleanResult
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		out.fail(em, errors.New("cannot use the project root: "+err.Error()))

		return out
	}

	cached := config.ResolveCachePaths(root, opts.CacheDir).Dir
	for _, t := range config.CleanTargets() {
		if t.All && !opts.All {
			continue
		}
		rel := path.Join(config.DefaultDir, t.Name)
		if target, err := fsguard.ResolveInRepo(root, rel); err != nil {
			out.fail(em, errors.New("refusing to remove "+err.Error()))
		} else {
			out.removeTarget(ctx, em, root, rel, target, t)
		}
		if t.Moves && opts.CacheDir != "" {
			out.removeTarget(ctx, em, root, "", filepath.Join(cached, t.Name), t)
		}
	}

	return out
}

func (r *CleanResult) removeTarget(ctx context.Context, em *events.Emitter, root, shown, target string, t config.CleanTarget) {
	if t.Keep == "" {
		r.remove(ctx, em, root, shown, target, t)

		return
	}
	gone, err := config.RemovePathKeeping(target, t.Keep)
	for _, g := range gone {
		at := g.Path
		if shown != "" {
			at = shown
			if rel, err := filepath.Rel(target, g.Path); err == nil && rel != "." {
				at = path.Join(shown, filepath.ToSlash(rel))
			}
		}
		r.removed(em, at, g)
	}
	if err != nil {
		r.fail(em, err)
	}
}

func (r *CleanResult) remove(ctx context.Context, em *events.Emitter, root, shown, target string, t config.CleanTarget) {
	var (
		gone config.RemovedPath
		ok   bool
		err  error
	)
	if t.Locked {
		gone, ok, err = config.StateFile{Paths: config.ResolveCachePaths(root, filepath.Dir(target))}.Remove(ctx)
	} else {
		gone, ok, err = config.RemovePath(target)
	}
	if err != nil {
		r.fail(em, withBuildsOwnerHint(runtime.GOOS, t.Name, target, err))

		return
	}
	if !ok {
		return
	}
	if shown == "" {
		shown = gone.Path
	}
	r.removed(em, shown, gone)
}

func (r *CleanResult) removed(em *events.Emitter, shown string, gone config.RemovedPath) {
	ev := events.PathRemoved{Path: shown, Kind: events.KindFile}
	if gone.Dir {
		ev.Kind = events.KindDir
	}
	r.Removed = append(r.Removed, ev)
	em.Emit(events.TypePathRemoved, ev)
}

func (r *CleanResult) fail(em *events.Emitter, err error) {
	r.Failed++
	r.Err = errors.Join(r.Err, err)
	em.Emit(events.TypeError, events.Error{Message: err.Error()})
}

func withBuildsOwnerHint(goos, name, target string, err error) error {
	if goos != "linux" || name != config.BuildsDirName || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	return fmt.Errorf("%w; files there belong to another user, as a job container leaves them when glci run is killed: "+
		"remove the directory as root, for example: sudo rm -rf %s", err, shellQuote(target))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
