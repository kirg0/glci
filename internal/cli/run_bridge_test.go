package cli_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type streamedEvent struct {
	Event string `json:"event"`
	Data  struct {
		Name     string `json:"name"`
		Status   string `json:"status"`
		ExitCode *int   `json:"exit_code"`
		Duration *int   `json:"duration_ms"`
	} `json:"data"`
}

func streamedEvents(t *testing.T, stream string) []streamedEvent {
	t.Helper()

	var out []streamedEvent
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev streamedEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		out = append(out, ev)
	}

	return out
}

func TestRunResolvesATriggerJobAndRunsNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		why    string
	}{
		{"local child", "down:\n  trigger:\n    include: child.yml\n", "SPEC 13.4: the trigger job ends resolved, not run"},
		{"strategy depend", "down:\n  trigger:\n    include: child.yml\n    strategy: depend\n", "SPEC 13.4: strategy depend waits for nothing"},
		{"multi-project", "down:\n  trigger: zzz-group/zzz-project\n", "trigger:project is a reference only"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.config, "child.yml": "a:\n  script: [x]\n"})
			got := runCLI(t, runArgs(dir, "--output", "json", "--skip-checks", "reg.auth,reg.ratelimit"))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s\nstdout: %s", got.code, got.stderr, got.stdout)
			}

			var finished []streamedEvent
			for _, ev := range streamedEvents(t, got.stdout) {
				switch ev.Event {
				case "job_started":
					t.Errorf("job_started for %q: a trigger job starts no container (%s)", ev.Data.Name, tc.why)
				case "job_finished":
					finished = append(finished, ev)
				}
			}
			if len(finished) != 1 {
				t.Fatalf("job_finished events = %d, want 1 (%s)", len(finished), tc.why)
			}
			f := finished[0]
			if f.Data.Name != "down" || f.Data.Status != "resolved_not_run" {
				t.Errorf("job_finished = %q %q, want down resolved_not_run (%s)", f.Data.Name, f.Data.Status, tc.why)
			}
			if f.Data.ExitCode == nil || *f.Data.ExitCode != 0 || f.Data.Duration == nil || *f.Data.Duration != 0 {
				t.Errorf("job_finished exit_code %v, duration_ms %v, want 0 and 0", f.Data.ExitCode, f.Data.Duration)
			}
			last := streamedEvents(t, got.stdout)
			if end := last[len(last)-1]; end.Event != "pipeline_finished" || end.Data.Status != "success" {
				t.Errorf("last event = %s %q, want pipeline_finished success", end.Event, end.Data.Status)
			}
			kinds := eventKinds(t, got.stdout)
			if slices.Contains(kinds, "job_started") {
				t.Errorf("kinds %v hold job_started", kinds)
			}
		})
	}
}

func TestRunRefusesAChildErrorBeforeAnyJob(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{
		".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n",
		"child.yml":      "inner:\n  extends: .zzz-missing\n  script: [x]\n",
	})
	got := runCLI(t, runArgs(dir, "--output", "json", "--skip-checks", "reg.auth,reg.ratelimit"))
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	kinds := eventKinds(t, got.stdout)
	for _, kind := range []string{"job_started", "job_finished"} {
		if slices.Contains(kinds, kind) {
			t.Errorf("kinds %v hold %s: a pipeline with a broken child starts no job", kinds, kind)
		}
	}
	var seen []string
	for _, m := range errorMessages(t, got.stdout) {
		if strings.HasPrefix(m, "jobs:down:trigger:include: inner: ") {
			seen = append(seen, m)
		}
	}
	if len(seen) != 1 {
		t.Errorf("error events of the child = %q, want one", seen)
	}
}
