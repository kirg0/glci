package cli_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const runExcludedConfig = "stages: [build]\nbuild:\n  stage: build\n  script: [make]\n  when: manual\nexcl:\n  stage: build\n  script: [make]\n  rules:\n    - if: $CI_COMMIT_BRANCH == \"zzz\"\n"

func runArgs(dir string, extra ...string) []string {
	return slices.Concat([]string{"run", "-C", dir}, listProfile, extra)
}

func TestRunOfAJobThatCannotStartStopsOnTheEnvironment(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, runArgs(dir, "--output", "json"))

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want nothing: under --output json the error rides the stream", got.stderr)
	}
	if want := []string{"job \"compile\": " + jobStartRefusal}; !slices.Equal(errorMessages(t, got.stdout), want) {
		t.Errorf("error events = %q, want %q", errorMessages(t, got.stdout), want)
	}
	plain := runCLI(t, runArgs(dir))
	if want := "glci: job \"compile\": " + jobStartRefusal + "\n"; plain.code != 3 || plain.stderr != want {
		t.Errorf("without --output json: code %d, stderr %q, want 3 and %q", plain.code, plain.stderr, want)
	}
	want := []string{"run_started", "pipeline_resolved", "checks_planned", "check_result", "checks_finished", "jobs_selected", "error", "pipeline_finished"}
	if jobRefusalEmitsJobEvents {
		want = slices.Insert(want, slices.Index(want, "error"), "job_started", "job_finished")
	}
	if diff := cmp.Diff(want, eventKinds(t, got.stdout)); diff != "" {
		t.Errorf("events of the stream (-want +got):\n%s", diff)
	}

	control := runCLI(t, runArgs(treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig}), "--output", "json"))
	if control.code != 0 || control.stderr != "" {
		t.Fatalf("control run of jobs that need no runner: code %d, stderr %q, want 0 and nothing", control.code, control.stderr)
	}
	wantControl := []string{"run_started", "pipeline_resolved", "checks_planned", "check_result", "checks_finished", "jobs_selected", "pipeline_finished"}
	if diff := cmp.Diff(wantControl, eventKinds(t, control.stdout)); diff != "" {
		t.Errorf("events of the stream of a run that starts nothing (-want +got):\n%s", diff)
	}
}

func TestRunNamesThatAreNoJobsExitWithCode3AndStartNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		args   func(dir string) []string
		stderr string
	}{
		{
			name:   "a word that could have been a command",
			config: manualConfig,
			args: func(dir string) []string {
				return slices.Concat([]string{"nosuchcommand", "-C", dir}, listProfile, []string{"--gitlab-version", pinnedVersion})
			},
			stderr: "glci: job \"nosuchcommand\" is not in the pipeline\n",
		},
		{
			name:   "a name after run",
			config: manualConfig,
			args:   func(dir string) []string { return runArgs(dir, "nosuch") },
			stderr: "glci: job \"nosuch\" is not in the pipeline\n",
		},
		{
			name:   "a missing name beside a job that exists and one excluded by rules",
			config: runExcludedConfig,
			args:   func(dir string) []string { return runArgs(dir, "build", "nosuch", "excl") },
			stderr: "glci: jobs \"nosuch\", \"excl\" (excluded by rules) are not in the pipeline\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.config})
			got := runCLI(t, tc.args(dir))
			if got.code != 3 || got.stderr != tc.stderr {
				t.Errorf("code %d, stderr %q; want 3 and %q", got.code, got.stderr, tc.stderr)
			}

			control := runCLI(t, runArgs(dir, "build"))
			if control.code != 0 || control.stderr != "" {
				t.Errorf("control run of a job that exists: code %d, stderr %q, want 0 and nothing", control.code, control.stderr)
			}
		})
	}
}

func TestRunStreamPutsTheMissingNameAfterChecksFinished(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig})
	got := runCLI(t, runArgs(dir, "nosuch", "--output", "json"))

	want := []string{"run_started", "pipeline_resolved", "checks_planned", "check_result", "checks_finished", "error", "pipeline_finished"}
	if diff := cmp.Diff(want, eventKinds(t, got.stdout)); diff != "" {
		t.Errorf("events of the stream (-want +got):\n%s", diff)
	}
}

func TestRunConcurrencyBelowOneIsAUsageError(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig})
	for _, tc := range []struct{ value, stderr string }{
		{"0", "glci: flag --concurrency must be at least 1, got 0\n"},
		{"-1", "glci: flag --concurrency must be at least 1, got -1\n"},
	} {
		got := runCLI(t, runArgs(dir, "--concurrency", tc.value))
		if got.code != 3 || got.stderr != tc.stderr || got.stdout != "" {
			t.Errorf("--concurrency %s: code %d, stderr %q, stdout %q; want 3, %q and nothing on stdout", tc.value, got.code, got.stderr, got.stdout, tc.stderr)
		}
	}

	for _, ok := range []string{"1", "2"} {
		if got := runCLI(t, runArgs(dir, "--concurrency", ok)); got.code != 0 {
			t.Errorf("control --concurrency %s: code %d, stderr %q, want 0", ok, got.code, got.stderr)
		}
	}
	if got := runCLI(t, runArgs(dir, "--no-delay")); got.code != 0 {
		t.Errorf("control --no-delay: code %d, stderr %q, want 0", got.code, got.stderr)
	}
}

func TestRunWorkspaceAndPipelineFlagsTakeOnlyTheirValues(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig})
	tests := []struct {
		name   string
		args   []string
		code   int
		stderr string
		why    string
	}{
		{"workspace isolated", []string{"--workspace", "isolated"}, 0, "", "SPEC §4.2 value of --workspace"},
		{"workspace shared", []string{"--workspace", "shared", "--concurrency", "1"}, 0, "", "SPEC §4.2 value of --workspace; one worker is what shared allows"},
		{"workspace shared with more workers", []string{"--workspace", "shared", "--concurrency", "4"}, 0, "glci: --workspace shared forces --concurrency 1, requested 4\n", "the clamp is a warning on stderr, not a refusal"},
		{"workspace unknown", []string{"--workspace", "zzz"}, 3, "glci: --workspace: unknown value \"zzz\", expected \"isolated\" or \"shared\"\n", "a bad value is a usage error, as --concurrency below one is"},
		{"workspace empty", []string{"--workspace", ""}, 3, "glci: --workspace: unknown value \"\", expected \"isolated\" or \"shared\"\n", "an explicit empty value is not the default"},
		{"source head", []string{"--workspace-source", "head"}, 0, "", "SPEC §4.2 value of --workspace-source"},
		{"source worktree", []string{"--workspace-source", "worktree"}, 0, "", "SPEC §4.2 value of --workspace-source"},
		{"source unknown", []string{"--workspace-source", "zzz"}, 3, "glci: --workspace-source: unknown value \"zzz\", expected \"head\" or \"worktree\"\n", "a bad value is a usage error"},
		{"pipeline id one", []string{"--pipeline-id", "1"}, 0, "", "the smallest id the counter gives"},
		{"pipeline id large", []string{"--pipeline-id", "123456"}, 0, "", "any positive id"},
		{"pipeline id zero", []string{"--pipeline-id", "0"}, 3, "glci: flag --pipeline-id must be at least 1, got 0\n", "0 is the unset default, so an explicit 0 is refused"},
		{"pipeline id negative", []string{"--pipeline-id", "-4"}, 3, "glci: flag --pipeline-id must be at least 1, got -4\n", "CI_PIPELINE_ID is positive"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, runArgs(dir, tc.args...))
			if got.code != tc.code || got.stderr != tc.stderr || got.stdout != "" && tc.code != 0 {
				t.Errorf("%v: code %d, stderr %q, stdout %q; want %d, %q (%s)", tc.args, got.code, got.stderr, got.stdout, tc.code, tc.stderr, tc.why)
			}
		})
	}
}

func TestRunOnlyFlagsAreRefusedByOtherCommands(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig})
	commands := [][]string{
		{"lint", "-C", dir, "--no-git"},
		slices.Concat([]string{"list", "-C", dir}, listProfile),
		slices.Concat([]string{"tree", "-C", dir}, listProfile),
		slices.Concat([]string{"check", "-C", dir}, listProfile),
		{"dump", "-C", dir, "--no-git"},
	}
	for _, flag := range []struct {
		args   []string
		stderr string
	}{
		{[]string{"--concurrency", "2"}, "glci: flag --concurrency is not implemented in this release\n"},
		{[]string{"--no-delay"}, "glci: flag --no-delay is not implemented in this release\n"},
	} {
		for _, command := range commands {
			args := slices.Concat(command, flag.args)
			got := runCLI(t, args)
			if got.code != 3 || got.stderr != flag.stderr || got.stdout != "" {
				t.Errorf("%v: code %d, stderr %q, stdout %q; want 3, %q and nothing on stdout", args[:1], got.code, got.stderr, got.stdout, flag.stderr)
			}
		}
	}
}

func errorMessages(t *testing.T, stream string) []string {
	t.Helper()

	var out []string
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Message string `json:"message"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		if ev.Event == "error" {
			out = append(out, ev.Data.Message)
		}
	}

	return out
}
