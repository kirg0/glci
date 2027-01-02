package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

const (
	zzzProjectDir = "/builds/zzz/proj"
	zzzSecret     = "zzz-secret-marker-7731"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

type phaseCall struct {
	phase       exec.Phase
	script      []string
	hasDeadline bool
	remaining   time.Duration
}

type closeCall struct {
	ctxErr      error
	hasDeadline bool
}

type reclaimCall struct {
	ctxErr      error
	hasDeadline bool
	runCalls    int
}

type claimCall struct {
	ctxErr      error
	hasDeadline bool
	runCalls    int
	reclaims    int
}

type fakeSession struct {
	serviceNames []string
	networkName  string
	claimErr     error
	reclaimErr   error
	onReclaim    func()

	mu       sync.Mutex
	codes    map[exec.Phase]int
	block    map[exec.Phase]bool
	emit     []string
	warnings []error
	closeErr error

	stdout, stderr io.Writer
	calls          []phaseCall
	closes         []closeCall
	reclaims       []reclaimCall
	claims         []claimCall
}

func (s *fakeSession) Run(ctx context.Context, phase exec.Phase, script []string) (int, error) {
	call := phaseCall{phase: phase, script: slices.Clone(script)}
	if d, ok := ctx.Deadline(); ok {
		call.hasDeadline, call.remaining = true, time.Until(d)
	}
	s.mu.Lock()
	s.calls = append(s.calls, call)
	s.mu.Unlock()

	for _, line := range s.emit {
		if _, err := fmt.Fprintln(s.stdout, line); err != nil {
			return 0, err
		}
		if _, err := fmt.Fprintln(s.stderr, line); err != nil {
			return 0, err
		}
	}
	if s.block[phase] {
		<-ctx.Done()

		return 0, ctx.Err()
	}

	return s.codes[phase], nil
}

func (s *fakeSession) Close(ctx context.Context) error {
	_, ok := ctx.Deadline()
	s.mu.Lock()
	s.closes = append(s.closes, closeCall{ctxErr: ctx.Err(), hasDeadline: ok})
	s.mu.Unlock()

	return s.closeErr
}

func (s *fakeSession) Warnings() []error {
	return s.warnings
}

func (s *fakeSession) Name() string {
	return "fake"
}

func (s *fakeSession) ClaimWorkspace(ctx context.Context) error {
	_, ok := ctx.Deadline()
	s.mu.Lock()
	s.claims = append(s.claims, claimCall{ctxErr: ctx.Err(), hasDeadline: ok, runCalls: len(s.calls), reclaims: len(s.reclaims)})
	s.mu.Unlock()

	return s.claimErr
}

func (s *fakeSession) ReclaimWorkspace(ctx context.Context) error {
	_, ok := ctx.Deadline()
	s.mu.Lock()
	s.reclaims = append(s.reclaims, reclaimCall{ctxErr: ctx.Err(), hasDeadline: ok, runCalls: len(s.calls)})
	s.mu.Unlock()
	if s.onReclaim != nil {
		s.onReclaim()
	}

	return s.reclaimErr
}

func (s *fakeSession) ServiceNames() []string {
	return s.serviceNames
}

func (s *fakeSession) NetworkName() string {
	return s.networkName
}

type fakeJobs struct {
	mu        sync.Mutex
	session   *fakeSession
	openErr   error
	createErr error
	closeErr  error

	opened  []string
	created []jobContainerRun
	closed  int
}

func (f *fakeJobs) open(endpoint string, _ []string) (jobRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, endpoint)
	if f.openErr != nil {
		return nil, f.openErr
	}

	return f, nil
}

func (f *fakeJobs) CreateJob(_ context.Context, c jobContainerRun) (jobSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, c)
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.session.stdout, f.session.stderr = c.Stdout, c.Stderr

	return f.session, nil
}

func (f *fakeJobs) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++

	return f.closeErr
}

type jobRun struct {
	err    error
	jobs   *fakeJobs
	out    string
	warns  []string
	rc     jobRunContext
	rj     *model.ResolvedJob
	ranCtx context.Context
}

type jobSetup struct {
	rj      func(*model.ResolvedJob)
	rc      func(*jobRunContext)
	jobs    func(*fakeJobs)
	session func(*fakeSession)
	ctx     func(*testing.T) (context.Context, context.CancelFunc)
}

func zzzVars(pairs ...string) model.Variables {
	out := model.Variables{Values: map[string]model.Variable{}}
	for i := 0; i < len(pairs); i += 2 {
		out.Values[pairs[i]] = model.Variable{Value: pairs[i+1]}
		out.Order = append(out.Order, pairs[i])
	}

	return out
}

func zzzJob(mutate func(*model.ResolvedJob)) *model.ResolvedJob {
	rj := &model.ResolvedJob{
		Name: "build",
		Job: &model.Job{
			Name:   "build",
			Stage:  "build",
			Script: []string{"zzz-script"},
			Image:  &model.Image{Name: "zzz/img:1"},
		},
	}
	if mutate != nil {
		mutate(rj)
	}

	return rj
}

func TestContainerProjectTellsProjectsApart(t *testing.T) {
	t.Parallel()

	one, two := testfs.TempDir(t), testfs.TempDir(t)
	if containerProject(one) == containerProject(two) {
		t.Errorf("%s and %s have the same key %s", one, two, containerProject(one))
	}
	if got := runFake(t, jobSetup{rc: func(rc *jobRunContext) { rc.repo = one }}).jobs.created[0].Project; got != containerProject(one) {
		t.Errorf("the container of a run in %s has project %q, want %q", one, got, containerProject(one))
	}

	link := filepath.Join(two, "link")
	if err := os.Symlink(one, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if got, want := containerProject(link), containerProject(one); got != want {
		t.Errorf("containerProject(link) = %s, want %s: a leftover is removed under any name of the directory", got, want)
	}
}

func zzzContext(t *testing.T, out io.Writer, warn func(string)) jobRunContext {
	t.Helper()

	return jobRunContext{
		repo:       testfs.TempDir(t),
		buildsRoot: testfs.TempDir(t),
		pipeline:   4,
		mode:       exec.WorkspaceShared,
		source:     exec.SourceWorktree,
		endpoint:   "tcp://zzz.invalid:1",
		output:     out,
		tables:     jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}},
		warn:       warn,
	}
}

func runFake(t *testing.T, s jobSetup) jobRun {
	t.Helper()

	var (
		mu    sync.Mutex
		warns []string
	)
	out := &syncBuffer{}
	rc := zzzContext(t, out, func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		warns = append(warns, msg)
	})
	rj := zzzJob(s.rj)
	rc.ids = map[*model.ResolvedJob]int{rj: 9}
	rc.kept = newKeptLog()
	if s.rc != nil {
		s.rc(&rc)
	}
	jobs := &fakeJobs{session: &fakeSession{}}
	if s.session != nil {
		s.session(jobs.session)
	}
	if s.jobs != nil {
		s.jobs(jobs)
	}
	ctx := t.Context()
	if s.ctx != nil {
		var cancel context.CancelFunc
		ctx, cancel = s.ctx(t)
		defer cancel()
	}

	err := runJob(ctx, rc, rj, jobs.open)
	keptNotifier(rc.kept, func(int) string { return rj.Name }, rc.warn)(0)

	mu.Lock()
	defer mu.Unlock()

	return jobRun{err: err, jobs: jobs, out: out.String(), warns: slices.Clone(warns), rc: rc, rj: rj, ranCtx: ctx}
}

func (r jobRun) phases() []exec.Phase {
	var out []exec.Phase
	for _, c := range r.jobs.session.calls {
		out = append(out, c.phase)
	}

	return out
}

func TestRunJobVerdicts(t *testing.T) {
	t.Parallel()

	withAfter := func(rj *model.ResolvedJob) { rj.AfterScript = []string{"zzz-after"} }
	tests := []struct {
		name     string
		setup    jobSetup
		failed   bool
		exitCode int
		warns    []string
		phases   []exec.Phase
		why      string
	}{
		{
			name:   "script exits 0",
			phases: []exec.Phase{exec.PhaseScript},
			why:    "control: a clean script is no error",
		},
		{
			name:     "script exits 3",
			setup:    jobSetup{session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 3} }},
			failed:   true,
			exitCode: 3,
			phases:   []exec.Phase{exec.PhaseScript},
			why:      "ADR-0318 D7: a non-zero script code is the job's own failure with that code",
		},
		{
			name: "after_script fails and errors are not ignored",
			setup: jobSetup{
				rj:      func(rj *model.ResolvedJob) { withAfter(rj); rj.Env = zzzVars("AFTER_SCRIPT_IGNORE_ERRORS", "false") },
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseAfter: 2} },
			},
			failed:   true,
			exitCode: 2,
			phases:   []exec.Phase{exec.PhaseScript, exec.PhaseAfter},
			why:      "ADR-0318 D7: AFTER_SCRIPT_IGNORE_ERRORS=false from the job table fails the job",
		},
		{
			name: "after_script fails and errors are ignored",
			setup: jobSetup{
				rj:      func(rj *model.ResolvedJob) { withAfter(rj); rj.Env = zzzVars("AFTER_SCRIPT_IGNORE_ERRORS", "true") },
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseAfter: 2} },
			},
			warns:  []string{`job "build": after_script failed, but job will continue unaffected: exit code 2`},
			phases: []exec.Phase{exec.PhaseScript, exec.PhaseAfter},
			why:    "control of the row above: the same session, the variable flipped",
		},
		{
			name: "after_script fails with the variable unset",
			setup: jobSetup{
				rj:      withAfter,
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseAfter: 2} },
			},
			warns:  []string{`job "build": after_script failed, but job will continue unaffected: exit code 2`},
			phases: []exec.Phase{exec.PhaseScript, exec.PhaseAfter},
			why:    "gitlab-runner ignores after_script errors by default; ADR-0318 D7",
		},
		{
			name: "after_script runs after a failed script",
			setup: jobSetup{
				rj:      withAfter,
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 1} },
			},
			failed:   true,
			exitCode: 1,
			phases:   []exec.Phase{exec.PhaseScript, exec.PhaseAfter},
			why:      "after_script runs after a failed script too, as it does in GitLab",
		},
		{
			name: "own deadline is the job's failure",
			setup: jobSetup{
				rj:      func(rj *model.ResolvedJob) { rj.Timeout = 40 * time.Millisecond },
				session: func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} },
			},
			failed: true,
			phases: []exec.Phase{exec.PhaseScript},
			why:    "ADR-0318 D6: the job's own expired deadline is code 1, not the environment",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, tc.setup)
			var jf *exec.JobFailure
			isJobFailure := errors.As(got.err, &jf)
			switch {
			case tc.failed && !isJobFailure:
				t.Fatalf("err = %v (%T), want *exec.JobFailure (%s)", got.err, got.err, tc.why)
			case !tc.failed && got.err != nil:
				t.Fatalf("err = %v, want nil (%s)", got.err, tc.why)
			}
			if tc.failed {
				if jf.ExitCode != tc.exitCode {
					t.Errorf("ExitCode = %d, want %d (%s)", jf.ExitCode, tc.exitCode, tc.why)
				}
				if !errors.Is(got.err, exec.ErrJobFailed) {
					t.Errorf("errors.Is(err, exec.ErrJobFailed) = false: the scheduler would read it as the environment (%s)", tc.why)
				}
			}
			if diff := cmp.Diff(tc.warns, got.warns); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.phases, got.phases()); diff != "" {
				t.Errorf("phases (-want +got) (%s):\n%s", tc.why, diff)
			}
			if got.jobs.closed != 1 || len(got.jobs.session.closes) != 1 {
				t.Errorf("runtime closed %d times, session %d times, want 1 and 1: the container goes always (%s)", got.jobs.closed, len(got.jobs.session.closes), tc.why)
			}
		})
	}
}

func TestRunJobDeadlinesComeFromTheJob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		rj           func(*model.ResolvedJob)
		phase        exec.Phase
		low, high    time.Duration
		why          string
		withAfterRun bool
	}{
		{"timeout of the job", func(rj *model.ResolvedJob) { rj.Timeout = 2 * time.Hour }, exec.PhaseScript, 110 * time.Minute, 2 * time.Hour, "ADR-0318 D6: timeout: of the job bounds script", false},
		{"no timeout means one hour", nil, exec.PhaseScript, 59 * time.Minute, time.Hour, "ADR-0318 D6: the default is one hour", false},
		{"after_script timeout from the job table", func(rj *model.ResolvedJob) { rj.Env = zzzVars("RUNNER_AFTER_SCRIPT_TIMEOUT", "2m") }, exec.PhaseAfter, time.Minute, 2 * time.Minute, "ADR-0318 D6: RUNNER_AFTER_SCRIPT_TIMEOUT is read from the job table", true},
		{"after_script default timeout", nil, exec.PhaseAfter, 4 * time.Minute, 5 * time.Minute, "control: five minutes without the variable", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: func(rj *model.ResolvedJob) {
				if tc.withAfterRun {
					rj.AfterScript = []string{"zzz-after"}
				}
				if tc.rj != nil {
					tc.rj(rj)
				}
			}})
			if got.err != nil {
				t.Fatalf("err = %v, want nil", got.err)
			}
			var call *phaseCall
			for i := range got.jobs.session.calls {
				if got.jobs.session.calls[i].phase == tc.phase {
					call = &got.jobs.session.calls[i]
				}
			}
			if call == nil || !call.hasDeadline {
				t.Fatalf("phase %s has no deadline in %+v (%s)", tc.phase, got.jobs.session.calls, tc.why)
			}
			if call.remaining <= tc.low || call.remaining > tc.high {
				t.Errorf("deadline of %s has %s left, want in (%s, %s] (%s)", tc.phase, call.remaining, tc.low, tc.high, tc.why)
			}
		})
	}
}

func TestRunJobOwnDeadlineIsNotTheRunsCancellation(t *testing.T) {
	t.Parallel()

	block := func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} }

	own := runFake(t, jobSetup{
		rj:      func(rj *model.ResolvedJob) { rj.Timeout = 40 * time.Millisecond },
		session: block,
	})
	var jf *exec.JobFailure
	if !errors.As(own.err, &jf) {
		t.Fatalf("own deadline: err = %v (%T), want *exec.JobFailure", own.err, own.err)
	}
	if !strings.Contains(own.err.Error(), "timed out after 40ms") {
		t.Errorf("own deadline: err = %q, want it to say \"timed out after 40ms\"", own.err)
	}

	cancelled := runFake(t, jobSetup{
		session: block,
		ctx: func(t *testing.T) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(40*time.Millisecond, cancel)

			return ctx, cancel
		},
	})
	if errors.As(cancelled.err, &jf) || errors.Is(cancelled.err, exec.ErrJobFailed) {
		t.Errorf("cancelled run: err = %v is the job's failure, want the environment's: the run was stopped, the job did not fail", cancelled.err)
	}
	if !errors.Is(cancelled.err, context.Canceled) {
		t.Errorf("cancelled run: err = %v, want context.Canceled", cancelled.err)
	}
	if len(cancelled.jobs.session.closes) != 1 {
		t.Fatalf("cancelled run: the container was removed %d times, want 1", len(cancelled.jobs.session.closes))
	}
	if c := cancelled.jobs.session.closes[0]; c.ctxErr != nil || !c.hasDeadline {
		t.Errorf("cancelled run: removal context = (err %v, deadline %t), want a live context with a deadline: a cancelled run must still remove the container", c.ctxErr, c.hasDeadline)
	}
}

func TestRunJobContainerSpecFollowsTheJobTable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rj   func(*model.ResolvedJob)
		rc   func(*jobRunContext)
		want jobContainerSpec
		err  string
		why  string
	}{
		{
			name: "plain image",
			want: jobContainerSpec{Image: "zzz/img:1", ProjectDir: zzzProjectDir},
			why:  "ADR-0318 D5: ProjectDir is CI_PROJECT_DIR",
		},
		{
			name: "image name expands",
			rj: func(rj *model.ResolvedJob) {
				rj.Image.Name = "$ZZZ_REG/img:1"
				rj.Env = zzzVars("ZZZ_REG", "zzz.example")
			},
			want: jobContainerSpec{Image: "zzz.example/img:1", ProjectDir: zzzProjectDir},
			why:  "ADR-0318 D5: image:name is expanded by the job table",
		},
		{
			name: "user and platform expand",
			rj: func(rj *model.ResolvedJob) {
				rj.Image.Docker = &model.ImageDocker{User: "$ZZZ_USER", Platform: "linux/$ZZZ_ARCH"}
				rj.Env = zzzVars("ZZZ_USER", "1000", "ZZZ_ARCH", "zzzarch")
			},
			want: jobContainerSpec{Image: "zzz/img:1", User: "1000", Platform: "linux/zzzarch", ProjectDir: zzzProjectDir},
			why:  "ADR-0318 D5: docker.user and docker.platform are expanded too",
		},
		{
			name: "entrypoint and pull policy pass through",
			rj: func(rj *model.ResolvedJob) {
				rj.Image.Entrypoint = []string{"zzz-entry"}
				rj.Image.PullPolicy = []string{"never"}
			},
			want: jobContainerSpec{Image: "zzz/img:1", Entrypoint: []string{"zzz-entry"}, PullPolicy: []string{"never"}, ProjectDir: zzzProjectDir},
			why:  "image:entrypoint and image:pull_policy are the job's own words",
		},
		{
			name: "no image",
			rj:   func(rj *model.ResolvedJob) { rj.Image = nil },
			err:  "the job has no image",
			why:  "ADR-0318 D5: no image is the environment's error",
		},
		{
			name: "image empty after expanding",
			rj:   func(rj *model.ResolvedJob) { rj.Image.Name = "$ZZZ_UNSET_IMAGE" },
			err:  `image "$ZZZ_UNSET_IMAGE" is empty after expanding variables`,
			why:  "ADR-0318 D5: an empty image after expansion is the environment's error",
		},
		{
			name: "no project dir",
			rc:   func(rc *jobRunContext) { rc.tables.facts.ProjectDir = "" },
			err:  "CI_PROJECT_DIR is undefined: the git remote origin names no project, pass --var CI_PROJECT_DIR=<path>",
			why:  "ADR-0318 D5: a container cannot mount the workspace nowhere",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: tc.rj, rc: tc.rc})
			if tc.err != "" {
				if got.err == nil || got.err.Error() != tc.err {
					t.Fatalf("err = %v, want %q (%s)", got.err, tc.err, tc.why)
				}
				if errors.Is(got.err, exec.ErrJobFailed) {
					t.Errorf("err = %v is the job's failure, want the environment's (%s)", got.err, tc.why)
				}
				if len(got.jobs.created) != 0 {
					t.Errorf("a container was created %d times, want never (%s)", len(got.jobs.created), tc.why)
				}
				if got.jobs.closed != 1 {
					t.Errorf("runtime closed %d times, want 1", got.jobs.closed)
				}

				return
			}
			if got.err != nil {
				t.Fatalf("err = %v, want nil", got.err)
			}
			if len(got.jobs.created) != 1 {
				t.Fatalf("containers created = %d, want 1", len(got.jobs.created))
			}
			spec := got.jobs.created[0].Spec
			spec.Env, spec.FileVars = nil, nil
			if diff := cmp.Diff(tc.want, spec); diff != "" {
				t.Errorf("container spec (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobWarnsOfCachePathsMatchingNothing(t *testing.T) {
	t.Parallel()

	const warning = `job "build": cache "default": zzz/: no matching files`
	none := []string{}
	tests := []struct {
		name  string
		rj    func(*model.ResolvedJob)
		files []string
		warn  bool
	}{
		{"nothing declared", nil, nil, false},
		{"cache paths match nothing", func(rj *model.ResolvedJob) { rj.Cache = []model.Cache{{Paths: []string{"zzz/"}}} }, nil, true},
		{"cache paths match a file", func(rj *model.ResolvedJob) { rj.Cache = []model.Cache{{Paths: []string{"zzz/"}}} }, []string{"zzz/x.txt"}, false},
		{"artifacts are not cache", func(rj *model.ResolvedJob) { rj.Artifacts = &model.Artifacts{} }, nil, false},
		{"dependencies listed", func(rj *model.ResolvedJob) { rj.Dependencies = &[]string{"zzz-job"} }, nil, false},
		{"dependencies empty", func(rj *model.ResolvedJob) { rj.Dependencies = &none }, nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: tc.rj, rc: func(rc *jobRunContext) {
				for _, f := range tc.files {
					writeWorkspaceFile(t, rc.repo, f)
				}
			}})
			if got.err != nil {
				t.Fatalf("err = %v, want nil", got.err)
			}
			var want []string
			if tc.warn {
				want = []string{warning}
			}
			if diff := cmp.Diff(want, got.warns); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRunJobWarningsCarryTheJobName(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.AfterScript = []string{"zzz-after"}
			rj.Env = zzzVars("RUNNER_AFTER_SCRIPT_TIMEOUT", "zzz")
		},
		session: func(s *fakeSession) { s.warnings = []error{errors.New("zzz session warning")} },
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	want := []string{
		`job "build": ignoring malformed RUNNER_AFTER_SCRIPT_TIMEOUT timeout: zzz`,
		`job "build": zzz session warning`,
	}
	if diff := cmp.Diff(want, got.warns); diff != "" {
		t.Errorf("warnings (-want +got): the plan's and the session's, each under the job's name (ADR-0318 D8):\n%s", diff)
	}
}

func TestRunJobPlanFallsBackOnAnUnknownGitStrategy(t *testing.T) {
	t.Parallel()

	rc := zzzContext(t, io.Discard, func(string) {})
	rc.mode = exec.WorkspaceIsolated
	rj := zzzJob(func(rj *model.ResolvedJob) { rj.Env = zzzVars("GIT_STRATEGY", "zzz-not-a-strategy") })
	rc.ids = map[*model.ResolvedJob]int{rj: 1}

	p, err := rc.plan(rj, time.Now())
	if err != nil {
		t.Fatalf("plan err = %v, want nil: an unknown strategy falls back", err)
	}
	if len(p.warnings) != 1 || !strings.Contains(p.warnings[0], "zzz-not-a-strategy") {
		t.Errorf("plan warnings = %q, want one that names the value zzz-not-a-strategy (ADR-0318 D8)", p.warnings)
	}
	if p.workspace.Strategy != exec.GitClone {
		t.Errorf("strategy = %q, want %q: the fallback of gitlab-runner", p.workspace.Strategy, exec.GitClone)
	}

	ok := zzzJob(func(rj *model.ResolvedJob) { rj.Env = zzzVars("GIT_STRATEGY", "none") })
	rc.ids[ok] = 2
	p, err = rc.plan(ok, time.Now())
	if err != nil || len(p.warnings) != 0 || p.workspace.Strategy != exec.GitNone {
		t.Errorf("control GIT_STRATEGY=none: err %v, warnings %q, strategy %q, want nil, none and none", err, p.warnings, p.workspace.Strategy)
	}
}

func TestRunJobEnvironmentFailuresAreNotTheJobs(t *testing.T) {
	t.Parallel()

	errOpen := errors.New("zzz cannot open")
	errCreate := errors.New("zzz cannot create")
	tests := []struct {
		name    string
		setup   jobSetup
		want    error
		created int
		closed  int
		why     string
	}{
		{"runtime does not open", jobSetup{jobs: func(f *fakeJobs) { f.openErr = errOpen }}, errOpen, 0, 0, "ADR-0318 D7: no runtime is the environment"},
		{"container is not created", jobSetup{jobs: func(f *fakeJobs) { f.createErr = errCreate }}, errCreate, 1, 1, "ADR-0318 D7: a failed pull or create is the environment"},
		{
			"workspace is not prepared",
			jobSetup{rc: func(rc *jobRunContext) { rc.repo = rc.buildsRoot + "/zzz-missing" }},
			nil, 0, 1, "ADR-0318 D7: a failed Prepare is the environment",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, tc.setup)
			if got.err == nil {
				t.Fatalf("err = nil, want the environment's error (%s)", tc.why)
			}
			if tc.want != nil && !errors.Is(got.err, tc.want) {
				t.Errorf("err = %v, want it to wrap %v", got.err, tc.want)
			}
			if errors.Is(got.err, exec.ErrJobFailed) {
				t.Errorf("err = %v is the job's failure, want the environment's (%s)", got.err, tc.why)
			}
			if len(got.jobs.created) != tc.created {
				t.Errorf("containers created = %d, want %d", len(got.jobs.created), tc.created)
			}
			if got.jobs.closed != tc.closed {
				t.Errorf("runtime closed %d times, want %d", got.jobs.closed, tc.closed)
			}
			if len(got.jobs.session.calls) != 0 {
				t.Errorf("session ran %d phases, want none", len(got.jobs.session.calls))
			}
		})
	}
}

func TestRunJobRemovalErrors(t *testing.T) {
	t.Parallel()

	errRemove := errors.New("zzz cannot remove the container")
	errRuntime := errors.New("zzz cannot close the runtime")
	failing := func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 5} }
	tests := []struct {
		name         string
		setup        jobSetup
		wantFailed   bool
		wantCause    error
		wantWarnings []string
		why          string
	}{
		{
			name:         "failed job and a removal error",
			setup:        jobSetup{session: func(s *fakeSession) { failing(s); s.closeErr = errRemove }},
			wantFailed:   true,
			wantWarnings: []string{`job "build": zzz cannot remove the container`},
			why:          "ADR-0318 D12: the job's verdict wins, the removal error is a warning",
		},
		{
			name:         "failed job and a runtime close error",
			setup:        jobSetup{session: failing, jobs: func(f *fakeJobs) { f.closeErr = errRuntime }},
			wantFailed:   true,
			wantWarnings: []string{`job "build": zzz cannot close the runtime`},
			why:          "ADR-0318 D12: the same for the client",
		},
		{
			name:      "clean job and a removal error",
			setup:     jobSetup{session: func(s *fakeSession) { s.closeErr = errRemove }},
			wantCause: errRemove,
			why:       "ADR-0318 D12: a leaked container beside a clean job is the environment's error",
		},
		{
			name:      "clean job and a runtime close error",
			setup:     jobSetup{jobs: func(f *fakeJobs) { f.closeErr = errRuntime }},
			wantCause: errRuntime,
			why:       "ADR-0318 D12: the same for the client",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, tc.setup)
			var jf *exec.JobFailure
			if isJob := errors.As(got.err, &jf); isJob != tc.wantFailed {
				t.Fatalf("err = %v, job failure = %t, want %t (%s)", got.err, isJob, tc.wantFailed, tc.why)
			}
			if tc.wantFailed && jf.ExitCode != 5 {
				t.Errorf("ExitCode = %d, want 5", jf.ExitCode)
			}
			if tc.wantCause != nil && !errors.Is(got.err, tc.wantCause) {
				t.Errorf("err = %v, want it to wrap %v (%s)", got.err, tc.wantCause, tc.why)
			}
			if diff := cmp.Diff(tc.wantWarnings, got.warns); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
			if len(got.jobs.session.closes) != 1 || got.jobs.closed != 1 {
				t.Errorf("container removed %d times, client closed %d times, want 1 and 1", len(got.jobs.session.closes), got.jobs.closed)
			}
		})
	}
}

func TestRunJobMasksTheContainerOutput(t *testing.T) {
	t.Parallel()

	line := "token=" + zzzSecret + " done"
	emit := func(s *fakeSession) { s.emit = []string{line} }
	secretVars := func(c *jobRunContext) {
		c.tables.secrets = []vars.Var{{Name: "ZZZ_TOKEN", Value: zzzSecret, Masked: true, Level: vars.LevelSecret}}
	}

	control := runFake(t, jobSetup{session: emit})
	if control.err != nil {
		t.Fatalf("control: err = %v, want nil", control.err)
	}
	if got := strings.Count(control.out, zzzSecret); got != 2 {
		t.Fatalf("control without a masked variable: output holds the marker %d times, want 2 (stdout and stderr): %q", got, control.out)
	}

	got := runFake(t, jobSetup{session: emit, rc: secretVars})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	if strings.Contains(got.out, zzzSecret) {
		t.Errorf("the masked value reached the output (ADR-0318 D9): %q", got.out)
	}
	if got.out == "" || strings.Count(got.out, "token=") != 2 || strings.Count(got.out, " done") != 2 {
		t.Errorf("output = %q, want the line twice with only the value hidden", got.out)
	}
	if len(got.jobs.created) != 1 || got.jobs.created[0].Stdout == nil || got.jobs.created[0].Stderr == nil {
		t.Errorf("the container got no writers: %+v", got.jobs.created)
	}
}

func TestRunJobHandsTheWorkspaceAndCounterToTheContainer(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	if len(got.jobs.created) != 1 {
		t.Fatalf("containers created = %d, want 1", len(got.jobs.created))
	}
	c := got.jobs.created[0]
	if c.Pipeline != "4" || c.Job != "build" || c.Workspace != got.rc.repo {
		t.Errorf("container run = (pipeline %q, job %q, workspace %q), want (\"4\", \"build\", %q): shared mode runs on the repository itself", c.Pipeline, c.Job, c.Workspace, got.rc.repo)
	}
	if diff := cmp.Diff([]string{"tcp://zzz.invalid:1"}, got.jobs.opened); diff != "" {
		t.Errorf("runtime opened at (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"zzz-script"}, got.jobs.session.calls[0].script); diff != "" {
		t.Errorf("script (-want +got):\n%s", diff)
	}
}

func TestRunJobBeforeScriptSharesThePhaseOfScript(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{rj: func(rj *model.ResolvedJob) {
		rj.BeforeScript = []string{"zzz-before"}
		rj.AfterScript = []string{"zzz-after"}
	}})
	want := []phaseCall{
		{phase: exec.PhaseScript, script: []string{"zzz-before", "zzz-script"}},
		{phase: exec.PhaseAfter, script: []string{"zzz-after"}},
	}
	calls := got.jobs.session.calls
	for i := range calls {
		calls[i].hasDeadline, calls[i].remaining = false, 0
	}
	if diff := cmp.Diff(want, calls, cmp.AllowUnexported(phaseCall{})); diff != "" {
		t.Errorf("phases (-want +got):\n%s", diff)
	}
}

func TestJobTablePriorityLadder(t *testing.T) {
	t.Parallel()

	const name = "CI_JOB_NAME"
	steps := []struct {
		level string
		put   func(t *jobTables, rj *model.ResolvedJob, value string)
	}{
		{"--var", func(t *jobTables, _ *model.ResolvedJob, v string) {
			t.cli = []vars.Var{{Name: name, Value: v, Level: vars.LevelCLI}}
		}},
		{"--var-file", func(t *jobTables, _ *model.ResolvedJob, v string) {
			t.files = []vars.Var{{Name: name, Value: v, Level: vars.LevelVarFile}}
		}},
		{"profile", func(t *jobTables, _ *model.ResolvedJob, v string) {
			t.profile.Variables = []vars.Var{{Name: name, Value: v, Level: vars.LevelProfile}}
		}},
		{"secret", func(t *jobTables, _ *model.ResolvedJob, v string) {
			t.secrets = []vars.Var{{Name: name, Value: v, Level: vars.LevelSecret}}
		}},
		{"saved", func(t *jobTables, _ *model.ResolvedJob, v string) {
			t.saved = []vars.Var{{Name: name, Value: v, Level: vars.LevelSaved}}
		}},
		{"job", func(_ *jobTables, rj *model.ResolvedJob, v string) { rj.Env = zzzVars(name, v) }},
		{"host", func(t *jobTables, _ *model.ResolvedJob, v string) {
			t.host = []vars.Var{{Name: name, Value: v, Level: vars.LevelHost}}
		}},
	}
	for i, step := range steps {
		t.Run(step.level, func(t *testing.T) {
			t.Parallel()

			tables := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
			rj := zzzJob(nil)
			for j := i; j < len(steps); j++ {
				steps[j].put(&tables, rj, fmt.Sprintf("zzz-%s", steps[j].level))
			}
			got, _ := tables.of(rj, 1, time.Time{})
			want := "zzz-" + step.level
			if v := jobValue(got.values, name); v != want {
				t.Errorf("%s = %q, want %q: every lower level is set too, SPEC §11.1", name, v, want)
			}
			if n := countPrefix(got.env, name+"="); n != 1 || !slices.Contains(got.env, name+"="+want) {
				t.Errorf("env holds %d entries of %s (want 1, equal to %q): %q", n, name, want, got.env)
			}
		})
	}

	t.Run("predefined", func(t *testing.T) {
		t.Parallel()

		tables := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
		got, _ := tables.of(zzzJob(nil), 1, time.Time{})
		if v := jobValue(got.values, name); v != "build" {
			t.Errorf("%s = %q, want %q: the lowest level is the predefined row of the job itself", name, v, "build")
		}
	})
}

func countPrefix(list []string, prefix string) int {
	n := 0
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}

	return n
}

func TestJobTableFileSecrets(t *testing.T) {
	t.Parallel()

	secrets := []vars.Var{
		{Name: "ZZZ_FILE", Value: "zzz-file-value", Masked: true, Level: vars.LevelSecret},
		{Name: "ZZZ_PLAIN", Value: "zzz-plain-value", Masked: true, Level: vars.LevelSecret},
	}
	base := jobTables{
		facts:       vars.Facts{ProjectDir: zzzProjectDir},
		secrets:     secrets,
		fileSecrets: map[string]bool{"ZZZ_FILE": true},
	}

	got, _ := base.of(zzzJob(nil), 1, time.Time{})
	if diff := cmp.Diff([]exec.FileVar{{Name: "ZZZ_FILE", Value: "zzz-file-value"}}, got.fileVars); diff != "" {
		t.Errorf("file variables (-want +got):\n%s", diff)
	}
	if countPrefix(got.env, "ZZZ_FILE=") != 0 {
		t.Errorf("env holds the file secret: %q; a file variable is a path, not a value in the environment", got.env)
	}
	if !slices.Contains(got.env, "ZZZ_PLAIN=zzz-plain-value") {
		t.Errorf("env = %q, want the plain secret in it", got.env)
	}
	for _, v := range []string{"zzz-file-value", "zzz-plain-value"} {
		if !slices.Contains(got.masked, v) {
			t.Errorf("masked = %q, want it to hold %q", got.masked, v)
		}
	}

	overridden := base
	overridden.cli = []vars.Var{{Name: "ZZZ_FILE", Value: "zzz-from-cli", Level: vars.LevelCLI}}
	got, _ = overridden.of(zzzJob(nil), 1, time.Time{})
	if len(got.fileVars) != 0 || !slices.Contains(got.env, "ZZZ_FILE=zzz-from-cli") {
		t.Errorf("a --var over a file secret: file vars %v, env %q, want none and ZZZ_FILE=zzz-from-cli: the value that won is not the secret's", got.fileVars, got.env)
	}
}

func TestJobTableFileReferenceGetsThePath(t *testing.T) {
	t.Parallel()

	secrets := []vars.Var{{Name: "ZZZ_FILE", Value: "zzz-file-value", Masked: true, Level: vars.LevelSecret}}
	rj := func() *model.ResolvedJob {
		return zzzJob(func(rj *model.ResolvedJob) { rj.Env = zzzVars("X", "k=$ZZZ_FILE") })
	}
	tests := []struct {
		name       string
		projectDir string
		cli        []vars.Var
		want       string
		wantFile   bool
		why        string
	}{
		{
			name:       "the project directory of the facts",
			projectDir: zzzProjectDir,
			want:       "X=k=" + zzzProjectDir + ".tmp/ZZZ_FILE",
			wantFile:   true,
			why:        "the runner expands a file variable reference to <CI_PROJECT_DIR>.tmp/<name>",
		},
		{
			name:       "another project directory",
			projectDir: "/builds/zzz/other",
			want:       "X=k=/builds/zzz/other.tmp/ZZZ_FILE",
			wantFile:   true,
			why:        "the path follows CI_PROJECT_DIR, not a constant",
		},
		{
			name:       "a --var of the name",
			projectDir: zzzProjectDir,
			cli:        []vars.Var{{Name: "ZZZ_FILE", Value: "zzz-from-cli", Level: vars.LevelCLI}},
			want:       "X=k=zzz-from-cli",
			why:        "control: the --var that won is a plain value, so no file and no path",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tables := jobTables{
				facts:       vars.Facts{ProjectDir: tc.projectDir},
				secrets:     secrets,
				fileSecrets: map[string]bool{"ZZZ_FILE": true},
				cli:         tc.cli,
			}
			got, _ := tables.of(rj(), 1, time.Time{})
			for name, list := range map[string][]string{"env": got.env, "serviceEnv": got.serviceEnv} {
				if !slices.Contains(list, tc.want) {
					t.Errorf("%s = %q, want %q in it (%s)", name, list, tc.want, tc.why)
				}
				if n := countPrefix(list, "X="); n != 1 {
					t.Errorf("%s holds %d entries of X, want 1: %q", name, n, list)
				}
				if tc.wantFile {
					if joined := strings.Join(list, "\n"); strings.Contains(joined, "zzz-file-value") {
						t.Errorf("%s carries the content of the file variable: %q", name, list)
					}
				}
			}
			var wantFiles []exec.FileVar
			if tc.wantFile {
				wantFiles = []exec.FileVar{{Name: "ZZZ_FILE", Value: "zzz-file-value"}}
			}
			if diff := cmp.Diff(wantFiles, got.fileVars); diff != "" {
				t.Errorf("file variables (-want +got):\n%s", diff)
			}
			for _, m := range got.masked {
				if strings.Contains(m, ".tmp/") {
					t.Errorf("masked = %q holds a path: the path of a file is not a secret", got.masked)
				}
			}
			if tc.wantFile && !slices.Contains(got.masked, "zzz-file-value") {
				t.Errorf("masked = %q, want the content of the file variable in it", got.masked)
			}
		})
	}
}

func TestNewJobTablesPassesOnlyDeclaredSecrets(t *testing.T) {
	t.Parallel()

	var res CheckResult
	res.loaded.Config.Secrets = []config.Secret{
		{Name: "ZZZ_DECLARED_FILE", Type: config.SecretTypeFile},
		{Name: "ZZZ_DECLARED"},
	}
	res.stored = []vars.Var{
		{Name: "ZZZ_DECLARED_FILE", Value: "zzz-v1", Masked: true, Level: vars.LevelSecret},
		{Name: "ZZZ_UNDECLARED", Value: zzzSecret, Masked: true, Level: vars.LevelSecret},
		{Name: "ZZZ_DECLARED", Value: "zzz-v2", Masked: true, Level: vars.LevelSecret},
	}
	res.variables = newRunVariables(context.Background(), testfs.TempDir(t), LintOptions{}, vars.Local{DefaultBranch: "main"})
	if !slices.ContainsFunc(res.stored, func(v vars.Var) bool { return v.Value == zzzSecret }) {
		t.Fatal("the fixture does not hold the undeclared secret: the test would prove nothing")
	}

	tables := newJobTables(res, LintOptions{}, vars.Facts{ProjectDir: zzzProjectDir})
	got, _ := tables.of(zzzJob(nil), 1, time.Time{})

	all := strings.Join(slices.Concat(got.env, got.masked, fileVarValues(got.fileVars)), "\n")
	if strings.Contains(all, zzzSecret) || strings.Contains(all, "ZZZ_UNDECLARED") {
		t.Errorf("an undeclared secret reached the job (SPEC §24.5): %q", all)
	}
	if diff := cmp.Diff([]exec.FileVar{{Name: "ZZZ_DECLARED_FILE", Value: "zzz-v1"}}, got.fileVars); diff != "" {
		t.Errorf("file variables (-want +got):\n%s", diff)
	}
	if !slices.Contains(got.env, "ZZZ_DECLARED=zzz-v2") {
		t.Errorf("env = %q, want the declared secret ZZZ_DECLARED in it", got.env)
	}
}

func fileVarValues(files []exec.FileVar) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Name, f.Value)
	}

	return out
}

func TestNewJobTablesTakesHostEnvironmentOnlyOnRequest(t *testing.T) {
	t.Parallel()

	environ := []string{"ZZZ_HOST_ONLY=zzz-host"}
	var res CheckResult
	res.variables = newRunVariables(context.Background(), testfs.TempDir(t), LintOptions{}, vars.Local{DefaultBranch: "main"})

	with, _ := newJobTables(res, LintOptions{HostEnv: true, Environ: environ}, vars.Facts{ProjectDir: zzzProjectDir}).of(zzzJob(nil), 1, time.Time{})
	if !slices.Contains(with.env, "ZZZ_HOST_ONLY=zzz-host") {
		t.Errorf("with --host-env: env = %q, want ZZZ_HOST_ONLY in it", with.env)
	}
	without, _ := newJobTables(res, LintOptions{Environ: environ}, vars.Facts{ProjectDir: zzzProjectDir}).of(zzzJob(nil), 1, time.Time{})
	if countPrefix(without.env, "ZZZ_HOST_ONLY=") != 0 {
		t.Errorf("without --host-env: env = %q, want no ZZZ_HOST_ONLY: the host does not leak into jobs by default (SPEC §11.1)", without.env)
	}
}

func TestLazyJobRunnerBuildsOnceAtTheFirstJob(t *testing.T) {
	t.Parallel()

	var (
		mu     sync.Mutex
		builds int
		ran    []string
	)
	lazy := lazyJobRunner(func(context.Context) (JobRunner, error) {
		mu.Lock()
		builds++
		mu.Unlock()

		return func(_ context.Context, rj *model.ResolvedJob) error {
			mu.Lock()
			defer mu.Unlock()
			ran = append(ran, rj.Name)

			return nil
		}, nil
	})
	mu.Lock()
	if builds != 0 {
		t.Fatalf("builds before any job = %d, want 0", builds)
	}
	mu.Unlock()

	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d"} {
		wg.Go(func() {
			if err := lazy(t.Context(), zzzJob(func(rj *model.ResolvedJob) { rj.Name = name })); err != nil {
				t.Errorf("job %s: err = %v, want nil", name, err)
			}
		})
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if builds != 1 {
		t.Errorf("builds = %d, want 1 for four jobs", builds)
	}
	slices.Sort(ran)
	if diff := cmp.Diff([]string{"a", "b", "c", "d"}, ran); diff != "" {
		t.Errorf("jobs run (-want +got):\n%s", diff)
	}
}

func TestLazyJobRunnerRepeatsABuildFailureForEveryJob(t *testing.T) {
	t.Parallel()

	errBuild := errors.New("zzz no runtime")
	calls := 0
	lazy := lazyJobRunner(func(context.Context) (JobRunner, error) {
		calls++

		return func(context.Context, *model.ResolvedJob) error {
			t.Error("the runner of a failed build was called")

			return nil
		}, errBuild
	})
	for _, name := range []string{"a", "b"} {
		if err := lazy(t.Context(), zzzJob(func(rj *model.ResolvedJob) { rj.Name = name })); !errors.Is(err, errBuild) {
			t.Errorf("job %s: err = %v, want %v", name, err, errBuild)
		}
	}
	if calls != 1 {
		t.Errorf("builds = %d, want 1: a failed build is not retried per job", calls)
	}
}

func TestRunRevisionAndFullSHA(t *testing.T) {
	t.Parallel()

	const full40 = "0123456789abcdef0123456789abcdef01234567"
	const other40 = "fedcba9876543210fedcba9876543210fedcba98"
	full64 := full40 + "0123456789abcdef01234567"
	tests := []struct {
		name string
		sha  string
		want bool
	}{
		{"sha1", full40, true},
		{"sha256", full64, true},
		{"abbreviated", full40[:12], false},
		{"upper case", strings.ToUpper(full40), false},
		{"not hex", strings.Repeat("g", 40), false},
		{"empty", "", false},
		{"41 characters", full40 + "0", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := fullSHA(tc.sha); got != tc.want {
				t.Errorf("fullSHA(%q) = %t, want %t", tc.sha, got, tc.want)
			}
		})
	}

	predef, _ := vars.Synthesize(vars.Facts{Env: func(name string) (string, bool) {
		switch name {
		case "GITLAB_CI":
			return "true", true
		case "CI_COMMIT_SHA":
			return other40, true
		}

		return "", false
	}}, vars.MomentJob)
	if got := runRevision(predef, vars.Facts{}); got != other40 {
		t.Errorf("runRevision with a full CI_COMMIT_SHA = %q, want %q", got, other40)
	}
	empty, _ := vars.Synthesize(vars.Facts{}, vars.MomentJob)
	if got := runRevision(empty, vars.Facts{}); got != "" {
		t.Errorf("runRevision with no SHA anywhere = %q, want empty", got)
	}
}

func TestJobTablesResourceGroup(t *testing.T) {
	t.Parallel()

	var res CheckResult
	res.variables = newRunVariables(context.Background(), testfs.TempDir(t), LintOptions{}, vars.Local{DefaultBranch: "main"})
	tables := newJobTables(res, LintOptions{}, vars.Facts{ProjectDir: zzzProjectDir})

	tests := []struct {
		name  string
		group string
		stage string
		env   model.Variables
		nojob bool
		want  string
		why   string
	}{
		{name: "literal", group: "zzz-prod", stage: "build", want: "zzz-prod", why: "a name without variables is kept"},
		{name: "predefined variable", group: "deploy-$CI_JOB_STAGE", stage: "test", want: "deploy-test", why: "CI_JOB_STAGE comes from the job's own stage"},
		{name: "predefined variable other stage", group: "deploy-$CI_JOB_STAGE", stage: "release", want: "deploy-release", why: "the expansion is per job"},
		{name: "job variable", group: "zzz-$TARGET", stage: "build", env: zzzVars("TARGET", "eu"), want: "zzz-eu", why: "variables: of the job are in the table"},
		{name: "undefined variable", group: "$ZZZ_UNDEFINED", stage: "build", want: "", why: "an empty name is no lock"},
		{name: "job id is absent", group: "x-$CI_JOB_ID", stage: "build", want: "x-", why: "CI_JOB_ID is not in the table when the name is expanded"},
		{name: "pipeline id alone", group: "$CI_PIPELINE_ID", stage: "build", want: "", why: "CI_PIPELINE_ID is not in the table when the name is expanded"},
		{name: "no group", group: "", stage: "build", want: "", why: "nothing to expand"},
		{name: "no job", group: "zzz-prod", nojob: true, want: "", why: "a job without a body takes no lock"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rj := zzzJob(func(rj *model.ResolvedJob) {
				rj.Stage = tc.stage
				rj.ResourceGroup = tc.group
				rj.Env = tc.env
			})
			if tc.nojob {
				rj.Job = nil
			}
			if got := tables.resourceGroup(rj); got != tc.want {
				t.Errorf("resourceGroup(%q, stage %q) = %q, want %q (%s)", tc.group, tc.stage, got, tc.want, tc.why)
			}
		})
	}
}
