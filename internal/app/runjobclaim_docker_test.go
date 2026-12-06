//go:build docker

package app_test

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	osexec "os/exec"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/exec"
)

func requireLinuxDaemonOnLinuxHost(t *testing.T) {
	t.Helper()

	if runtime.GOOS != "linux" {
		t.Skipf("GOOS %s: the workspace claim runs on Linux hosts only; the Linux CI job makes this test obligatory", runtime.GOOS)
	}
	requireDaemon(t)
	out, err := e2eDocker(t, "info", "--format", "{{.OSType}}")
	if err != nil || out != "linux" {
		t.Skipf("daemon OS = %q (%v): the claim runs against Linux daemons only", out, err)
	}
}

const e2eClaimed = `claimed:
  image: alpine:3
  script:
    - echo "zzz-dir-$(stat -c '%u %a' "$CI_PROJECT_DIR")"
    - echo "zzz-file-$(stat -c %a .gitlab-ci.yml)"
    - test "$(stat -c '%u %a' "$CI_PROJECT_DIR")" = "0 777"
    - test "$(stat -c %a .gitlab-ci.yml)" = 666
`

func TestE2EClaimHandsTheWorkspaceToTheJob(t *testing.T) {
	requireLinuxDaemonOnLinuxHost(t)

	got := runE2E(t, e2eClaimed, app.RunFlags{Workspace: exec.WorkspaceIsolated})
	if got.err != nil || got.res.FailedJobs != 0 {
		t.Fatalf("isolated: err = %v, FailedJobs = %d, want nil and 0\noutput:\n%s", got.err, got.res.FailedJobs, got.output)
	}
	for _, want := range []string{"zzz-dir-0 777", "zzz-file-666"} {
		if !strings.Contains(got.output, want) {
			t.Errorf("isolated: output lacks %q:\n%s", want, got.output)
		}
	}

	control := runE2E(t, e2eClaimed, app.RunFlags{Workspace: exec.WorkspaceShared})
	if control.err != nil || control.res.FailedJobs != 1 {
		t.Errorf("shared control: err = %v, FailedJobs = %d, want nil and 1: the repository itself must not be claimed\noutput:\n%s", control.err, control.res.FailedJobs, control.output)
	}
	if strings.Contains(control.output, "zzz-dir-0 777") || strings.Contains(control.output, "zzz-file-666") {
		t.Errorf("shared control: the claimed values appear, the check proves nothing:\n%s", control.output)
	}
}

const e2eNonRootUser = `writer:
  image:
    name: alpine:3
    docker:
      user: "1000:1000"
  script:
    - echo "zzz-uid-$(id -u)"
    - echo zzz > sub/new.txt
    - echo zzz-wrote
`

func TestE2ENonRootJobUserWritesIntoAnExistingSubdirectory(t *testing.T) {
	requireLinuxDaemonOnLinuxHost(t)

	files := map[string]string{".gitlab-ci.yml": e2eNonRootUser, "sub/keep.txt": "zzz\n"}
	got := runE2EFiles(t, files, app.RunFlags{Workspace: exec.WorkspaceIsolated})
	if got.err != nil || got.res.FailedJobs != 0 {
		t.Fatalf("isolated: err = %v, FailedJobs = %d, want nil and 0\noutput:\n%s", got.err, got.res.FailedJobs, got.output)
	}
	for _, want := range []string{"zzz-uid-1000", "zzz-wrote"} {
		if !strings.Contains(got.output, want) {
			t.Errorf("isolated: output lacks %q:\n%s", want, got.output)
		}
	}

	if os.Geteuid() == 1000 {
		t.Log("host euid is 1000: the shared control would write into its own directory, so it is not run")

		return
	}
	control := runE2EFiles(t, files, app.RunFlags{Workspace: exec.WorkspaceShared})
	if control.err != nil || control.res.FailedJobs != 1 {
		t.Errorf("shared control: err = %v, FailedJobs = %d, want nil and 1: without the claim the directory is not writable by 1000\noutput:\n%s", control.err, control.res.FailedJobs, control.output)
	}
}

const e2eRootWrites = `writer:
  image: alpine:3
  script:
    - umask 077
    - mkdir -p out/sub
    - echo zzz > out/sub/root-made.txt
    - echo "zzz-owner-$(stat -c %u out/sub/root-made.txt)"
`

func TestE2EWorkspaceTreeBelongsToTheHostUserAfterTheRun(t *testing.T) {
	requireLinuxDaemonOnLinuxHost(t)
	if os.Geteuid() == 0 {
		t.Skip("host user is root: every file already belongs to it, the check proves nothing")
	}

	got := runE2E(t, e2eRootWrites, app.RunFlags{Workspace: exec.WorkspaceIsolated})
	if got.err != nil || got.res.FailedJobs != 0 {
		t.Fatalf("err = %v, FailedJobs = %d, want nil and 0\noutput:\n%s", got.err, got.res.FailedJobs, got.output)
	}
	if !strings.Contains(got.output, "zzz-owner-0") {
		t.Fatalf("control: the job did not create a root-owned file, the check below proves nothing:\n%s", got.output)
	}

	store := got.root + "/.glci"
	if _, err := os.Stat(store); err != nil {
		t.Fatalf("no workspace store at %s: %v", store, err)
	}
	out, err := osexec.Command("find", store, "!", "-uid", strconv.Itoa(os.Geteuid()), "-print").CombinedOutput()
	if err != nil {
		t.Fatalf("find: %v: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("entries not owned by uid %d after the run:\n%s", os.Geteuid(), out)
	}
	if left := leftContainers(t, got.pipeline); len(left) != 0 {
		t.Errorf("containers left behind for pipeline %d: %q", got.pipeline, left)
	}
}
