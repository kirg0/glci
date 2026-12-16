package cli_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const duplicatePipelinesConfig = "job:\n  script: [make]\n  rules:\n    - when: always\n"

const duplicatePipelinesWant = "jobs:job may allow multiple pipelines to run for a single action due to `rules:when` clause with no `workflow:rules` - " +
	"read more: https://docs.gitlab.com/ee/ci/jobs/job_troubleshooting.html#job-may-allow-multiple-pipelines-to-run-for-a-single-action-warning"

type streamedError struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
	Pos      struct {
		Line int `json:"line"`
	} `json:"pos"`
}

func streamedErrors(t *testing.T, stream string) []streamedError {
	t.Helper()

	var out []streamedError
	for _, ev := range eventsOf(t, stream) {
		if ev.Event != "error" {
			continue
		}
		var e streamedError
		if err := json.Unmarshal(ev.Data, &e); err != nil {
			t.Fatalf("data of error does not parse: %v\n%s", err, ev.Data)
		}
		out = append(out, e)
	}

	return out
}

func TestLintReportsTheDuplicatePipelinesWarning(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, duplicatePipelinesConfig)

	got := runCLI(t, []string{"lint", "-f", path, "--output", "json"})
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0: a warning leaves the code alone\nstderr: %s", got.code, got.stderr)
	}
	want := []streamedError{{Code: "cfg.duplicatepipelines", Message: duplicatePipelinesWant, Severity: "warn"}}
	want[0].Pos.Line = 4
	if diff := cmp.Diff(want, streamedErrors(t, got.stdout)); diff != "" {
		t.Errorf("error events (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]int{"errors": 0, "warnings": 1}, finishedCounters(t, got.stdout)); diff != "" {
		t.Errorf("pipeline_finished counters (-want +got):\n%s", diff)
	}
}

func TestLintOfAWorkflowWithRulesIsSilentOnDuplicatePipelines(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, "workflow:\n  rules:\n    - when: always\n"+duplicatePipelinesConfig)

	got := runCLI(t, []string{"lint", "-f", path, "--output", "json"})
	if diff := cmp.Diff([]streamedError(nil), streamedErrors(t, got.stdout)); diff != "" {
		t.Errorf("error events, control of the test above (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]int{"errors": 0, "warnings": 0}, finishedCounters(t, got.stdout)); diff != "" {
		t.Errorf("pipeline_finished counters (-want +got):\n%s", diff)
	}
}

func TestCheckReportsTheDuplicatePipelinesWarningAndFailsOnWarn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		extra []string
		want  map[string]string
		code  int
	}{
		{name: "under the default threshold", want: map[string]string{"cfg.duplicatepipelines": "fail"}, code: 0},
		{name: "under --fail-on warn", extra: []string{"--fail-on", "warn"}, want: map[string]string{"cfg.duplicatepipelines": "fail"}, code: 4},
		{name: "skipped by id", extra: []string{"--skip-checks", "cfg.duplicatepipelines", "--fail-on", "warn"}, want: map[string]string{"cfg.duplicatepipelines": "skip/user_skipped"}, code: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": duplicatePipelinesConfig})
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			if got.code != tc.code {
				t.Errorf("exit code = %d, want %d\nstderr: %s", got.code, tc.code, got.stderr)
			}
			byID := checksByID(t, streamedChecks(t, got.stdout))
			gotV := map[string]string{}
			for id := range tc.want {
				gotV[id] = byID[id].verdict()
			}
			if diff := cmp.Diff(tc.want, gotV); diff != "" {
				t.Errorf("verdicts (-want +got):\n%s", diff)
			}
			if c := byID["cfg.duplicatepipelines"]; c.Severity != "warn" || c.Group != "B" {
				t.Errorf("cfg.duplicatepipelines is %s in group %q, want warn in group B", c.Severity, c.Group)
			}
		})
	}
}

func TestSkipChecksDoesNotRemoveTheLintEvent(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, duplicatePipelinesConfig)

	got := runCLI(t, []string{"lint", "-f", path, "--output", "json", "--skip-checks", "cfg.duplicatepipelines"})
	if len(streamedErrors(t, got.stdout)) != 1 {
		t.Errorf("lint under --skip-checks holds %d error events, want 1: the flag skips check rows, not resolver diagnostics\n%s", len(streamedErrors(t, got.stdout)), got.stdout)
	}
}
