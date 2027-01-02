//go:build docker

package app_test

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/app"
)

const (
	lfsWarning = `job "zzz": --offline skips the git lfs smudge filter: files tracked by git lfs stay pointer files in the workspace`
	lfsJob     = "default:\n  image: alpine:3\nzzz:\n  script: [echo zzz-ran]\n"
)

func lfsRepo(t *testing.T, attributes string) string {
	t.Helper()

	root := e2eRepo(t, lfsJob)
	if err := os.WriteFile(filepath.Join(root, "data.bin"), []byte("zzz pointer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if attributes != "" {
		if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte(attributes), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "zzz tracked data"}} {
		cmd := osexec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}

	return root
}

func TestE2EOfflineRunWarnsOnceWhereGitLFSFilesStayPointers(t *testing.T) {
	tests := []struct {
		name       string
		attributes string
		offline    bool
		want       int
		why        string
	}{
		{"offline over an lfs attribute", "*.bin filter=lfs diff=lfs merge=lfs -text\n", true, 1, "docs/adr/0372 D5: one warning when pointer files are left"},
		{"offline without attributes", "", true, 0, "control: nothing tracked by lfs, nothing to warn about"},
		{"online over an lfs attribute", "*.bin filter=lfs diff=lfs merge=lfs -text\n", false, 0, "control: the same repository online warns nothing, so the warning is the flag's"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requireDaemon(t)
			root := lfsRepo(t, tt.attributes)
			opts := app.LintOptions{
				File:          ".gitlab-ci.yml",
				Root:          root,
				ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
				Environ:       withProxy([]string{"DOCKER_HOST=" + e2eEndpoint()}),
				GitLabVersion: pinnedVersion,
				Offline:       tt.offline,
			}
			out := &e2eOutput{}
			rf := app.RunFlags{PipelineID: int(time.Now().UnixNano()%900_000_000) + 1_000_000, Output: out}

			res, err := app.Run(t.Context(), opts, app.CheckFlags{Pull: pullNever, SkipChecks: []string{"reg.auth", "reg.ratelimit"}}, rf, nil, unaskedMaster(t, opts), emitter(&recorder{}))

			if err != nil || res.FailedJobs != 0 {
				t.Fatalf("Run = %v, failed jobs %d, want a passing run\noutput:\n%s", err, res.FailedJobs, out.String())
			}
			if !strings.Contains(out.String(), "zzz-ran") {
				t.Fatalf("output lacks the job's marker, so the run did not reach the script:\n%s", out.String())
			}
			var got int
			for _, w := range res.Warnings.Errs {
				if w.Msg == lfsWarning {
					got++
				}
			}
			if got != tt.want {
				t.Errorf("warnings holding %q = %d, want %d (%s)\nwarnings: %v\noutput:\n%s", lfsWarning, got, tt.want, tt.why, res.Warnings.Error(), out.String())
			}
		})
	}
}
