//go:build docker

package app_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/exec"
)

const e2eAsideJob = `aside:
  image: alpine:3
  variables:
    GIT_STRATEGY: %s
  script:
    - test ! -e d
    - echo "zzz-fresh-workspace"
`

func TestE2ERunSetsASideARootOwnedWorkspaceRemainder(t *testing.T) {
	requireLinuxDaemonOnLinuxHost(t)
	if os.Geteuid() == 0 {
		t.Skip("host user is root: the remainder would be removable, the check proves nothing")
	}

	for _, strategy := range []string{"clone", "empty"} {
		t.Run(strategy, func(t *testing.T) {
			root := e2eRepoFiles(t, map[string]string{".gitlab-ci.yml": strings.Replace(e2eAsideJob, "%s", strategy, 1)})
			builds := filepath.Join(root, ".glci", "builds")
			pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000
			jobDir := filepath.Join(builds, strconv.Itoa(pipeline), exec.JobDirName("aside"))
			if err := os.MkdirAll(jobDir, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if out, err := e2eDocker(t, "run", "--rm", "-v", builds+":/b", e2eImage, "chmod", "-R", "a+rwX", "/b"); err != nil {
					t.Errorf("returning .glci/builds to the host user: %v: %s", err, out)
				}
			})
			if out, err := e2eDocker(t, "run", "--rm", "-v", jobDir+":/w", e2eImage, "sh", "-c", "mkdir /w/d && touch /w/d/f && chown -R 0:0 /w && chmod 777 /w"); err != nil {
				t.Fatalf("creating the root-owned remainder: %v: %s", err, out)
			}
			if err := os.RemoveAll(filepath.Join(jobDir, "d")); err == nil {
				t.Fatalf("control: the host user removed the remainder, the fixture proves nothing")
			}

			got := runE2EFilesIn(t, root, pipeline, app.RunFlags{Workspace: exec.WorkspaceIsolated})
			if got.err != nil || got.res.FailedJobs != 0 {
				t.Fatalf("err = %v, FailedJobs = %d, want nil and 0\noutput:\n%s\nwarnings: %s", got.err, got.res.FailedJobs, got.output, got.res.Warnings.Error())
			}
			if !strings.Contains(got.output, "zzz-fresh-workspace") {
				t.Errorf("the job did not run on a fresh workspace:\n%s", got.output)
			}
			warnings := got.res.Warnings.Error()
			if !strings.Contains(warnings, "could not remove the old workspace: ") || !strings.Contains(warnings, "moved it aside to ") || !strings.Contains(warnings, ".aside-") {
				t.Errorf("no warning about the set-aside workspace:\n%s", warnings)
			}
			asides, err := filepath.Glob(filepath.Join(builds, strconv.Itoa(pipeline), exec.JobDirName("aside")+".aside-*"))
			if err != nil || len(asides) != 1 {
				t.Fatalf("set-aside directories %v (%v), want 1", asides, err)
			}
			if _, err := os.Lstat(filepath.Join(asides[0], "d", "f")); err != nil {
				t.Errorf("the remainder is not under %s: %v", asides[0], err)
			}

			cleaned := app.Clean(t.Context(), "clean", app.CleanOptions{Root: root}, emitter(&recorder{}))
			if cleaned.Failed != 1 || cleaned.Err == nil || !strings.Contains(cleaned.Err.Error(), "sudo rm -rf '") {
				t.Errorf("Clean: %d failures, error %v; want 1 failure whose message names `sudo rm -rf '<path>'`", cleaned.Failed, cleaned.Err)
			}
		})
	}
}

func runE2EFilesIn(t *testing.T, root string, pipeline int, rf app.RunFlags) e2eRun {
	t.Helper()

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
	res, err := app.Run(t.Context(), opts, app.CheckFlags{Pull: pullNever, SkipChecks: []string{"reg.auth", "reg.ratelimit"}}, rf, nil, unaskedMaster(t, opts), emitter(&recorder{}))

	return e2eRun{res: res, err: err, output: out.String(), pipeline: pipeline, root: root}
}
