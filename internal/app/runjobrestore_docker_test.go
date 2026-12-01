//go:build docker

package app_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/exec"
)

const e2eRestore = `stages: [one, two]
default:
  image: alpine:3
a:
  stage: one
  script:
    - echo zzz-from-a > zzz-restore.txt
  artifacts:
    paths: [zzz-restore.txt]
b:
  stage: two
  script:
    - if [ -e zzz-restore.txt ]; then echo zzz-b-$(echo saw)-it; else echo zzz-b-$(echo missed)-it; fi
c:
  stage: two
  dependencies: []
  script:
    - if [ -e zzz-restore.txt ]; then echo zzz-c-$(echo saw)-it; else echo zzz-c-$(echo missed)-it; fi
d:
  stage: two
  needs: [{job: a, artifacts: false}]
  script:
    - if [ -e zzz-restore.txt ]; then echo zzz-d-$(echo saw)-it; else echo zzz-d-$(echo missed)-it; fi
`

func TestE2EIsolatedRunRestoresArtifactsByDependencies(t *testing.T) {
	got := runE2E(t, e2eRestore, app.RunFlags{Workspace: exec.WorkspaceIsolated})
	if got.err != nil || got.res.FailedJobs != 0 {
		t.Fatalf("err = %v, FailedJobs = %d, want nil and 0\noutput:\n%s", got.err, got.res.FailedJobs, got.output)
	}
	for _, want := range []string{"zzz-b-saw-it", "zzz-c-missed-it", "zzz-d-missed-it"} {
		if !strings.Contains(got.output, want) {
			t.Errorf("output lacks %q:\n%s", want, got.output)
		}
	}
	for _, bad := range []string{"zzz-b-missed-it", "zzz-c-saw-it", "zzz-d-saw-it"} {
		if strings.Contains(got.output, bad) {
			t.Errorf("output has %q:\n%s", bad, got.output)
		}
	}
}
