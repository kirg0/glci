package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/transfer"
)

const junitSuffix = ".junit.json"

type junitReports struct {
	mu    sync.Mutex
	byJob map[*model.ResolvedJob]transfer.JUnitReport
}

func (r *junitReports) record(rj *model.ResolvedJob, rep transfer.JUnitReport) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byJob == nil {
		r.byJob = make(map[*model.ResolvedJob]transfer.JUnitReport)
	}
	r.byJob[rj] = rep
}

// A retried job reports only its last attempt, which may upload nothing
func (r *junitReports) forget(rj *model.ResolvedJob) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byJob, rj)
}

// One suite per test_suite_name, in the order of the pipeline's jobs: the jobs of one name merge into it
func (r *junitReports) suites(jobs []model.ResolvedJob) []report.JobSuite {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []report.JobSuite
	index := make(map[string]int)
	for i := range jobs {
		rep, ok := r.byJob[&jobs[i]]
		if !ok {
			continue
		}
		name := testSuiteName(&jobs[i])
		at, seen := index[name]
		if !seen {
			at = len(out)
			index[name] = at
			out = append(out, report.JobSuite{Name: name})
		}
		for _, c := range rep.Cases {
			out[at].Cases = append(out[at].Cases, report.JobCase(c))
		}
		if rep.SuiteError != "" {
			out[at].Error = rep.SuiteError
		}
	}

	return out
}

// Ci::Build#test_suite_name: a parallel:matrix instance keeps its own name, a parallel: N instance takes its group's
func testSuiteName(rj *model.ResolvedJob) string {
	if rj.Total > 0 && len(rj.Matrix.Order) == 0 && rj.Job != nil {
		return rj.Job.Name
	}

	return rj.Name
}

func (rc jobRunContext) hideInReport(rep transfer.JUnitReport) transfer.JUnitReport {
	for i := range rep.Cases {
		c := &rep.Cases[i]
		for _, text := range []*string{&c.Classname, &c.Name, &c.File, &c.Message, &c.Text, &c.SystemOut, &c.SystemErr} {
			*text = rc.hide(*text)
		}
	}
	rep.SuiteError = rc.hide(rep.SuiteError)

	return rep
}

func (rc jobRunContext) saveJUnit(ctx context.Context, rj *model.ResolvedJob, a *model.Artifacts, dir string, verdict error) error {
	if a.Reports == nil || len(a.Reports.JUnit) == 0 {
		return verdict
	}
	root, err := os.OpenRoot(rc.repo)
	if err != nil {
		return rc.cleanup(rj.Name, verdict, systemFailure(ctx, fmt.Errorf("junit: %w", err)))
	}
	defer func() { _ = root.Close() }()

	target := filepath.Join(rc.artifactStore(), rc.logs.stem(rj)+junitSuffix)
	if err := root.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return rc.cleanup(rj.Name, verdict, systemFailure(ctx, fmt.Errorf("junit: %w", err)))
	}

	collected, err := transfer.CollectJUnit(dir, a.Reports.JUnit)
	rc.warnJob(rj.Name, collected.Warnings...)
	var rep transfer.JUnitReport
	if err == nil {
		var warnings []string
		rep, warnings, err = transfer.ReadJUnit(dir, collected.Names)
		rc.warnJob(rj.Name, warnings...)
		rep = rc.hideInReport(rep)
	}
	if err == nil && !rep.Empty() {
		err = root.MkdirAll(rc.artifactStore(), 0o755)
		if err == nil {
			err = writeReplacing("artifacts", root, target, func(w io.Writer) error {
				return transfer.WriteJUnitReport(w, rep)
			})
		}
		if err == nil {
			rc.junit.record(rj, rep)
		}
	}
	if err != nil {
		return rc.cleanup(rj.Name, verdict, systemFailure(ctx, err))
	}

	return verdict
}
