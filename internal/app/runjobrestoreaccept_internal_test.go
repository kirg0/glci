package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/vars"
)

type workspaceProbe struct {
	mu   sync.Mutex
	seen map[string][]string
}

func (p *workspaceProbe) open(string, []string) (jobRuntime, error) { return p, nil }

func (p *workspaceProbe) CreateJob(_ context.Context, c jobContainerRun) (jobSession, error) {
	entries, err := os.ReadDir(c.Workspace)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	p.mu.Lock()
	p.seen[c.Job] = names
	p.mu.Unlock()
	if c.Job == "a" {
		if err := os.WriteFile(filepath.Join(c.Workspace, "out.txt"), []byte("zzz-from-a\n"), 0o666); err != nil {
			return nil, err
		}
	}

	return &fakeSession{stdout: c.Stdout, stderr: c.Stderr}, nil
}

func (p *workspaceProbe) Close() error { return nil }

const restoreAcceptance = `stages: [one, two]
variables:
  GIT_STRATEGY: none
default:
  image: zzz/img:1
a:
  stage: one
  script: [x]
  artifacts:
    paths: [out.txt]
b:
  stage: two
  script: [x]
c:
  stage: two
  dependencies: []
  script: [x]
d:
  stage: two
  needs: [{job: a, artifacts: false}]
  script: [x]
`

func TestIsolatedStagesSeeOnlyTheArtifactsTheyDependOn(t *testing.T) {
	t.Parallel()

	rc, jobs := restoreContext(t, exec.WorkspaceIsolated, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var warns []string
	rc.warn = func(msg string) { warns = append(warns, msg) }
	probe := &workspaceProbe{seen: map[string][]string{}}
	for _, name := range []string{"a", "b", "c", "d"} {
		if err := runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, name)], probe.open); err != nil {
			t.Fatalf("job %s: err = %v, want nil (warnings: %q)", name, err, warns)
		}
	}

	if _, err := os.Stat(filepath.Join(rc.repo, ".glci", "artifacts", "4", "a.tar")); err != nil {
		t.Fatalf("the writer left no archive, so the readers prove nothing: %v", err)
	}
	want := map[string][]string{
		"a": {},
		"b": {"out.txt"},
		"c": {},
		"d": {},
	}
	if diff := cmp.Diff(want, probe.seen); diff != "" {
		t.Errorf("workspace of each job at container creation (-want +got):\n%s", diff)
	}
	if got := probe.seen["b"]; !slices.Contains(got, "out.txt") {
		t.Errorf("control: b does not see out.txt (%v), so the empty workspaces of c and d prove nothing", got)
	}
}

func TestIsolationAboveIsCausedByTheDependencyKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		old, new string
		job      string
	}{
		{"without dependencies of c, c sees it", "  dependencies: []\n", "", "c"},
		{"with artifacts of the need of d, d sees it", "{job: a, artifacts: false}", "a", "d"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := strings.Replace(restoreAcceptance, tc.old, tc.new, 1)
			if src == restoreAcceptance {
				t.Fatalf("the fixture carries no %q to replace", tc.old)
			}
			rc, jobs := restoreContextOf(t, src, exec.WorkspaceIsolated, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
			probe := &workspaceProbe{seen: map[string][]string{}}
			for _, name := range []string{"a", tc.job} {
				if err := runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, name)], probe.open); err != nil {
					t.Fatalf("job %s: err = %v, want nil", name, err)
				}
			}

			if got := probe.seen[tc.job]; !slices.Contains(got, "out.txt") {
				t.Errorf("%s sees %v, want out.txt, or its empty workspace in the test above is not caused by %q", tc.job, got, tc.old)
			}
		})
	}
}

func restoreContext(t *testing.T, mode exec.WorkspaceMode, now time.Time) (jobRunContext, []model.ResolvedJob) {
	t.Helper()

	return restoreContextOf(t, restoreAcceptance, mode, now)
}

func restoreContextOf(t *testing.T, src string, mode exec.WorkspaceMode, now time.Time) (jobRunContext, []model.ResolvedJob) {
	t.Helper()

	jobs, g := resolvePipeline(t, src)
	ids := make(map[*model.ResolvedJob]int, len(jobs))
	for i := range jobs {
		ids[&jobs[i]] = i + 1
	}
	repo := testfs.TempDir(t)

	return jobRunContext{
		repo:       repo,
		buildsRoot: testfs.TempDir(t),
		pipeline:   4,
		mode:       mode,
		source:     exec.SourceWorktree,
		endpoint:   "tcp://zzz.invalid:1",
		output:     &syncBuffer{},
		tables:     jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}},
		ids:        ids,
		logs:       newJobLogs(repo, 4, jobs, ids),
		warn:       func(string) {},
		now:        func() time.Time { return now },
		jobs:       jobs,
		graph:      g,
	}, jobs
}

func storeArchive(t *testing.T, repo, stem string, sidecar string) {
	t.Helper()

	store := filepath.Join(repo, ".glci", "artifacts", "4")
	if err := os.MkdirAll(store, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, stem+".tar"), tarBytes(t, memberFile{"out.txt", "zzz"}), 0o666); err != nil {
		t.Fatal(err)
	}
	if sidecar != "" {
		if err := os.WriteFile(filepath.Join(store, stem+".json"), []byte(sidecar), 0o666); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunJobFailsOnAnExpiredDependencyBeforeAnyContainer(t *testing.T) {
	t.Parallel()

	const expired = `{"expire_in":"1 hour","created_at":"2026-01-01T00:00:00Z","expire_at":"2026-01-01T01:00:00Z"}` + "\n"
	rc, jobs := restoreContext(t, exec.WorkspaceIsolated, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	storeArchive(t, rc.repo, "a", expired)
	probe := &workspaceProbe{seen: map[string][]string{}}

	err := runJob(t.Context(), rc, &jobs[jobNamed(t, jobs, "b")], probe.open)
	jf, ok := errors.AsType[*exec.JobFailure](err)
	if !ok || jf.Reason != exec.MissingDependencyFailure {
		t.Fatalf("err = %v (%T), want *exec.JobFailure with %q", err, err, exec.MissingDependencyFailure)
	}
	if len(probe.seen) != 0 {
		t.Errorf("containers created for %v, want none: the job fails before it starts", probe.seen)
	}

	control := restoreContextAt(t, exec.WorkspaceIsolated, time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), expired)
	controlProbe := &workspaceProbe{seen: map[string][]string{}}
	if err := runJob(t.Context(), control.rc, &control.jobs[jobNamed(t, control.jobs, "b")], controlProbe.open); err != nil {
		t.Fatalf("control before the expiry: err = %v, want nil", err)
	}
	if diff := cmp.Diff(map[string][]string{"b": {"out.txt"}}, controlProbe.seen); diff != "" {
		t.Errorf("control: the same fixture before the expiry (-want +got):\n%s", diff)
	}
}

type restoreFixture struct {
	rc   jobRunContext
	jobs []model.ResolvedJob
}

func restoreContextAt(t *testing.T, mode exec.WorkspaceMode, now time.Time, sidecar string) restoreFixture {
	t.Helper()

	rc, jobs := restoreContext(t, mode, now)
	storeArchive(t, rc.repo, "a", sidecar)

	return restoreFixture{rc: rc, jobs: jobs}
}

func TestRunJobRestoresNothingInTheSharedWorkspace(t *testing.T) {
	t.Parallel()

	f := restoreContextAt(t, exec.WorkspaceShared, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), "")
	probe := &workspaceProbe{seen: map[string][]string{}}
	if err := runJob(t.Context(), f.rc, &f.jobs[jobNamed(t, f.jobs, "b")], probe.open); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if _, err := os.Stat(filepath.Join(f.rc.repo, "out.txt")); err == nil {
		t.Errorf("out.txt unpacked into the project directory of a shared run")
	}
}

func TestAnExpiredDependencyIsNotRetried(t *testing.T) {
	t.Parallel()

	const expired = `{"expire_in":"1 hour","created_at":"2026-01-01T00:00:00Z","expire_at":"2026-01-01T01:00:00Z"}` + "\n"
	f := restoreContextAt(t, exec.WorkspaceIsolated, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), expired)
	policy := exec.JobPolicy{Retry: model.Retry{Max: 2, When: []string{"always"}}}
	probe := &workspaceProbe{seen: map[string][]string{}}
	b := &f.jobs[jobNamed(t, f.jobs, "b")]

	runs := 0
	err := exec.Attempts(t.Context(), policy, func(ctx context.Context) error {
		runs++

		return runJob(ctx, f.rc, b, probe.open)
	}, func(exec.Retrying) {})
	if jf, ok := errors.AsType[*exec.JobFailure](err); !ok || jf.Reason != exec.MissingDependencyFailure {
		t.Fatalf("err = %v (%T), want *exec.JobFailure with %q", err, err, exec.MissingDependencyFailure)
	}
	if runs != 1 {
		t.Errorf("runs = %d, want 1: retry: 2 must not repeat a missing dependency", runs)
	}
}
