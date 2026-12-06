package cli_test

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestRunTriggerJobFinishedHasAnEmptyLogAndJSONBriefDropsIt(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n", "child.yml": "a:\n  script: [x]\n"})
	full := runCLI(t, runArgs(dir, "--output", "json", "--skip-checks", "reg.auth,reg.ratelimit"))
	brief := runCLI(t, runArgs(dir, "--output", "json-brief", "--skip-checks", "reg.auth,reg.ratelimit"))
	if full.code != 0 || brief.code != 0 {
		t.Fatalf("exit codes = %d and %d, want 0 and 0\nstderr: %s\nstderr: %s", full.code, brief.code, full.stderr, brief.stderr)
	}

	var data map[string]json.RawMessage
	found := false
	for i, line := range streamLines(full.stdout) {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		if ev.Event == "job_finished" {
			found = true
			if err := json.Unmarshal(ev.Data, &data); err != nil {
				t.Fatalf("job_finished data: %v", err)
			}
		}
	}
	if !found {
		t.Fatalf("the full stream holds no job_finished, so its absence under json-brief proves nothing:\n%s", full.stdout)
	}
	if got, ok := data["log"]; !ok || string(got) != `""` {
		t.Errorf("log of a trigger job = %s (present %t), want an empty string", got, ok)
	}
	if got := string(data["status"]); got != `"resolved_not_run"` {
		t.Errorf("status = %s, want \"resolved_not_run\"", got)
	}

	names := briefEventNames(t, streamLines(brief.stdout))
	if slices.Contains(names, "job_finished") {
		t.Errorf("events under json-brief = %v, want no job_finished of a job that did not run", names)
	}
	if names[0] != "run_started" || names[len(names)-1] != "pipeline_finished" {
		t.Errorf("events under json-brief = %v, want run_started first and pipeline_finished last", names)
	}
}
