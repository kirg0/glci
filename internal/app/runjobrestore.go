package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/transfer"
)

func artifactSources(g *graph.Graph, jobs []model.ResolvedJob, consumer int) []int {
	if g == nil || consumer < 0 || consumer >= len(jobs) {
		return nil
	}
	at := slices.IndexFunc(g.Nodes, func(n graph.Node) bool { return n.Job == consumer })
	if at < 0 {
		return nil
	}
	self := g.Nodes[at]
	rj := &jobs[consumer]
	deps := rj.EffectiveDependencies
	if deps != nil && len(deps) == 0 {
		return nil
	}
	needed := map[string]bool{}
	for _, n := range rj.EffectiveNeeds {
		if isLocalNeed(n) && (n.Artifacts == nil || *n.Artifacts) {
			needed[n.Job] = true
		}
	}

	var out []int
	for _, n := range g.Nodes {
		switch {
		case n.Job == consumer:
			continue
		case self.DAG && !needed[n.Name]:
			continue
		case !self.DAG && (n.Stage < 0 || n.Stage >= self.Stage):
			continue
		case deps != nil && !slices.Contains(deps, n.Name):
			continue
		}
		out = append(out, n.Job)
	}
	slices.Sort(out)

	return out
}

func isLocalNeed(n model.Need) bool {
	return n.Project == "" && n.Pipeline == ""
}

type restoredArchive struct {
	job  string
	path string
}

func (rc jobRunContext) restoreArtifacts(rj *model.ResolvedJob, dir string) error {
	if rc.noArtifacts {
		return nil
	}
	sources := artifactSources(rc.graph, rc.jobs, rc.indexOf(rj))
	if len(sources) == 0 {
		return nil
	}
	root, err := os.OpenRoot(rc.repo)
	if err != nil {
		return fmt.Errorf("artifacts: %w", err)
	}
	defer func() { _ = root.Close() }()

	store := filepath.Join(config.DefaultDir, config.ArtifactsDirName, strconv.Itoa(rc.pipeline))
	now := rc.clock()
	var archives []restoredArchive
	var expired []error
	for _, i := range sources {
		source := &rc.jobs[i]
		stem := rc.logs.stem(source)
		tarPath := filepath.Join(store, stem+".tar")
		if _, err := root.Stat(tarPath); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return fmt.Errorf("artifacts of %q: %w", source.Name, err)
		}
		at, err := artifactExpireAt(root, filepath.Join(store, stem+".json"))
		if err != nil {
			return fmt.Errorf("artifacts of %q: %w", source.Name, err)
		}
		if at != nil && at.Before(now) {
			expired = append(expired, fmt.Errorf("artifacts of dependency %q expired at %s", source.Name, at.UTC().Format(time.RFC3339)))

			continue
		}
		archives = append(archives, restoredArchive{job: source.Name, path: tarPath})
	}
	if len(expired) > 0 {
		return &exec.JobFailure{Reason: exec.MissingDependencyFailure, Cause: errors.Join(expired...)}
	}

	for _, a := range archives {
		if err := unpackArchive(root, a.path, dir); err != nil {
			return fmt.Errorf("artifacts of %q: %w", a.job, err)
		}
	}

	return nil
}

// ADR-0330: a tar without its sidecar keeps no expiry
func artifactExpireAt(root *os.Root, sidecar string) (*time.Time, error) {
	f, err := root.Open(sidecar)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	meta, err := transfer.ReadArtifactMeta(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.ToSlash(sidecar), err)
	}

	return meta.ExpireAt, nil
}

func unpackArchive(root *os.Root, archive, dir string) error {
	f, err := root.Open(archive)
	if err != nil {
		return err
	}

	return errors.Join(transfer.Unpack(f, dir), f.Close())
}
