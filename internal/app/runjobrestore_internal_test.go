package app

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/testfs"
)

type pipelineSnapshot struct {
	g graphSnapshot
	j instancesSnapshot
}

func (s *pipelineSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	s.g.AfterPhase(id, st)
	s.j.AfterPhase(id, st)
}

func resolvePipeline(t *testing.T, src string) ([]model.ResolvedJob, *graph.Graph) {
	t.Helper()

	root := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(src), 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}
	opts := LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		NoGit:         true,
		ProfileInput:  ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		Environ:       []string{},
		GitLabVersion: gitlabver.LatestKnown().String(),
	}
	snap := &pipelineSnapshot{}
	res, err := resolveRun(context.Background(), "zzz", opts, nil, snap, resolve.PhaseGraph)
	if err != nil {
		t.Fatalf("resolving the fixture: %v", err)
	}
	if snap.g.graph == nil || len(snap.j.jobs) == 0 {
		t.Fatalf("no graph or no jobs after phase 12: %v", res.Diags)
	}

	return snap.j.jobs, snap.g.graph
}

func jobNamed(t *testing.T, jobs []model.ResolvedJob, name string) int {
	t.Helper()

	for i := range jobs {
		if jobs[i].Name == name {
			return i
		}
	}
	t.Fatalf("no job %q among the instances", name)

	return -1
}

func jobNames(jobs []model.ResolvedJob, idx []int) []string {
	var out []string
	for _, i := range idx {
		out = append(out, jobs[i].Name)
	}

	return out
}

const sourcesBase = `stages: [build, test, deploy]
p:
  stage: .pre
  script: [x]
a:
  stage: build
  script: [x]
b:
  stage: build
  script: [x]
par:
  stage: build
  parallel: 2
  script: [x]
peer:
  stage: test
  script: [x]
late:
  stage: deploy
  script: [x]
q:
  stage: .post
  script: [x]
consumer:
  stage: test
  script: [x]
`

func TestArtifactSources(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		extra string
		want  []string
		why   string
	}{
		{"nothing declared", "", []string{"p", "a", "b", "par 1/2", "par 2/2"}, "SPEC 15.1: all earlier stages, .pre in, same stage and later and .post out"},
		{"dependencies one", "  dependencies: [a]\n", []string{"a"}, "SPEC 15.1: dependencies narrows the earlier stages"},
		{"dependencies empty", "  dependencies: []\n", nil, "SPEC 15.1: an empty list downloads nothing"},
		{"dependencies same stage later and post", "  dependencies: [a, peer, late, q]\n", []string{"a"}, "a stage that has not finished before the consumer is not a source"},
		{"dependencies in reverse order", "  dependencies: [b, a]\n", []string{"a", "b"}, "the result follows the pipeline, not the list"},
		{"dependencies name a parallel job", "  dependencies: [par]\n", []string{"par 1/2", "par 2/2"}, "the resolver expands the name to its instances"},
		{"dependencies name an unknown job", "  dependencies: [nosuch, a]\n", []string{"a"}, "a name nothing carries restores nothing"},
		{"needs one", "  needs: [a]\n", []string{"a"}, "needs without artifacts: restores by default"},
		{"needs artifacts true", "  needs: [{job: a, artifacts: true}]\n", []string{"a"}, "explicit true is the default"},
		{"needs artifacts false", "  needs: [{job: a, artifacts: false}]\n", nil, "SPEC 15.1: artifacts false takes no files"},
		{"needs mixed", "  needs: [b, {job: a, artifacts: false}]\n", []string{"b"}, "only the need that keeps artifacts counts"},
		{"needs empty", "  needs: []\n", nil, "an empty needs is a DAG node with no sources"},
		{"needs same stage", "  needs: [peer]\n", []string{"peer"}, "a DAG does not look at stages"},
		{"needs pre job", "  needs: [p]\n", []string{"p"}, ".pre is an ordinary source"},
		{"needs parallel job", "  needs: [par]\n", []string{"par 1/2", "par 2/2"}, "the resolver expands the name to its instances"},
		{"needs in reverse order", "  needs: [b, a]\n", []string{"a", "b"}, "the result follows the pipeline, not the list"},
		{"needs optional on a missing job", "  needs: [{job: nosuch, optional: true}, a]\n", []string{"a"}, "an absent optional job is no source and no failure"},
		{"needs of another project", "  needs: [{project: zzz/other, job: a, ref: main}, b]\n", []string{"b"}, "a cross-project need is not a local job"},
		{"needs of another pipeline", "  needs: [{pipeline: '123', job: a}, b]\n", []string{"b"}, "a cross-pipeline need is not a local job"},
		{"needs and dependencies", "  needs: [a, b]\n  dependencies: [b, p]\n", []string{"b"}, "the intersection of the two"},
		{"needs and empty dependencies", "  needs: [a]\n  dependencies: []\n", nil, "an empty dependencies wins over needs"},
		{"needs false and dependencies", "  needs: [{job: a, artifacts: false}, b]\n  dependencies: [a]\n", nil, "dependencies cannot bring back a need that keeps no artifacts"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			jobs, g := resolvePipeline(t, sourcesBase+tc.extra)
			consumer := jobNamed(t, jobs, "consumer")
			got := jobNames(jobs, artifactSources(g, jobs, consumer))
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("sources (-want +got) [%s]:\n%s", tc.why, diff)
			}
		})
	}
}

func TestArtifactSourcesGuards(t *testing.T) {
	t.Parallel()

	jobs, g := resolvePipeline(t, sourcesBase)
	consumer := jobNamed(t, jobs, "consumer")
	tests := []struct {
		name     string
		g        *graph.Graph
		consumer int
	}{
		{"no graph", nil, consumer},
		{"negative consumer", g, -1},
		{"consumer past the jobs", g, len(jobs)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := artifactSources(tc.g, jobs, tc.consumer); got != nil {
				t.Errorf("sources = %v, want nil", got)
			}
		})
	}
}

type memberFile struct{ name, body string }

func tarBytes(t *testing.T, files ...memberFile) []byte {
	t.Helper()

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: f.name, Mode: 0o644, Size: int64(len(f.body)), ModTime: time.Unix(1_700_000_000, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", f.name, err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatalf("tar body %s: %v", f.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("closing the tar: %v", err)
	}

	return buf.Bytes()
}

type restoreEnv struct {
	rc        jobRunContext
	rj        *model.ResolvedJob
	workspace string
	store     string
}

func newRestoreEnv(t *testing.T, src, consumer string, now time.Time) restoreEnv {
	t.Helper()

	jobs, g := resolvePipeline(t, src)
	ids := make(map[*model.ResolvedJob]int, len(jobs))
	for i := range jobs {
		ids[&jobs[i]] = i + 1
	}
	repo := testfs.TempDir(t)
	rc := jobRunContext{
		repo:     repo,
		pipeline: 4,
		mode:     exec.WorkspaceIsolated,
		ids:      ids,
		logs:     newJobLogs(repo, 4, jobs, ids),
		jobs:     jobs,
		graph:    g,
		now:      func() time.Time { return now },
	}
	store := filepath.Join(repo, ".glci", "artifacts", "4")
	if err := os.MkdirAll(store, 0o777); err != nil {
		t.Fatalf("creating the store: %v", err)
	}

	return restoreEnv{rc: rc, rj: &jobs[jobNamed(t, jobs, consumer)], workspace: testfs.TempDir(t), store: store}
}

func (e restoreEnv) put(t *testing.T, name string, data []byte) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(e.store, name), data, 0o666); err != nil {
		t.Fatalf("writing %s: %v", name, err)
	}
}

func (e restoreEnv) sidecar(t *testing.T, stem, expireAt string) {
	t.Helper()

	body := `{"expire_in":"zzz","created_at":"2026-01-01T00:00:00Z"`
	if expireAt != "" {
		body += `,"expire_at":"` + expireAt + `"`
	}
	e.put(t, stem+".json", []byte(body+"}\n"))
}

func (e restoreEnv) workspaceFiles(t *testing.T) map[string]string {
	t.Helper()

	out := map[string]string{}
	err := filepath.WalkDir(e.workspace, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(e.workspace, p)
		out[filepath.ToSlash(rel)] = string(data)

		return err
	})
	if err != nil {
		t.Fatalf("walking the workspace: %v", err)
	}

	return out
}

const restoreTwoSources = `stages: [build, test]
a:
  stage: build
  script: [x]
b:
  stage: build
  script: [x]
consumer:
  stage: test
  script: [x]
`

func TestRestoreArtifacts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("no archive restores nothing and is no error", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
		if err := e.rc.restoreArtifacts(e.rj, e.workspace); err != nil {
			t.Fatalf("err = %v, want nil: a source without an archive is no failure", err)
		}
		if diff := cmp.Diff(map[string]string{}, e.workspaceFiles(t)); diff != "" {
			t.Errorf("workspace (-want +got):\n%s", diff)
		}
	})

	t.Run("the archive of an earlier pipeline is not restored", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
		e.put(t, "a.tar", tarBytes(t, memberFile{"x.txt", "from-a"}))
		e.rc.pipeline = 5
		if err := e.rc.restoreArtifacts(e.rj, e.workspace); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if diff := cmp.Diff(map[string]string{}, e.workspaceFiles(t)); diff != "" {
			t.Errorf("workspace (-want +got):\n%s", diff)
		}
	})

	t.Run("a sidecar is not restored with its archive", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
		e.put(t, "a.tar", tarBytes(t, memberFile{"out/x.txt", "from-a"}))
		e.sidecar(t, "a", "2027-01-01T00:00:00Z")
		if err := e.rc.restoreArtifacts(e.rj, e.workspace); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if diff := cmp.Diff(map[string]string{"out/x.txt": "from-a"}, e.workspaceFiles(t)); diff != "" {
			t.Errorf("workspace (-want +got):\n%s", diff)
		}
	})

	t.Run("an archive without a sidecar is restored", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
		e.put(t, "a.tar", tarBytes(t, memberFile{"x.txt", "from-a"}))
		if err := e.rc.restoreArtifacts(e.rj, e.workspace); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if diff := cmp.Diff(map[string]string{"x.txt": "from-a"}, e.workspaceFiles(t)); diff != "" {
			t.Errorf("workspace (-want +got):\n%s", diff)
		}
	})

	expiry := []struct {
		name     string
		expireAt string
		expired  bool
		why      string
	}{
		{"expired", "2026-06-01T11:59:59Z", true, "SPEC 15.1: an expired archive of a dependency fails the job"},
		{"expires exactly now", "2026-06-01T12:00:00Z", false, "the archive is gone only after its expire_at"},
		{"expires later", "2026-06-01T12:00:01Z", false, "control: the same fixture, not yet expired"},
		{"never", "", false, "expire_in never writes no expire_at"},
	}
	for _, tc := range expiry {
		t.Run("expiry "+tc.name, func(t *testing.T) {
			t.Parallel()

			e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
			e.put(t, "a.tar", tarBytes(t, memberFile{"a.txt", "from-a"}))
			e.sidecar(t, "a", tc.expireAt)
			e.put(t, "b.tar", tarBytes(t, memberFile{"b.txt", "from-b"}))
			err := e.rc.restoreArtifacts(e.rj, e.workspace)
			files := e.workspaceFiles(t)
			if !tc.expired {
				if err != nil {
					t.Fatalf("err = %v, want nil [%s]", err, tc.why)
				}
				if diff := cmp.Diff(map[string]string{"a.txt": "from-a", "b.txt": "from-b"}, files); diff != "" {
					t.Errorf("workspace (-want +got) [%s]:\n%s", tc.why, diff)
				}

				return
			}
			jf, ok := errors.AsType[*exec.JobFailure](err)
			if !ok {
				t.Fatalf("err = %v (%T), want *exec.JobFailure [%s]", err, err, tc.why)
			}
			if jf.Reason != exec.MissingDependencyFailure {
				t.Errorf("Reason = %q, want %q", jf.Reason, exec.MissingDependencyFailure)
			}
			if !strings.Contains(err.Error(), `artifacts of dependency "a" expired at 2026-06-01T11:59:59Z`) {
				t.Errorf("error = %q, want the expired dependency with its UTC time", err)
			}
			if len(files) != 0 {
				t.Errorf("workspace = %v, want nothing unpacked: the job fails before it starts", files)
			}
		})
	}

	t.Run("every expired dependency is named", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
		for _, name := range []string{"a", "b"} {
			e.put(t, name+".tar", tarBytes(t, memberFile{name + ".txt", name}))
			e.sidecar(t, name, "2026-01-01T00:00:00Z")
		}
		err := e.rc.restoreArtifacts(e.rj, e.workspace)
		if _, ok := errors.AsType[*exec.JobFailure](err); !ok {
			t.Fatalf("err = %v (%T), want *exec.JobFailure", err, err)
		}
		for _, want := range []string{`dependency "a" expired`, `dependency "b" expired`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to contain %q", err, want)
			}
		}
	})

	t.Run("the later job of the pipeline overwrites the earlier", func(t *testing.T) {
		t.Parallel()

		const src = `stages: [build, test]
z:
  stage: build
  script: [x]
a:
  stage: build
  script: [x]
consumer:
  stage: test
  script: [x]
`
		e := newRestoreEnv(t, src, "consumer", now)
		e.put(t, "z.tar", tarBytes(t, memberFile{"f.txt", "from-z"}, memberFile{"only-z.txt", "z"}))
		e.put(t, "a.tar", tarBytes(t, memberFile{"f.txt", "from-a"}))
		if err := e.rc.restoreArtifacts(e.rj, e.workspace); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		want := map[string]string{"f.txt": "from-a", "only-z.txt": "z"}
		if diff := cmp.Diff(want, e.workspaceFiles(t)); diff != "" {
			t.Errorf("workspace (-want +got): a is later in the pipeline although earlier by name:\n%s", diff)
		}
	})

	t.Run("a stem collision restores the archive of the job asked for", func(t *testing.T) {
		t.Parallel()

		const src = `stages: [build, test]
"a b":
  stage: build
  script: [x]
a_b:
  stage: build
  script: [x]
first:
  stage: test
  dependencies: ["a b"]
  script: [x]
second:
  stage: test
  dependencies: [a_b]
  script: [x]
`
		tests := []struct {
			consumer string
			want     string
		}{
			{"first", "from-a-space-b"},
			{"second", "from-a-underscore-b"},
		}
		for _, tc := range tests {
			e := newRestoreEnv(t, src, tc.consumer, now)
			e.put(t, "a_b.tar", tarBytes(t, memberFile{"x.txt", "decoy: the bare stem belongs to nobody"}))
			e.put(t, "a_b-1.tar", tarBytes(t, memberFile{"x.txt", "from-a-space-b"}))
			e.put(t, "a_b-2.tar", tarBytes(t, memberFile{"x.txt", "from-a-underscore-b"}))
			if err := e.rc.restoreArtifacts(e.rj, e.workspace); err != nil {
				t.Fatalf("%s: err = %v, want nil", tc.consumer, err)
			}
			if diff := cmp.Diff(map[string]string{"x.txt": tc.want}, e.workspaceFiles(t)); diff != "" {
				t.Errorf("%s: workspace (-want +got) [ADR-0328 D7, tail 443]:\n%s", tc.consumer, diff)
			}
		}
	})

	t.Run("a broken archive is an error of the run, not a verdict of the job", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
		e.put(t, "a.tar", []byte("this is not a tar archive"+strings.Repeat("\x01", 600)))
		err := e.rc.restoreArtifacts(e.rj, e.workspace)
		if err == nil {
			t.Fatal("err = nil, want an error")
		}
		if _, ok := errors.AsType[*exec.JobFailure](err); ok {
			t.Errorf("err = %v is a *exec.JobFailure, want a plain error", err)
		}
		if !strings.HasPrefix(err.Error(), `artifacts of "a": `) {
			t.Errorf("error = %q, want the prefix %q", err, `artifacts of "a": `)
		}
	})

	t.Run("a broken sidecar is an error of the run, not a verdict of the job", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "consumer", now)
		e.put(t, "a.tar", tarBytes(t, memberFile{"x.txt", "x"}))
		e.put(t, "a.json", []byte("{not json"))
		err := e.rc.restoreArtifacts(e.rj, e.workspace)
		if err == nil {
			t.Fatal("err = nil, want an error")
		}
		if _, ok := errors.AsType[*exec.JobFailure](err); ok {
			t.Errorf("err = %v is a *exec.JobFailure, want a plain error", err)
		}
		if !strings.HasPrefix(err.Error(), `artifacts of "a": .glci/artifacts/4/a.json: `) {
			t.Errorf("error = %q, want the prefix %q", err, `artifacts of "a": .glci/artifacts/4/a.json: `)
		}
		if got := e.workspaceFiles(t); len(got) != 0 {
			t.Errorf("workspace = %v, want nothing unpacked", got)
		}
	})

	t.Run("a consumer with no sources does not open the store", func(t *testing.T) {
		t.Parallel()

		e := newRestoreEnv(t, restoreTwoSources, "a", now)
		e.rc.repo = filepath.Join(testfs.TempDir(t), "absent")
		if err := e.rc.restoreArtifacts(e.rj, e.workspace); err != nil {
			t.Errorf("err = %v, want nil: the first stage has nothing to restore", err)
		}
	})
}
