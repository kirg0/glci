//go:build docker

package cli_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/events"
)

func TestE2ERunUnderTheScreenWritesNoJobConsoleToStderrButTheLogReachesTheStream(t *testing.T) {
	t.Parallel()
	requireRealDaemon(t)

	const config = "stages: [one]\ndefault:\n  image: alpine:3\nok:\n  stage: one\n  script:\n    - echo zzz-$(echo container)-output\n"
	args := func(pipeline int, extra ...string) []string {
		return append([]string{
			"run", "-C", e2eGitRepo(t, config), "--source", "push", "--ref", "main",
			"--docker-host", e2eEndpoint(), "--pull", "never",
			"--skip-checks", "reg.auth,reg.ratelimit",
			"--pipeline-id", strconv.Itoa(pipeline),
		}, extra...)
	}
	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000 + 11

	control := runCLI(t, args(pipeline, "--output", "plain"))
	if control.code != 0 || !strings.Contains(control.stderr, "zzz-container-output") {
		t.Fatalf("control with --output plain: exit code %d, the marker in stderr = %t\nstderr: %s",
			control.code, strings.Contains(control.stderr, "zzz-container-output"), control.stderr)
	}

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, args(pipeline+1), true, rec.run)
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if strings.Contains(got.stdout+got.stderr, "zzz-container-output") {
		t.Errorf("why: ADR-0324 D4 under the screen the job console is not written\nstdout: %q\nstderr: %q", got.stdout, got.stderr)
	}
	logged := false
	for _, ev := range rec.got {
		if l, ok := ev.Data.(events.JobLog); ok && strings.Contains(l.Text, "zzz-container-output") {
			logged = true
		}
	}
	if !logged {
		t.Errorf("why: ADR-0324 D4 job_log still carries the output to the screen\nevent kinds: %v", recordedKinds(rec))
	}
}
