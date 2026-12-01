package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/fsguard"
	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/transfer"
	"github.com/kiril/glci/internal/vars"
)

// Runner takes artifact paths relative to the project directory: an absolute path under CI_PROJECT_DIR names a project file
func jobArtifacts(a *model.Artifacts, c vars.Collection, projectDir string) *model.Artifacts {
	if a == nil {
		return nil
	}
	out := *a
	out.Paths = make([]string, len(a.Paths))
	for i, p := range a.Paths {
		out.Paths[i] = projectRelative(runnerExpand(c, p), projectDir)
	}
	out.Exclude = make([]string, len(a.Exclude))
	for i, p := range a.Exclude {
		out.Exclude[i] = runnerExpand(c, p)
	}
	if a.Reports != nil && (len(a.Reports.Dotenv) > 0 || len(a.Reports.JUnit) > 0) {
		reports := *a.Reports
		reports.Dotenv = reportPaths(a.Reports.Dotenv, c, projectDir)
		reports.JUnit = reportPaths(a.Reports.JUnit, c, projectDir)
		out.Reports = &reports
	}

	return &out
}

func reportPaths(paths []string, c vars.Collection, projectDir string) []string {
	if len(paths) == 0 {
		return paths
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = projectRelative(runnerExpand(c, p), projectDir)
	}

	return out
}

func projectRelative(p, projectDir string) string {
	if projectDir == "" || !strings.HasPrefix(p, "/") {
		return p
	}
	clean, dir := path.Clean(p), path.Clean(projectDir)
	if clean == dir {
		return "."
	}
	if rest, ok := strings.CutPrefix(clean, dir+"/"); ok {
		return rest
	}

	return p
}

func (rc jobRunContext) saveArtifacts(ctx context.Context, rj *model.ResolvedJob, a *model.Artifacts, dir string) error {
	own := *a
	if state, ok := rc.stateDirIn(dir); ok {
		own.Exclude = append(slices.Clone(a.Exclude), state+"/**")
	}
	var untracked []string
	if own.Untracked {
		list, err := rc.untrackedFiles(ctx, dir)
		if err != nil {
			rc.warnJob(rj.Name, "untracked: "+err.Error())
			own.Untracked = false
		}
		untracked = list
	}
	collected, err := transfer.CollectArtifacts(dir, &own, untracked)
	rc.warnJob(rj.Name, collected.Warnings...)
	if err != nil || len(collected.Names) == 0 {
		return err
	}

	return rc.storeArtifacts(rc.logs.stem(rj), dir, collected.Names, rc.artifactExpiry(rj.Name, a.ExpireIn))
}

const defaultArtifactsExpireIn = "30 days"

type artifactExpiry struct {
	in    string
	ttl   time.Duration
	never bool
}

func (rc jobRunContext) artifactExpiry(job, expireIn string) artifactExpiry {
	value := expireIn
	if value == "" {
		value = defaultArtifactsExpireIn
	}
	ttl, never, ok := resolve.ArtifactExpiry(value)
	if !ok {
		rc.warnJob(job, fmt.Sprintf("expire_in %q should be a duration, kept for %s", expireIn, defaultArtifactsExpireIn))
		ttl, never, _ = resolve.ArtifactExpiry(defaultArtifactsExpireIn)
	}

	return artifactExpiry{in: expireIn, ttl: ttl, never: never}
}

func (rc jobRunContext) stateDirIn(dir string) (string, bool) {
	rel, err := filepath.Rel(dir, filepath.Join(rc.repo, config.DefaultDir))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	return filepath.ToSlash(rel), true
}

func (rc jobRunContext) untrackedFiles(ctx context.Context, dir string) ([]string, error) {
	return untrackedIn(ctx, rc.git, dir)
}

func untrackedIn(ctx context.Context, git gitctx.Runner, dir string) ([]string, error) {
	if git == nil {
		return nil, errors.New("git is not available")
	}
	out, err := git.Run(ctx, dir, "ls-files", "-o", "-z")
	if err != nil || out == "" {
		return nil, err
	}

	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

func (rc jobRunContext) storeArtifacts(stem, dir string, names []string, expiry artifactExpiry) error {
	root, err := os.OpenRoot(rc.repo)
	if err != nil {
		return fmt.Errorf("artifacts: %w", err)
	}
	defer func() { _ = root.Close() }()

	store := filepath.Join(config.DefaultDir, config.ArtifactsDirName, strconv.Itoa(rc.pipeline))
	if err := root.MkdirAll(store, 0o755); err != nil {
		return fmt.Errorf("artifacts: %w", err)
	}
	sidecar := filepath.Join(store, stem+".json")
	if err := root.Remove(sidecar); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("artifacts: %w", err)
	}
	err = writeReplacing("artifacts", root, filepath.Join(store, stem+".tar"), func(w io.Writer) error {
		return transfer.Pack(w, dir, names)
	})
	if err != nil {
		return err
	}
	meta := transfer.NewArtifactMeta(expiry.in, rc.clock(), expiry.ttl, expiry.never)

	return writeReplacing("artifacts", root, sidecar, func(w io.Writer) error {
		return transfer.WriteArtifactMeta(w, meta)
	})
}

func clearPipelineArtifacts(repo string, pipeline int) error {
	root, err := os.OpenRoot(repo)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("artifacts: %w", err)
	}
	defer func() { _ = root.Close() }()

	store := filepath.Join(config.DefaultDir, config.ArtifactsDirName, strconv.Itoa(pipeline))
	if err := root.RemoveAll(store); err != nil && !outsideRepo(repo, store) {
		return fmt.Errorf("artifacts: %w", err)
	}

	return nil
}

func (rc jobRunContext) forgetArtifacts(rj *model.ResolvedJob) error {
	if rc.noArtifacts {
		return nil
	}
	root, err := os.OpenRoot(rc.repo)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("artifacts: %w", err)
	}
	defer func() { _ = root.Close() }()

	stem := filepath.Join(rc.artifactStore(), rc.logs.stem(rj))
	for _, suffix := range []string{".tar", ".json", dotenvSuffix, junitSuffix} {
		if err := root.Remove(stem + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) && !outsideRepo(rc.repo, stem+suffix) {
			return fmt.Errorf("artifacts: %w", err)
		}
	}

	return nil
}

func outsideRepo(repo, rel string) bool {
	_, err := fsguard.ResolveInRepo(repo, filepath.ToSlash(rel))
	pathErr, ok := errors.AsType[*fsguard.PathError](err)

	return ok && pathErr.Reason == fsguard.ReasonSymlinkEscapesRoot
}

func writeReplacing(label string, root *os.Root, target string, write func(io.Writer) error) error {
	partial := target + ".partial"
	f, err := root.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	err = errors.Join(write(f), f.Close())
	if err == nil {
		err = root.Rename(partial, target)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", label, errors.Join(err, root.Remove(partial)))
	}

	return nil
}
