package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/transfer"
	"github.com/kirg0/glci/internal/vars"
)

const (
	cachePolicyPull     = "pull"
	cachePolicyPush     = "push"
	cachePolicyPullPush = "pull-push"
)

const defaultCacheLockTimeout = 5 * time.Minute

type jobCache struct {
	key       *model.CacheKey
	paths     []string
	fallback  []string
	policy    string
	when      string
	untracked bool
}

type jobCaches struct {
	entries  []jobCache
	fallback string
	values   vars.Collection
}

type cacheEntry struct {
	key        string
	candidates []string
	paths      []string
	policy     string
	when       string
	untracked  bool
}

func cachePolicyModes(policy string) (pull, push, known bool) {
	switch policy {
	case "", cachePolicyPullPush:
		return true, true, true
	case cachePolicyPull:
		return true, false, true
	case cachePolicyPush:
		return false, true, true
	default:
		return false, false, false
	}
}

func planCaches(caches []model.Cache, c vars.Collection, projectDir string) (jobCaches, []string) {
	out := jobCaches{values: c}
	if len(caches) == 0 {
		return out, nil
	}
	var warnings []string
	for _, spec := range caches {
		entry := jobCache{
			key:       spec.Key,
			policy:    runnerExpand(c, spec.Policy),
			when:      spec.When,
			untracked: spec.Untracked,
		}
		for _, p := range spec.Paths {
			entry.paths = append(entry.paths, projectRelative(runnerExpand(c, p), projectDir))
		}
		for _, k := range spec.FallbackKeys {
			if expanded := runnerExpand(c, k); expanded != "" {
				entry.fallback = append(entry.fallback, expanded)
			}
		}
		out.entries = append(out.entries, entry)
	}
	if raw := jobValue(c, "CACHE_FALLBACK_KEY"); raw != "" {
		key, ok := transfer.CacheFallbackKey(raw)
		switch {
		case ok:
			out.fallback = key
		case key != "":
			warnings = append(warnings, transfer.CacheFallbackRefused(key))
		}
	}

	return out, warnings
}

func (rc jobRunContext) cacheEntries(ctx context.Context, job string, caches jobCaches, dir string) []cacheEntry {
	var out []cacheEntry
	for _, c := range caches.entries {
		key, err := rc.cacheKey(ctx, c.key, caches.values, dir)
		if err != nil {
			rc.warnJob(job, err.Error())

			continue
		}
		if key == "" {
			rc.warnJob(job, "cache:key is empty after expansion, cache skipped")

			continue
		}
		candidates := append([]string{key}, c.fallback...)
		if caches.fallback != "" {
			candidates = append(candidates, caches.fallback)
		}
		out = append(out, cacheEntry{
			key:        key,
			candidates: candidates,
			paths:      c.paths,
			policy:     c.policy,
			when:       c.when,
			untracked:  c.untracked,
		})
	}

	return out
}

func (rc jobRunContext) cacheKey(ctx context.Context, k *model.CacheKey, values vars.Collection, dir string) (string, error) {
	switch {
	case k == nil:
		return transfer.DefaultCacheKey, nil
	case len(k.Files) > 0:
		digest, err := transfer.CacheFilesDigest(dir, k.Files)
		if err != nil {
			return "", err
		}

		return runnerExpand(values, transfer.HashedCacheKey(k.Prefix, digest)), nil
	case len(k.FilesCommits) > 0:
		digest, err := rc.commitsDigest(ctx, k.FilesCommits)
		if err != nil {
			return "", err
		}

		return runnerExpand(values, transfer.HashedCacheKey(k.Prefix, digest)), nil
	default:
		return runnerExpand(values, k.Name), nil
	}
}

func (rc jobRunContext) commitsDigest(ctx context.Context, paths []string) (string, error) {
	if rc.git == nil {
		return "", errors.New("cache:key:files_commits: git is not available")
	}
	commits := make([]string, 0, len(paths))
	for _, p := range paths {
		out, err := rc.git.Run(ctx, rc.repo, "--literal-pathspecs", "log", "-1", "--format=%H", "--", p)
		if err != nil {
			return "", fmt.Errorf("cache:key:files_commits %q: %w", p, err)
		}
		commits = append(commits, strings.TrimSpace(out))
	}

	return transfer.CacheDigest(commits), nil
}

func cacheStore() string {
	return filepath.Join(config.DefaultDir, config.JobCacheDirName)
}

func (rc jobRunContext) lockTimeout() time.Duration {
	if rc.cacheLockTimeout == 0 {
		return defaultCacheLockTimeout
	}

	return rc.cacheLockTimeout
}

func (rc jobRunContext) restoreCache(job string, entries []cacheEntry, dir string, log io.Writer) {
	if len(entries) == 0 {
		return
	}
	root, err := os.OpenRoot(rc.repo)
	if err != nil {
		rc.warnJob(job, "cache: "+err.Error())

		return
	}
	defer func() { _ = root.Close() }()

	for _, e := range entries {
		pull, _, known := cachePolicyModes(e.policy)
		switch {
		case len(e.paths) == 0 && !e.untracked:
		case !known:
			rc.warnJob(job, fmt.Sprintf("cache %q: unknown cache policy %q, cache is not restored", e.key, e.policy))
		case !pull:
			_, _ = fmt.Fprintf(log, "Not downloading cache %s due to policy\n", e.key)
		default:
			rc.extractCache(job, root, e.candidates, dir, log)
		}
	}
}

func (rc jobRunContext) extractCache(job string, root *os.Root, candidates []string, dir string, log io.Writer) {
	for _, key := range candidates {
		_, _ = fmt.Fprintf(log, "Checking cache for %s...\n", key)
		archive := filepath.Join(cacheStore(), transfer.CacheFileName(key))
		if _, err := root.Stat(archive); errors.Is(err, fs.ErrNotExist) {
			_, _ = fmt.Fprintf(log, "Cache not found for %s\n", key)

			continue
		} else if err != nil {
			rc.warnJob(job, fmt.Sprintf("cache %q: %v", key, err))

			return
		}
		if err := unpackArchive(root, archive, dir); err != nil {
			rc.warnJob(job, fmt.Sprintf("cache %q: %v", key, err))

			return
		}
		_, _ = fmt.Fprintln(log, "Successfully extracted cache")

		return
	}
}

func (rc jobRunContext) saveCache(ctx context.Context, job string, entries []cacheEntry, dir string, succeeded bool, log io.Writer) {
	for _, e := range entries {
		if !transfer.ArtifactsDue(e.when, succeeded) || (len(e.paths) == 0 && !e.untracked) {
			continue
		}
		_, push, known := cachePolicyModes(e.policy)
		if !known {
			rc.warnJob(job, fmt.Sprintf("cache %q: unknown cache policy %q, cache is not saved", e.key, e.policy))

			continue
		}
		if !push {
			_, _ = fmt.Fprintf(log, "Not uploading cache %s due to policy\n", e.key)

			continue
		}
		_, _ = fmt.Fprintf(log, "Creating cache %s...\n", e.key)
		created, err := rc.storeCache(ctx, job, e, dir)
		if err != nil {
			rc.warnJob(job, err.Error())

			continue
		}
		if created {
			_, _ = fmt.Fprintln(log, "Created cache")
		}
	}
}

func (rc jobRunContext) storeCache(ctx context.Context, job string, e cacheEntry, dir string) (bool, error) {
	label := "cache " + strconv.Quote(e.key)
	spec := model.Artifacts{Paths: e.paths, Untracked: e.untracked, Exclude: []string{config.DefaultDir + "/**"}}
	var untracked []string
	if spec.Untracked {
		list, err := rc.untrackedFiles(ctx, dir)
		if err != nil {
			rc.warnJob(job, label+": untracked: "+err.Error())
			spec.Untracked = false
		}
		untracked = list
	}
	collected, err := transfer.CollectArtifacts(dir, &spec, untracked)
	for _, w := range collected.Warnings {
		rc.warnJob(job, label+": "+w)
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", label, err)
	}
	if len(collected.Names) == 0 {
		return false, nil
	}
	root, err := os.OpenRoot(rc.repo)
	if err != nil {
		return false, fmt.Errorf("%s: %w", label, err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(cacheStore(), 0o755); err != nil {
		return false, fmt.Errorf("%s: %w", label, err)
	}
	unlock, err := config.LockFile(ctx, filepath.Join(rc.repo, cacheStore(), transfer.CacheLockFileName(e.key)), rc.lockTimeout())
	if err != nil {
		return false, fmt.Errorf("%s: %w", label, err)
	}
	defer unlock()
	err = writeReplacing(label, root, filepath.Join(cacheStore(), transfer.CacheFileName(e.key)), func(w io.Writer) error {
		return transfer.Pack(w, dir, collected.Names)
	})

	return err == nil, err
}
