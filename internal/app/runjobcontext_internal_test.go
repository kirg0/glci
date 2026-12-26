package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

type pingCountingRuntime struct {
	pings atomic.Int64
}

func (r *pingCountingRuntime) Ping(context.Context, string) (check.RuntimePing, error) {
	r.pings.Add(1)

	return check.RuntimePing{APIVersion: "1.44", MinAPIVersion: "1.40"}, nil
}

func (r *pingCountingRuntime) Info(context.Context, string) (check.RuntimeInfo, error) {
	return check.RuntimeInfo{}, nil
}

func (r *pingCountingRuntime) ImageInspect(context.Context, string, string, string) (check.RuntimeImage, error) {
	return check.RuntimeImage{}, nil
}

const zzzEndpoint = "tcp://zzz.invalid:7"

func contextResult(t *testing.T, root string) (CheckResult, LintOptions, *pingCountingRuntime) {
	t.Helper()

	rt := &pingCountingRuntime{}
	opts := LintOptions{Root: root, NoGit: true}
	var res CheckResult
	res.root = root
	res.variables = newRunVariables(context.Background(), root, opts, vars.Local{DefaultBranch: "main"})
	res.env = check.NewEnv(check.EnvOptions{Runtime: rt, DockerHost: zzzEndpoint})

	return res, opts, rt
}

func zzzJobs(names ...string) []model.ResolvedJob {
	out := make([]model.ResolvedJob, 0, len(names))
	for _, n := range names {
		out = append(out, *zzzJob(func(rj *model.ResolvedJob) { rj.Name = n }))
	}

	return out
}

func TestNewJobRunContextLayout(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	res, opts, rt := contextResult(t, root)
	jobs := zzzJobs("a", "b", "c")
	rc, err := newJobRunContext(t.Context(), res, opts, CheckFlags{}, RunFlags{}, jobs, func(string) {}, nil)
	if err != nil {
		t.Fatalf("newJobRunContext = %v, want nil", err)
	}

	if want := filepath.Join(root, ".glci", "builds"); rc.buildsRoot != want {
		t.Errorf("buildsRoot = %q, want %q (ADR-0318 D3)", rc.buildsRoot, want)
	}
	if rc.repo != root {
		t.Errorf("repo = %q, want %q", rc.repo, root)
	}
	if rc.endpoint != zzzEndpoint {
		t.Errorf("endpoint = %q, want %q: the one the gate saw", rc.endpoint, zzzEndpoint)
	}
	if rt.pings.Load() != 1 {
		t.Errorf("runtime pinged %d times, want 1", rt.pings.Load())
	}
	for i := range jobs {
		if got := rc.ids[&jobs[i]]; got != i+1 {
			t.Errorf("job id of %s = %d, want %d: the position in the pipeline, counted from 1", jobs[i].Name, got, i+1)
		}
	}
	if rc.mode != "isolated" || rc.source != "worktree" {
		t.Errorf("mode %q, source %q, want the defaults isolated and worktree (SPEC §4.2)", rc.mode, rc.source)
	}
	if rc.output == nil {
		t.Error("output = nil, want a writer even when none was given")
	}
}

func TestNewJobRunContextClearsTheArtifactsOfItsPipeline(t *testing.T) {
	t.Parallel()

	seeded := []string{
		filepath.Join("7", "build.tar"),
		filepath.Join("7", "build.dotenv.json"),
		filepath.Join("7", "nested", "zzz.txt"),
	}
	other := filepath.Join("8", "build.tar")
	seed := func(t *testing.T, root string) string {
		t.Helper()

		store := filepath.Join(root, ".glci", "artifacts")
		for _, rel := range append(slices.Clone(seeded), other) {
			path := filepath.Join(store, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("zzz-stale"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		return store
	}
	exists := func(path string) bool {
		_, err := os.Lstat(path)

		return err == nil
	}

	t.Run("without NoArtifacts", func(t *testing.T) {
		t.Parallel()

		root := testfs.TempDir(t)
		store := seed(t, root)
		res, opts, _ := contextResult(t, root)
		if _, err := newJobRunContext(t.Context(), res, opts, CheckFlags{}, RunFlags{PipelineID: 7}, zzzJobs("build"), func(string) {}, nil); err != nil {
			t.Fatalf("newJobRunContext = %v, want nil", err)
		}
		if exists(filepath.Join(store, "7")) {
			t.Errorf("the directory of pipeline 7 survived: a run starts with an empty store of its own pipeline")
		}
		if !exists(filepath.Join(store, other)) {
			t.Errorf("%s was removed: only the directory of this pipeline goes", other)
		}
	})

	t.Run("with NoArtifacts", func(t *testing.T) {
		t.Parallel()

		root := testfs.TempDir(t)
		store := seed(t, root)
		res, opts, _ := contextResult(t, root)
		if _, err := newJobRunContext(t.Context(), res, opts, CheckFlags{NoArtifacts: true}, RunFlags{PipelineID: 7}, zzzJobs("build"), func(string) {}, nil); err != nil {
			t.Fatalf("newJobRunContext = %v, want nil", err)
		}
		for _, rel := range append(slices.Clone(seeded), other) {
			if !exists(filepath.Join(store, rel)) {
				t.Errorf("%s was removed under NoArtifacts, want the store untouched", rel)
			}
		}
	})
}

func TestNewJobRunContextPipelineCounter(t *testing.T) {
	t.Parallel()

	next := func(t *testing.T, root string, rf RunFlags) int {
		t.Helper()

		res, opts, _ := contextResult(t, root)
		rc, err := newJobRunContext(t.Context(), res, opts, CheckFlags{}, rf, zzzJobs("a"), func(string) {}, nil)
		if err != nil {
			t.Fatalf("newJobRunContext = %v, want nil", err)
		}
		facts := rc.tables.facts
		read := facts.PipelineID
		if rf.PipelineID > 0 {
			read = facts.PipelineFlag
		}
		if rc.pipeline != read {
			t.Errorf("pipeline = %d, but the table of the job reads CI_PIPELINE_ID %d: the container and the variable disagree", rc.pipeline, read)
		}

		return rc.pipeline
	}

	root := testfs.TempDir(t)
	first := next(t, root, RunFlags{})
	if second := next(t, root, RunFlags{}); second != first+1 {
		t.Errorf("second run took pipeline %d, want %d: the counter of state.json advances once per run", second, first+1)
	}
	if got := next(t, root, RunFlags{PipelineID: 4242}); got != 4242 {
		t.Errorf("--pipeline-id 4242 gave pipeline %d, want 4242", got)
	}
	if third := next(t, root, RunFlags{}); third != first+2 {
		t.Errorf("run after --pipeline-id took pipeline %d, want %d: the flag replaces the counter and does not move it (ADR-0318 D3)", third, first+2)
	}

	fresh := testfs.TempDir(t)
	if got := next(t, fresh, RunFlags{PipelineID: 4242}); got != 4242 {
		t.Fatalf("--pipeline-id on a fresh root gave %d, want 4242", got)
	}
	raw, err := os.ReadFile(filepath.Join(fresh, ".glci", "state.json"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("reading state.json: %v", err)
	}
	if strings.Contains(string(raw), "pipelines") {
		t.Errorf("--pipeline-id wrote a pipeline counter into state.json: %s", raw)
	}
	if got := next(t, fresh, RunFlags{}); got != first {
		t.Errorf("first counter run on a root that saw only --pipeline-id took %d, want %d (the first of a fresh root)", got, first)
	}
}

func TestNewJobRunContextWithoutChecksIsAnError(t *testing.T) {
	t.Parallel()

	_, err := newJobRunContext(t.Context(), CheckResult{}, LintOptions{}, CheckFlags{}, RunFlags{}, nil, func(string) {}, nil)
	if err == nil || !strings.Contains(err.Error(), "the checks never ran") {
		t.Errorf("err = %v, want one that says the checks never ran", err)
	}
}
