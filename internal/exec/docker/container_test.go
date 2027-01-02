//go:build docker

package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/exec/exectest"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	testImage   = "alpine:3"
	testProj    = "/builds/proj"
	testJobRaw  = "test: unit/1"
	testProject = "zzzproj"
)

var pipelineSeq atomic.Int64

func testEndpoint() string {
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		return h
	}
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/docker_engine"
	}

	return "unix:///var/run/docker.sock"
}

func testClient(t *testing.T) *Client {
	t.Helper()

	c, err := Open(testEndpoint())
	if err != nil {
		t.Skipf("docker endpoint %s cannot be opened: %v", testEndpoint(), err)
	}
	t.Cleanup(func() { _ = c.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := c.Ping(ctx); err != nil {
		t.Skipf("no reachable docker daemon at %s: %v", testEndpoint(), err)
	}
	if _, err := c.api.ImageInspect(ctx, testImage); err != nil {
		t.Skipf("image %s is not present locally (docker pull %s): %v", testImage, testImage, err)
	}

	return c
}

func uniquePipeline() string {
	return fmt.Sprintf("t%d-%d", time.Now().UnixNano(), pipelineSeq.Add(1))
}

func removeContainer(t *testing.T, c *Client, ref string) {
	t.Helper()

	t.Cleanup(func() {
		_, _ = c.api.ContainerRemove(context.Background(), ref, client.ContainerRemoveOptions{Force: true})
	})
}

func newSpec(t *testing.T, workspace string) JobContainer {
	t.Helper()

	return JobContainer{
		Project:    testProject,
		Pipeline:   uniquePipeline(),
		Job:        testJobRaw,
		Image:      testImage,
		Workspace:  workspace,
		ProjectDir: testProj,
	}
}

func createJob(t *testing.T, c *Client, spec JobContainer) *Session {
	t.Helper()

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	removeContainer(t, c, s.ID())
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	return s
}

func TestJobContainerContract(t *testing.T) {
	t.Parallel()

	c := testClient(t)

	exectest.Contract(t, func(t *testing.T, workspace string) exec.Session {
		return createJob(t, c, newSpec(t, workspace))
	})
}

func TestContainerName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		pipeline string
		job      string
		want     string
	}{
		{name: "plain job", pipeline: "p1", job: "build", want: "glci-p1-" + exec.JobContainerName("a1", "build")},
		{name: "job with punctuation", pipeline: "p1", job: "test: unit/1", want: "glci-p1-" + exec.JobContainerName("a1", "test: unit/1")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ContainerName("a1", tt.pipeline, tt.job); got != tt.want {
				t.Errorf("ContainerName(a1, %q, %q) = %q, want %q", tt.pipeline, tt.job, got, tt.want)
			}
		})
	}

	if a, b := ContainerName("a1", "p", "a b"), ContainerName("a1", "p", "a:b"); a == b {
		t.Errorf("distinct jobs share the container name %q", a)
	}
	if a, b := ContainerName("a1", "p", "build"), ContainerName("a2", "p", "build"); a == b {
		t.Errorf("one job of two projects has the container name %q in both", a)
	}
}

func TestCreateJobNameAndLabels(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	spec := newSpec(t, testfs.TempDir(t))
	s := createJob(t, c, spec)

	wantName := "glci-" + spec.Pipeline + "-" + exec.JobContainerName(spec.Project, spec.Job)
	if got := s.Name(); got != wantName {
		t.Errorf("Session.Name() = %q, want %q", got, wantName)
	}

	res, err := c.api.ContainerInspect(context.Background(), s.ID(), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("ContainerInspect: %v", err)
	}
	if got := strings.TrimPrefix(res.Container.Name, "/"); got != wantName {
		t.Errorf("daemon name = %q, want %q", got, wantName)
	}

	labels := res.Container.Config.Labels
	if _, ok := labels["io.glci.managed"]; !ok {
		t.Errorf("label io.glci.managed is missing: %v", labels)
	}
	if got := labels["io.glci.project"]; got != spec.Project {
		t.Errorf("label io.glci.project = %q, want %q", got, spec.Project)
	}
	if got := labels["io.glci.pipeline"]; got != spec.Pipeline {
		t.Errorf("label io.glci.pipeline = %q, want %q", got, spec.Pipeline)
	}
	if got := labels["io.glci.job"]; got != spec.Job {
		t.Errorf("label io.glci.job = %q, want %q", got, spec.Job)
	}
}

func TestCreateJobRemovesLeftoverWithSameName(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	spec := newSpec(t, testfs.TempDir(t))
	spec.Keep = true

	first := createJob(t, c, spec)
	second := createJob(t, c, spec)

	if first.ID() == second.ID() {
		t.Fatalf("both sessions share the container %s", first.ID())
	}
	if _, err := c.api.ContainerInspect(context.Background(), first.ID(), client.ContainerInspectOptions{}); err == nil {
		t.Errorf("the leftover container %s still exists", first.ID())
	}
	if _, err := c.api.ContainerInspect(context.Background(), second.ID(), client.ContainerInspectOptions{}); err != nil {
		t.Errorf("the new container %s is gone: %v", second.ID(), err)
	}
}

func TestCloseKeepSemantics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		keep       bool
		wantExists bool
	}{
		{name: "removed by default", keep: false, wantExists: false},
		{name: "kept on request", keep: true, wantExists: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := testClient(t)
			spec := newSpec(t, testfs.TempDir(t))
			spec.Keep = tt.keep
			s := createJob(t, c, spec)

			if err := s.Close(context.Background()); err != nil {
				t.Fatalf("Close: %v", err)
			}
			after, err := c.api.ContainerInspect(context.Background(), s.ID(), client.ContainerInspectOptions{})
			if exists := err == nil; exists != tt.wantExists {
				t.Errorf("container exists after Close = %v, want %v (Keep=%v, inspect error: %v)", exists, tt.wantExists, tt.keep, err)
			}
			if tt.wantExists && err == nil && after.Container.State.Running {
				t.Errorf("a kept container is still running after Close, want it stopped")
			}
		})
	}
}

func TestCreateJobRejections(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	ws := testfs.TempDir(t)

	tests := []struct {
		name   string
		mutate func(*JobContainer)
		why    string
		want   string
	}{
		{name: "empty image", mutate: func(s *JobContainer) { s.Image = "" }, why: "no image to run"},
		{name: "empty job", mutate: func(s *JobContainer) { s.Job = "" }, why: "no name for the container"},
		{name: "empty pipeline", mutate: func(s *JobContainer) { s.Pipeline = "" }, why: "no name for the container"},
		{name: "relative workspace", mutate: func(s *JobContainer) { s.Workspace = "rel/dir" }, why: "bind source must be absolute", want: `bind source "rel/dir" is not an absolute host path`},
		{name: "relative project dir", mutate: func(s *JobContainer) { s.ProjectDir = "builds/proj" }, why: "bind target must be absolute"},
		{
			name:   "file variable name with traversal",
			mutate: func(s *JobContainer) { s.FileVars = []exec.FileVar{{Name: "../x", Value: "v"}} },
			why:    "the name becomes a file name under .tmp",
			want:   `file variable name "../x" is not a valid variable name`,
		},
		{
			name: "file variable also in env",
			mutate: func(s *JobContainer) {
				s.Env = []string{"K=1"}
				s.FileVars = []exec.FileVar{{Name: "K", Value: "v"}}
			},
			why:  "one name cannot be both",
			want: "variable K is both a file variable and an environment variable",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec := newSpec(t, ws)
			tt.mutate(&spec)
			s, err := c.CreateJob(context.Background(), spec)
			if err == nil {
				removeContainer(t, c, s.ID())
				_ = s.Close(context.Background())
				t.Fatalf("CreateJob accepted the spec (%s)", tt.why)
			}
			if tt.want != "" && !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestCreateJobRejectsUNCWorkspace(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("UNC workspace paths are only recognised when the host is Windows")
	}

	c := testClient(t)
	spec := newSpec(t, `\\host\share\ws`)
	s, err := c.CreateJob(context.Background(), spec)
	if err == nil {
		removeContainer(t, c, s.ID())
		_ = s.Close(context.Background())
		t.Fatalf("CreateJob accepted a UNC workspace")
	}
	want := `bind source "\\\\host\\share\\ws": UNC paths are not supported`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to contain %q", err, want)
	}
}

func TestCreateJobMissingImage(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	spec := newSpec(t, testfs.TempDir(t))
	spec.Image = "glci.invalid/none:0"

	s, err := c.CreateJob(context.Background(), spec)
	if err == nil {
		removeContainer(t, c, s.ID())
		t.Fatalf("CreateJob accepted an image that is not present")
	}
	if !strings.Contains(err.Error(), "is not present locally") {
		t.Errorf("error = %q, want it to contain %q", err, "is not present locally")
	}
}

func TestRunUnknownPhase(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	s := createJob(t, c, newSpec(t, testfs.TempDir(t)))

	for _, phase := range []exec.Phase{0, 99} {
		if code, err := s.Run(context.Background(), phase, []string{"true"}); err == nil {
			t.Errorf("Run(%s) = (%d, nil), want an error", phase, code)
		}
	}
	if code, err := s.Run(context.Background(), exec.PhaseScript, []string{"true"}); err != nil || code != 0 {
		t.Errorf("control: Run(step_script) after the rejected phases = (%d, %v), want (0, nil)", code, err)
	}
}

func TestRunCancelKillsContainer(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	s := createJob(t, c, newSpec(t, testfs.TempDir(t)))

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(700*time.Millisecond, cancel)
	defer cancel()

	start := time.Now()
	code, err := s.Run(ctx, exec.PhaseScript, []string{"sleep 60"})
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Errorf("Run returned after %s, want it to follow the cancellation", elapsed)
	}
	if code != -1 {
		t.Errorf("exit code = %d, want -1", code)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want one matching context.Canceled", err)
	}

	res, ierr := c.api.ContainerInspect(context.Background(), s.ID(), client.ContainerInspectOptions{})
	if ierr == nil && res.Container.State != nil && res.Container.State.Running {
		t.Errorf("container %s is still running after the cancellation", s.ID())
	}
}

func TestStdoutAndStderrAreSeparate(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	var stdout, stderr bytes.Buffer
	spec := newSpec(t, testfs.TempDir(t))
	spec.Stdout, spec.Stderr = &stdout, &stderr
	s := createJob(t, c, spec)

	script := []string{"echo out-marker-7f3", "echo err-marker-9c1 >&2"}
	for _, m := range []string{"out-marker-7f3", "err-marker-9c1"} {
		if !strings.Contains(strings.Join(script, "\n"), m) {
			t.Fatalf("marker %q is not in the script", m)
		}
	}
	if code, err := s.Run(context.Background(), exec.PhaseScript, script); err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
	}

	wantOut := "\x1b[32;1m$ echo out-marker-7f3\x1b[0;m\nout-marker-7f3\n\x1b[32;1m$ echo err-marker-9c1 >&2\x1b[0;m\n"
	if stdout.String() != wantOut {
		t.Errorf("Stdout = %q, want %q", stdout.String(), wantOut)
	}
	if stderr.String() != "err-marker-9c1\n" {
		t.Errorf("Stderr = %q, want %q", stderr.String(), "err-marker-9c1\n")
	}
}

func TestStdoutCarriesCommandEcho(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	var stdout bytes.Buffer
	spec := newSpec(t, testfs.TempDir(t))
	spec.Stdout = &stdout
	s := createJob(t, c, spec)

	if code, err := s.Run(context.Background(), exec.PhaseScript, []string{"echo out-marker-5d2"}); err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
	}

	want := "\x1b[32;1m$ echo out-marker-5d2\x1b[0;m\nout-marker-5d2\n"
	if stdout.String() != want {
		t.Errorf("Stdout = %q, want %q", stdout.String(), want)
	}
}

func TestErrexitStopsScriptAndAfterScriptStillRuns(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	var stdout bytes.Buffer
	spec := newSpec(t, testfs.TempDir(t))
	spec.Stdout = &stdout
	s := createJob(t, c, spec)

	script := []string{"echo before-marker-1a4", "false", "echo skipped-marker-8e6"}
	got, err := exec.RunStages(context.Background(), s, exec.Stages{
		Script:            script,
		AfterScript:       []string{"echo after-marker-3b9"},
		IgnoreAfterErrors: true,
	})
	if err != nil {
		t.Fatalf("RunStages: %v", err)
	}
	if !got.Failed || got.ScriptCode != 1 || !got.AfterRan || got.AfterCode != 0 {
		t.Errorf("Outcome = %+v, want Failed, ScriptCode 1, AfterRan, AfterCode 0", got)
	}

	out := stdout.String()
	for _, want := range []string{"before-marker-1a4\n", "Running after script...", "$ echo after-marker-3b9", "after-marker-3b9\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("Stdout = %q, want it to contain %q", out, want)
		}
	}
	if strings.Contains(out, "skipped-marker-8e6") {
		t.Errorf("Stdout = %q shows a command that ran after the failure", out)
	}
	if strings.Index(out, "before-marker-1a4\n") > strings.Index(out, "Running after script...") {
		t.Errorf("Stdout = %q, want the script output before the after_script notice", out)
	}
}

func TestWorkspaceIsBoundAtProjectDir(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	ws := testfs.TempDir(t)
	s := createJob(t, c, newSpec(t, ws))

	if code, err := s.Run(context.Background(), exec.PhaseScript, []string{"pwd > cwd.txt"}); err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v), want (0, nil)", code, err)
	}
	b, err := os.ReadFile(filepath.Join(ws, "cwd.txt"))
	if err != nil {
		t.Fatalf("read cwd.txt: %v", err)
	}
	if got := strings.TrimSpace(string(b)); got != testProj {
		t.Errorf("working directory = %q, want %q", got, testProj)
	}
}

var bashImages = []string{"bash:5", "gitlab/gitlab-runner:alpine-v18.11.0", "gitlab/gitlab-ce:18.11.9-ce.0", "debian:stable-slim"}

func bashImageClient(t *testing.T) (*Client, string) {
	t.Helper()

	c := testClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var withEntrypoint []string
	for _, img := range bashImages {
		res, err := c.api.ImageInspect(ctx, img)
		if err != nil {
			continue
		}
		if len(res.Config.Entrypoint) > 0 {
			withEntrypoint = append(withEntrypoint, img)

			continue
		}

		return c, img
	}
	t.Skipf("no image with bash and an empty entrypoint among %q is present locally (--pull is not implemented); present but with an entrypoint, which CreateJob does not clear: %q", bashImages, withEntrypoint)

	return nil, ""
}

func TestShellOnImageWithoutBashIsSh(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	var stdout bytes.Buffer
	spec := newSpec(t, testfs.TempDir(t))
	spec.Stdout = &stdout
	s := createJob(t, c, spec)

	if code, err := s.Run(context.Background(), exec.PhaseScript, []string{`[ -z "${BASH_VERSION-}" ]`, "echo no-bash-marker-7c2"}); err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v), want (0, nil); stdout %q", code, err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "no-bash-marker-7c2\n") {
		t.Errorf("Stdout = %q, want the marker", stdout.String())
	}
}

func TestShellOnImageWithBashIsBash(t *testing.T) {
	t.Parallel()

	c, img := bashImageClient(t)
	var stdout bytes.Buffer
	spec := newSpec(t, testfs.TempDir(t))
	spec.Image = img
	spec.Stdout = &stdout
	s := createJob(t, c, spec)

	code, err := s.Run(context.Background(), exec.PhaseScript, []string{`[ -n "$BASH_VERSION" ]`, "echo bash-marker-4f8"})
	if err != nil || code != 0 {
		t.Fatalf("image %s: Run = (%d, %v), want (0, nil); stdout %q", img, code, err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "bash-marker-4f8\n") {
		t.Errorf("Stdout = %q, want the marker", stdout.String())
	}
}

func TestPipefailFailsStageOnBash(t *testing.T) {
	t.Parallel()

	c, img := bashImageClient(t)
	var stdout bytes.Buffer
	spec := newSpec(t, testfs.TempDir(t))
	spec.Image = img
	spec.Stdout = &stdout
	s := createJob(t, c, spec)

	if code, err := s.Run(context.Background(), exec.PhaseScript, []string{"true | true"}); err != nil || code != 0 {
		t.Fatalf("control on image %s: Run = (%d, %v), want (0, nil)", img, code, err)
	}
	code, err := s.Run(context.Background(), exec.PhaseScript, []string{"false | true", "echo past-pipe-marker-2d6"})
	if err != nil {
		t.Fatalf("image %s: Run: %v", img, err)
	}
	if code == 0 {
		t.Errorf("image %s: exit = 0, want non-zero: a failing pipeline stage must fail the script", img)
	}
	if strings.Contains(stdout.String(), "past-pipe-marker-2d6") {
		t.Errorf("Stdout = %q shows a command that ran after the failed pipeline", stdout.String())
	}
}
