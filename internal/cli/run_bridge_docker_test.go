//go:build docker

package cli_test

import (
	"strconv"
	"testing"
	"time"
)

func TestE2ERunStartsTheJobsAfterATriggerJobWithStrategyDepend(t *testing.T) {
	t.Parallel()
	requireRealDaemon(t)

	const config = "stages: [one, two]\ndefault:\n  image: alpine:3\n" +
		"down:\n  stage: one\n  trigger:\n    include: child.yml\n    strategy: depend\n" +
		"after-stage:\n  stage: two\n  script:\n    - echo zzz-after-stage\n" +
		"after-needs:\n  stage: two\n  needs: [down]\n  script:\n    - echo zzz-after-needs\n"
	root := e2eGitRepo(t, config)
	writeTree(t, root, map[string]string{"child.yml": "a:\n  script: [x]\n"})
	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000 + 11
	got := runCLI(t, []string{
		"run", "-C", root, "--source", "push", "--ref", "main",
		"--docker-host", e2eEndpoint(), "--pull", "never",
		"--skip-checks", "reg.auth,reg.ratelimit",
		"--pipeline-id", strconv.Itoa(pipeline), "--output", "json",
	})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	status := map[string]string{}
	started := map[string]bool{}
	for _, ev := range streamedEvents(t, got.stdout) {
		switch ev.Event {
		case "job_started":
			started[ev.Data.Name] = true
		case "job_finished":
			status[ev.Data.Name] = ev.Data.Status
		}
	}
	want := map[string]string{"down": "resolved_not_run", "after-stage": "success", "after-needs": "success"}
	for name, w := range want {
		if status[name] != w {
			t.Errorf("job_finished status of %s = %q, want %q", name, status[name], w)
		}
	}
	if started["down"] {
		t.Errorf("job_started for the trigger job: it starts no container")
	}
	for _, name := range []string{"after-stage", "after-needs"} {
		if !started[name] {
			t.Errorf("no job_started for %s: the trigger job must not block it", name)
		}
	}
}
