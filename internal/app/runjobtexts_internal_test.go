package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
)

type eventLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *eventLines) Emit(ev events.Event) {
	b, err := json.Marshal(ev.Data)
	if err != nil {
		b = []byte(err.Error())
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, string(ev.Type)+" "+string(b))
}

type serviceLogJobs struct {
	*fakeJobs
	log string
}

func (j serviceLogJobs) CreateJob(ctx context.Context, c jobContainerRun) (jobSession, error) {
	if _, err := io.WriteString(c.Stdout, j.log); err != nil {
		return nil, err
	}

	return j.fakeJobs.CreateJob(ctx, c)
}

func TestRunJobHidesSecretsInEveryTextItPrints(t *testing.T) {
	t.Parallel()

	const (
		mark  = "zzz-text-marker-7731"
		token = "glrt-zzzTextMarker77"
	)
	warnings := func(text string) func(*fakeSession) {
		return func(s *fakeSession) { s.warnings = []error{errors.New(text)} }
	}
	tests := []struct {
		name    string
		rj      func(*model.ResolvedJob)
		rc      func(*jobRunContext)
		jobs    func(*fakeJobs)
		session func(*fakeSession)
		service string
		junit   string
		want    string
		why     string
	}{
		{name: "warning of the session", session: warnings("pull zzz.example/" + mark + "/img: denied"), want: "pull zzz.example/[MASKED]/img: denied", why: "an image name may hold a secret"},
		{name: "token in a warning of the session", session: warnings("denied for " + token), want: "denied for glrt-[MASKED]", why: "the token prefixes of the log hold for a warning too"},
		{name: "log of a service", service: "*** WARNING: Service zzz\nenv ZZZ_S=" + mark + "\n", want: "env ZZZ_S=[MASKED]", why: "the health check writes the log of a service to the output of the job"},
		{name: "container not created", jobs: func(j *fakeJobs) { j.createErr = errors.New("no such image: " + mark) }, want: "no such image: [MASKED]", why: "the error of the daemon ends the run"},
		{name: "workspace not claimed", rj: noClone, rc: isolated, session: func(s *fakeSession) { s.claimErr = errors.New("claim " + mark) }, want: "claim [MASKED]", why: "a text of a container"},
		{name: "workspace not reclaimed", session: func(s *fakeSession) { s.reclaimErr = errors.New("reclaim " + mark) }, want: "reclaim [MASKED]", why: "a text of a container"},
		{name: "container not removed", session: func(s *fakeSession) { s.closeErr = errors.New("close " + mark) }, want: "close [MASKED]", why: "joined to the result after the job"},
		{name: "runtime not closed", jobs: func(j *fakeJobs) { j.closeErr = errors.New("runtime " + mark) }, want: "runtime [MASKED]", why: "the last error joined to the result"},
		{
			name: "container not removed after a failed script",
			session: func(s *fakeSession) {
				s.codes = map[exec.Phase]int{exec.PhaseScript: 1}
				s.closeErr = errors.New("close " + mark)
			},
			want: "close [MASKED]", why: "beside a failed job the error is a warning",
		},
		{name: "image of the job", rj: func(rj *model.ResolvedJob) { rj.Image = &model.Image{Name: "zzz.example/$ZZZ_S/img"} }, want: `"image":"zzz.example/[MASKED]/img"`, why: "job_started names the expanded image"},
		{name: "value of a variable", rj: func(rj *model.ResolvedJob) { rj.Env = zzzVars("RUNNER_AFTER_SCRIPT_TIMEOUT", "$ZZZ_S") }, want: "timeout: [MASKED]", why: "a warning quotes a value glci cannot read"},
		{name: "junit report", junit: `<testsuite><testcase classname="C" name="a"><failure message="got ` + mark + `">at ` + mark + `</failure></testcase></testsuite>`, want: `"got [MASKED]"`, why: "--junit prints the reports of the jobs"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stream := &eventLines{}
			em := events.NewEmitter(stream, nil)
			var mu sync.Mutex
			var stderr []string
			warn := func(msg string) {
				mu.Lock()
				defer mu.Unlock()
				stderr = append(stderr, msg)
				emitWarning(em, errs.New("", errs.Position{}, msg))
			}
			job := []model.ResolvedJob{*zzzJob(tc.rj)}
			rj := &job[0]
			rc := zzzContext(t, io.Discard, warn)
			rc.ids = map[*model.ResolvedJob]int{rj: 1}
			rc.events = em
			rc.junit = &junitReports{}
			rc.logs = newJobLogs(rc.repo, rc.pipeline, job, rc.ids)
			rc.tables.secrets = []vars.Var{{Name: "ZZZ_S", Value: mark, Masked: true, Level: vars.LevelSecret}}
			if tc.rc != nil {
				tc.rc(&rc)
			}
			if tc.junit != "" {
				rj.Artifacts = junitArtifacts("", "r.xml")
				writeRepoFile(t, rc.repo, "r.xml", []byte(tc.junit))
			}
			fake := &fakeJobs{session: &fakeSession{}}
			if tc.session != nil {
				tc.session(fake.session)
			}
			if tc.jobs != nil {
				tc.jobs(fake)
			}
			open := func(endpoint string, policy []string) (jobRuntime, error) {
				if _, err := fake.open(endpoint, policy); err != nil {
					return nil, err
				}

				return serviceLogJobs{fakeJobs: fake, log: tc.service}, nil
			}

			g := &graph.Graph{Stages: []string{"build"}, Nodes: []graph.Node{{Job: 0, Name: rj.Name}}}
			plan := exec.Plan{Concurrency: 1, Jobs: exec.JobPolicies(g, job)}
			_, err := schedule(t.Context(), g, plan, func(ctx context.Context, _ int) error {
				return runJob(ctx, rc, rj, open)
			}, func(int) string { return rj.Name }, warn, func(int) {})
			if err != nil {
				stderr = append(stderr, err.Error())
			}
			suites, jerr := json.Marshal(rc.junit.suites(job))
			if jerr != nil {
				t.Fatal(jerr)
			}

			all := strings.Join(append(append(stderr, stream.lines...), string(suites)), "\n")
			if !strings.Contains(all, tc.want) {
				t.Errorf("nothing says %q (%s):\n%s", tc.want, tc.why, all)
			}
			for _, secret := range []string{mark, strings.TrimPrefix(token, "glrt-")} {
				if strings.Contains(all, secret) {
					t.Errorf("the secret is shown (%s):\n%s", tc.why, all)
				}
			}
		})
	}
}

func TestRunJobKeepsTheVerdictOfAHiddenError(t *testing.T) {
	t.Parallel()

	const mark = "zzz-text-marker-7731"
	got := runFake(t, jobSetup{
		rc: func(rc *jobRunContext) {
			rc.tables.secrets = []vars.Var{{Name: "ZZZ_S", Value: mark, Masked: true, Level: vars.LevelSecret}}
		},
		jobs: func(j *fakeJobs) { j.createErr = errors.Join(errors.New(mark), context.DeadlineExceeded) },
	})
	if f, ok := exec.FailureOf(got.err); !ok || f.Reason != exec.RunnerSystemFailure {
		t.Errorf("FailureOf = %v, %v, want %s: retry reads the reason", f, ok, exec.RunnerSystemFailure)
	}
	if !errors.Is(got.err, context.DeadlineExceeded) {
		t.Errorf("err = %v, lost the error under it", got.err)
	}
}
