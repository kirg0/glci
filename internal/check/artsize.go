package check

import (
	"context"
	"fmt"
	"strings"

	"github.com/kirg0/glci/internal/model"
)

const fsArtifactsPrefix = "fs:artifacts:"

const unexpanded = ", holding a variable with no value before the job runs"

type artifactEstimate struct {
	job       string
	artifacts *model.Artifacts
}

func artifactsKey(job string) ResourceKey {
	return ResourceKey(fsArtifactsPrefix + job)
}

func artSizeResources(e *Env) []ResourceKey {
	in := e.opts.Jobs
	if e.opts.NoArtifacts || in == nil || !in.Created || e.opts.Root == "" || e.opts.ArtifactsMaxSize <= 0 {
		return nil
	}
	estimates, _, _ := e.artifactEstimates(in)
	keys := make([]ResourceKey, 0, len(estimates))
	for _, est := range estimates {
		keys = append(keys, artifactsKey(est.job))
	}

	return keys
}

func declaresArtifacts(a *model.Artifacts) bool {
	return a != nil && (len(a.Paths) > 0 || a.Untracked)
}

func (e *Env) artifactEstimates(in *JobsInput) (estimates []artifactEstimate, declared int, skipped []string) {
	for _, rj := range profileJobs(in, true) {
		if !declaresArtifacts(rj.Artifacts) {
			continue
		}
		declared++
		own := *rj.Artifacts
		own.Paths, own.Exclude = nil, nil
		for _, p := range rj.Artifacts.Paths {
			expanded, ok := e.expandPath(rj, p)
			if !ok {
				skipped = append(skipped, rj.Name+": "+p+unexpanded)
				continue
			}
			own.Paths = append(own.Paths, expanded)
		}
		for _, p := range rj.Artifacts.Exclude {
			expanded, ok := e.expandPath(rj, p)
			if !ok {
				skipped = append(skipped, rj.Name+": exclude "+p+unexpanded)
				continue
			}
			own.Exclude = append(own.Exclude, expanded)
		}
		if own.Untracked && e.opts.NoGit {
			own.Untracked = false
			skipped = append(skipped, rj.Name+": untracked, as --no-git keeps git from listing them")
		}
		if len(own.Paths) == 0 && !own.Untracked {
			continue
		}
		estimates = append(estimates, artifactEstimate{job: rj.Name, artifacts: &own})
	}

	return estimates, declared, skipped
}

func runArtSize(ctx context.Context, e *Env) Result {
	in := e.opts.Jobs
	switch {
	case e.opts.NoArtifacts:
		return notApplicable("artifacts are disabled by --no-artifacts")
	case e.opts.Pipeline == nil || in == nil:
		return notApplicable("the jobs of the profile were not resolved in this run")
	case !in.Created:
		return notApplicable("workflow:rules create no pipeline in this profile, so it has no jobs")
	case e.opts.Root == "":
		return notApplicable("the project directory is not known in this run")
	}

	estimates, declared, skipped := e.artifactEstimates(in)
	limit := e.opts.ArtifactsMaxSize
	switch {
	case declared == 0:
		return passed("no job declares artifact paths")
	case limit <= 0:
		return notApplicable("max_artifacts_size states no limit, so artifacts of any size are accepted")
	case len(estimates) == 0:
		return notApplicable("no artifact path of the profile can be estimated before the job runs" + skippedNote(skipped))
	case e.opts.ArtifactsSize == nil:
		return failed("no artifact size probe is configured for checks", "")
	}

	var over, overLines, broken, brokenLines []string
	for _, est := range estimates {
		size, err := fetch(ctx, e, artifactsKey(est.job), func(pctx context.Context) (int64, error) {
			return e.opts.ArtifactsSize(pctx, e.opts.Root, est.artifacts)
		})
		switch {
		case err != nil:
			broken = append(broken, est.job)
			brokenLines = append(brokenLines, est.job+": "+err.Error())
		case size > limit:
			over = append(over, est.job)
			overLines = append(overLines, est.job+": "+sizeAgainst(size, limit))
		}
	}

	const explain = "The estimate is the uncompressed size of the files that exist before the job runs and match its artifacts. " +
		"GitLab compares the uploaded zip archive with max_artifacts_size and rejects the upload with HTTP 413 when it is larger. " +
		"Job, estimate and limit:"
	if len(broken) > 0 {
		long := "glci could not measure the files these jobs would archive. Job and error:\n" + strings.Join(brokenLines, "\n")
		if len(over) > 0 {
			long += "\n" + explain + "\n" + strings.Join(overLines, "\n")
		}

		return failed(count(len(broken), "job")+" with artifacts that could not be estimated: "+shortList(broken)+skippedNote(skipped), long)
	}

	r := listed(over, overLines,
		count(len(estimates), "job")+" with artifacts estimated under the "+mib(limit)+" limit",
		count(len(over), "job")+" over the "+mib(limit)+" artifact size limit",
		explain)
	r.Detail += skippedNote(skipped)

	return r
}

func skippedNote(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}

	return "; not estimated: " + shortList(skipped)
}

func sizeAgainst(size, limit int64) string {
	if mib(size) == mib(limit) {
		return fmt.Sprintf("%d bytes > %d bytes", size, limit)
	}

	return mib(size) + " > " + mib(limit)
}

func mib(n int64) string {
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}
