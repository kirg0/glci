//go:build docker

package app_test

import (
	"bytes"
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/testfs"
)

const e2eImage = "alpine:3"

type e2eOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *e2eOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.Write(p)
}

func (o *e2eOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.String()
}

func e2eEndpoint() string {
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		return h
	}
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/docker_engine"
	}

	return "unix:///var/run/docker.sock"
}

func e2eDocker(t *testing.T, args ...string) (string, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := osexec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()

	return strings.TrimSpace(string(out)), err
}

func requireDaemon(t *testing.T) {
	t.Helper()

	if _, err := osexec.LookPath("docker"); err != nil {
		t.Skipf("the docker CLI is not on PATH (%v); the end-to-end run is obligatory in the Linux CI job, where the daemon and the CLI are there", err)
	}
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the end-to-end run clones a repository and is obligatory in CI", err)
	}
	if out, err := e2eDocker(t, "info", "--format", "{{.ServerVersion}}"); err != nil {
		t.Skipf("no docker daemon answers (%v: %s); the end-to-end run is obligatory in the Linux CI job", err, out)
	}
	if out, err := e2eDocker(t, "image", "inspect", e2eImage, "--format", "{{.Id}}"); err != nil {
		t.Skipf("image %s is not present locally (%v: %s); run `docker pull %s`, the run below uses --pull never", e2eImage, err, out, e2eImage)
	}
}

func e2eRepo(t *testing.T, config string) string {
	t.Helper()

	return e2eRepoFiles(t, map[string]string{".gitlab-ci.yml": config})
}

func e2eRepoFiles(t *testing.T, files map[string]string) string {
	t.Helper()

	root := testfs.TempDir(t)
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("creating the directory of %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "zzz@example.invalid"},
		{"config", "user.name", "zzz"},
		{"config", "commit.gpgsign", "false"},
		{"remote", "add", "origin", "https://example.invalid/zzz/proj.git"},
		{"add", "-A"},
		{"commit", "-q", "-m", "zzz fixture"},
	} {
		cmd := osexec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}

	return root
}

type e2eRun struct {
	res      app.RunResult
	err      error
	output   string
	pipeline int
	root     string
}

func runE2E(t *testing.T, config string, rf app.RunFlags) e2eRun {
	t.Helper()

	return runE2EFiles(t, map[string]string{".gitlab-ci.yml": config}, rf)
}

func runE2EFiles(t *testing.T, files map[string]string, rf app.RunFlags) e2eRun {
	t.Helper()

	requireDaemon(t)
	root := e2eRepoFiles(t, files)
	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000
	out := &e2eOutput{}
	rf.PipelineID = pipeline
	rf.Output = out
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		Environ:       withProxy([]string{"DOCKER_HOST=" + e2eEndpoint()}),
		GitLabVersion: pinnedVersion,
	}
	// reg.auth and reg.ratelimit resolve Docker Hub names, which the package's name guard forbids
	res, err := app.Run(t.Context(), opts, app.CheckFlags{Pull: pullNever, SkipChecks: []string{"reg.auth", "reg.ratelimit"}}, rf, nil, unaskedMaster(t, opts), emitter(&recorder{}))

	return e2eRun{res: res, err: err, output: out.String(), pipeline: pipeline, root: root}
}

const pullNever = config.Pull("never")

func leftContainers(t *testing.T, pipeline int) []string {
	t.Helper()

	out, err := e2eDocker(t, "ps", "-a", "-q",
		"--filter", "label=io.glci.managed=true",
		"--filter", "label=io.glci.pipeline="+strconv.Itoa(pipeline))
	if err != nil {
		t.Fatalf("docker ps: %v: %s", err, out)
	}
	if out == "" {
		return nil
	}

	return strings.Fields(out)
}

func markerOrder(t *testing.T, output string, markers ...string) {
	t.Helper()

	at := -1
	for _, m := range markers {
		i := strings.Index(output, m)
		if i < 0 {
			t.Fatalf("output has no %q:\n%s", m, output)
		}
		if i <= at {
			t.Errorf("%q is at %d, not after the previous marker (%d): the stages ran out of order\n%s", m, i, at, output)
		}
		at = i
	}
}

const e2eThreeStages = `stages: [build, test, deploy]
default:
  image: alpine:3
build:
  stage: build
  script: [echo zzz-ran-build]
test:
  stage: test
  script: [echo zzz-ran-test]
deploy:
  stage: deploy
  script: [echo zzz-ran-deploy]
`

func TestE2ERunThreeStagesInOrder(t *testing.T) {
	got := runE2E(t, e2eThreeStages, app.RunFlags{})
	if got.err != nil {
		t.Fatalf("Run err = %v, want nil\noutput:\n%s", got.err, got.output)
	}
	if got.res.FailedJobs != 0 {
		t.Errorf("FailedJobs = %d, want 0\noutput:\n%s", got.res.FailedJobs, got.output)
	}
	markerOrder(t, got.output, "zzz-ran-build", "zzz-ran-test", "zzz-ran-deploy")
	if left := leftContainers(t, got.pipeline); len(left) != 0 {
		t.Errorf("containers left behind for pipeline %d: %q", got.pipeline, left)
	}
}

const e2eExit3 = `stages: [build, test]
default:
  image: alpine:3
build:
  stage: build
  script:
    - echo zzz-before-exit
    - exit 3
test:
  stage: test
  script: [echo zzz-ran-test]
`

func TestE2EAScriptThatExits3FailsTheJobAndSkipsTheNextStage(t *testing.T) {
	got := runE2E(t, e2eExit3, app.RunFlags{})
	if got.err != nil {
		t.Fatalf("Run err = %v, want nil: a failed script is the job's failure, not the environment's\noutput:\n%s", got.err, got.output)
	}
	if got.res.FailedJobs != 1 {
		t.Errorf("FailedJobs = %d, want 1\noutput:\n%s", got.res.FailedJobs, got.output)
	}
	if !strings.Contains(got.output, "zzz-before-exit") {
		t.Errorf("output lacks the line before exit 3:\n%s", got.output)
	}
	if strings.Contains(got.output, "zzz-ran-test") {
		t.Errorf("the test stage ran after a failed build stage (on_success):\n%s", got.output)
	}
	if left := leftContainers(t, got.pipeline); len(left) != 0 {
		t.Errorf("containers left behind for pipeline %d: %q", got.pipeline, left)
	}
}

const e2eIsolation = `stages: [one, two]
default:
  image: alpine:3
writer:
  stage: one
  script:
    - echo zzz > zzz-isolation.txt
    - echo zzz-wrote
reader:
  stage: two
  dependencies: []
  script:
    - if [ -e zzz-isolation.txt ]; then echo zzz-$(echo seen)-it; else echo zzz-$(echo unseen)-it; fi
`

func TestE2EIsolatedWorkspaceHidesTheFileOfAnEarlierStage(t *testing.T) {
	isolated := runE2E(t, e2eIsolation, app.RunFlags{Workspace: exec.WorkspaceIsolated})
	if isolated.err != nil || isolated.res.FailedJobs != 0 {
		t.Fatalf("isolated: err = %v, FailedJobs = %d, want nil and 0\noutput:\n%s", isolated.err, isolated.res.FailedJobs, isolated.output)
	}
	if !strings.Contains(isolated.output, "zzz-wrote") {
		t.Fatalf("isolated: the writer did not run, so the reader proves nothing:\n%s", isolated.output)
	}
	if !strings.Contains(isolated.output, "zzz-unseen-it") || strings.Contains(isolated.output, "zzz-seen-it") {
		t.Errorf("isolated: the reader saw the file of the writer:\n%s", isolated.output)
	}
	if left := leftContainers(t, isolated.pipeline); len(left) != 0 {
		t.Errorf("isolated: containers left behind for pipeline %d: %q", isolated.pipeline, left)
	}

	shared := runE2E(t, e2eIsolation, app.RunFlags{Workspace: exec.WorkspaceShared})
	if shared.err != nil || shared.res.FailedJobs != 0 {
		t.Fatalf("shared control: err = %v, FailedJobs = %d, want nil and 0\noutput:\n%s", shared.err, shared.res.FailedJobs, shared.output)
	}
	if !strings.Contains(shared.output, "zzz-seen-it") {
		t.Errorf("shared control: the reader did not see the file, so the isolated case above proves nothing about the mode:\n%s", shared.output)
	}
}

func TestE2ELeftContainersSeesAContainerOfThePipeline(t *testing.T) {
	requireDaemon(t)

	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000
	id, err := e2eDocker(t, "create",
		"--label", "io.glci.managed=true",
		"--label", "io.glci.pipeline="+strconv.Itoa(pipeline),
		e2eImage, "true")
	if err != nil {
		t.Fatalf("docker create: %v: %s", err, id)
	}
	t.Cleanup(func() { _, _ = e2eDocker(t, "rm", "-f", id) })

	left := leftContainers(t, pipeline)
	if len(left) != 1 || !strings.HasPrefix(id, left[0]) {
		t.Errorf("leftContainers(%d) = %q, want the container %q just created: the filter of the cleanup assertions is blind otherwise", pipeline, left, id)
	}
	if other := leftContainers(t, pipeline+1); len(other) != 0 {
		t.Errorf("leftContainers(%d) = %q, want none: the filter must not match another pipeline", pipeline+1, other)
	}
}
