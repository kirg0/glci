package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const runFailureCasesFile = "../../testdata/run/failure.yaml"

type runFailureCase struct {
	Name     string              `yaml:"name"`
	Why      string              `yaml:"why"`
	Src      string              `yaml:"src"`
	Results  map[string][]string `yaml:"results"`
	Attempts map[string]int      `yaml:"attempts"`
	Failed   int                 `yaml:"failed"`
	Err      string              `yaml:"err"`
	Warnings []string            `yaml:"warnings"`
}

func loadRunFailureCases(t *testing.T) []runFailureCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(runFailureCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []runFailureCase
	dec, err := yamlutil.Decode(runFailureCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", runFailureCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", runFailureCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", runFailureCasesFile)
	}
	seen := map[string]bool{}
	for i, row := range rows {
		if row.Name == "" || row.Src == "" || row.Why == "" || len(row.Results) == 0 {
			t.Fatalf("row %d: name, src, why and results are required", i+1)
		}
		if seen[row.Name] {
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func failureOutcome(t *testing.T, token string) error {
	t.Helper()

	switch {
	case token == "ok":
		return nil
	case token == "timeout":
		return &exec.JobFailure{Reason: exec.JobExecutionTimeout, Cause: errors.New("zzz timed out")}
	case token == "system":
		return exec.RunnerSystem(errors.New("zzz daemon broke"))
	case token == "env":
		return errors.New("zzz environment broke")
	case strings.HasPrefix(token, "fail:"):
		code, err := strconv.Atoi(strings.TrimPrefix(token, "fail:"))
		if err != nil {
			t.Fatalf("token %q: %v", token, err)
		}

		return &exec.JobFailure{Reason: exec.ScriptFailure, ExitCode: code}
	}
	t.Fatalf("unknown token %q", token)

	return nil
}

type scriptedRunner struct {
	mu       sync.Mutex
	results  map[string][]error
	attempts map[string]int
}

func (s *scriptedRunner) run(_ context.Context, job *model.ResolvedJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.attempts[job.Name]
	s.attempts[job.Name] = n + 1
	seq := s.results[job.Name]
	if len(seq) == 0 {
		return nil
	}

	return seq[min(n, len(seq)-1)]
}

func runWith(t *testing.T, src string, rf app.RunFlags, runner app.JobRunner) (app.RunResult, *recorder, error) {
	t.Helper()

	rf.Runner = runner
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          writeRepo(t, map[string]string{".gitlab-ci.yml": src}),
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:         true,
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
	}
	rec := &recorder{}
	res, err := app.Run(context.Background(), opts, app.CheckFlags{}, rf, nil, unaskedMaster(t, opts), emitter(rec))

	return res, rec, err
}

func errorEvents(rec *recorder) []events.Error {
	var out []events.Error
	for _, ev := range rec.got {
		if e, ok := ev.Data.(events.Error); ok && ev.Type == events.TypeError {
			out = append(out, e)
		}
	}

	return out
}

func TestRunFailurePolicies(t *testing.T) {
	t.Parallel()

	for _, tc := range loadRunFailureCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			f := &scriptedRunner{results: map[string][]error{}, attempts: map[string]int{}}
			for job, tokens := range tc.Results {
				for _, token := range tokens {
					f.results[job] = append(f.results[job], failureOutcome(t, token))
				}
			}

			res, rec, err := runWith(t, tc.Src, app.RunFlags{Concurrency: 1}, f.run)

			if diff := cmp.Diff(tc.Attempts, f.attempts, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("runs per job (-want +got), %s:\n%s", tc.Why, diff)
			}
			if res.FailedJobs != tc.Failed {
				t.Errorf("FailedJobs = %d, want %d, %s", res.FailedJobs, tc.Failed, tc.Why)
			}
			switch {
			case tc.Err == "" && err != nil:
				t.Errorf("err = %v, want nil, %s", err, tc.Why)
			case tc.Err != "" && (err == nil || err.Error() != tc.Err):
				t.Errorf("err = %v, want %q, %s", err, tc.Err, tc.Why)
			}

			var warnings []string
			for _, e := range errorEvents(rec) {
				if e.Code != "" {
					t.Errorf("error event %q has code %q, want an empty code, %s", e.Message, e.Code, tc.Why)
				}
				if e.Message != tc.Err || tc.Err == "" {
					warnings = append(warnings, e.Message)
				}
			}
			if diff := cmp.Diff(tc.Warnings, warnings, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("error events other than the returned error (-want +got), %s:\n%s", tc.Why, diff)
			}
			if got := res.Warnings.Len(); got != len(tc.Warnings) {
				t.Errorf("result holds %d warnings, want %d, %s", got, len(tc.Warnings), tc.Why)
			}
		})
	}
}

const siblingConfig = "stages: [one, two]\nflaky:\n  stage: one\n  script: [x]\n  retry: 1\nsibling:\n  stage: one\n  script: [x]\nnext:\n  stage: two\n  script: [x]\n"

func TestRunRetriedRunnerFailureDoesNotCancelSiblings(t *testing.T) {
	t.Parallel()

	var (
		mu         sync.Mutex
		flakyRuns  int
		secondSeen = make(chan struct{})
		siblingCtx error
	)
	runner := func(ctx context.Context, job *model.ResolvedJob) error {
		switch job.Name {
		case "flaky":
			mu.Lock()
			flakyRuns++
			n := flakyRuns
			mu.Unlock()
			if n == 1 {
				return exec.RunnerSystem(errors.New("zzz daemon broke"))
			}
			close(secondSeen)

			return nil
		case "sibling":
			<-secondSeen
			mu.Lock()
			siblingCtx = ctx.Err()
			mu.Unlock()
		}

		return nil
	}

	res, _, err := runWith(t, siblingConfig, app.RunFlags{Concurrency: 2}, runner)
	if err != nil {
		t.Fatalf("err = %v, want nil: the failed attempt was retried", err)
	}
	if res.FailedJobs != 0 {
		t.Errorf("FailedJobs = %d, want 0", res.FailedJobs)
	}
	mu.Lock()
	defer mu.Unlock()
	if siblingCtx != nil {
		t.Errorf("sibling saw ctx.Err() = %v after the retry began, want nil", siblingCtx)
	}
	if flakyRuns != 2 {
		t.Errorf("flaky ran %d times, want 2", flakyRuns)
	}
}

func TestRunFinalRunnerFailureCancelsSiblings(t *testing.T) {
	t.Parallel()

	var (
		mu         sync.Mutex
		flakyRuns  int
		siblingCtx error
		next       int
	)
	started := make(chan struct{})
	runner := func(ctx context.Context, job *model.ResolvedJob) error {
		switch job.Name {
		case "flaky":
			mu.Lock()
			flakyRuns++
			mu.Unlock()
			<-started

			return exec.RunnerSystem(errors.New("zzz daemon broke"))
		case "sibling":
			close(started)
			<-ctx.Done()
			mu.Lock()
			siblingCtx = ctx.Err()
			mu.Unlock()

			return ctx.Err()
		case "next":
			mu.Lock()
			next++
			mu.Unlock()
		}

		return nil
	}

	_, rec, err := runWith(t, siblingConfig, app.RunFlags{Concurrency: 2}, runner)
	if want := `job "flaky": zzz daemon broke`; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q: the final runner_system_failure is the environment's", err, want)
	}
	if errors.Is(err, exec.ErrJobFailed) {
		t.Errorf("err = %v is the job's failure, want the environment's", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !errors.Is(siblingCtx, context.Canceled) {
		t.Errorf("sibling ctx.Err() = %v, want context.Canceled", siblingCtx)
	}
	if flakyRuns != 2 {
		t.Errorf("flaky ran %d times, want 2: one retry, then the final attempt", flakyRuns)
	}
	if next != 0 {
		t.Errorf("next ran %d times, want 0 after the run was canceled", next)
	}
	for _, e := range errorEvents(rec) {
		if e.Code != "" {
			t.Errorf("error event %q has code %q, want an empty code", e.Message, e.Code)
		}
	}
}
