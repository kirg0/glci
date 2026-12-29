//go:build docker

package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type briefJobEvent struct {
	Event string `json:"event"`
	Data  struct {
		Name   string  `json:"name"`
		Status string  `json:"status"`
		Log    *string `json:"log"`
	} `json:"data"`
}

func briefJobEvents(t *testing.T, stream string) []briefJobEvent {
	t.Helper()

	var out []briefJobEvent
	for i, line := range streamLines(stream) {
		var ev briefJobEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		out = append(out, ev)
	}

	return out
}

func finishedJobs(evs []briefJobEvent) []briefJobEvent {
	return slices.DeleteFunc(slices.Clone(evs), func(ev briefJobEvent) bool { return ev.Event != "job_finished" })
}

var consolePrefix = regexp.MustCompile(`(?m)^\[[^\]\n]+\] `)

func TestE2EBriefRunKeepsTheFailureAndTheLogPathAndNothingElse(t *testing.T) {
	requireRealDaemon(t)

	const config = "stages: [one, two]\ndefault:\n  image: alpine:3\n" +
		"good:\n  stage: one\n  script:\n    - echo zzz-good-out\n" +
		"bad:\n  stage: two\n  script:\n    - echo zzz-bad-out\n    - exit 3\n"
	const pipeline = 7

	control := runCLI(t, []string{
		"run", "-C", e2eGitRepo(t, config), "--source", "push", "--ref", "main",
		"--docker-host", e2eEndpoint(), "--pull", "never", "--skip-checks", "reg.auth,reg.ratelimit",
		"--pipeline-id", "7", "--output", "json",
	})
	if !consolePrefix.MatchString(control.stderr) || !strings.Contains(control.stderr, "zzz-bad-out") {
		t.Fatalf("the control run under --output json writes no console lines, so their absence proves nothing:\n%s", control.stderr)
	}
	controlTypes := map[string]bool{}
	for _, ev := range briefJobEvents(t, control.stdout) {
		controlTypes[ev.Event] = true
	}
	for _, typ := range []string{"job_started", "job_log"} {
		if !controlTypes[typ] {
			t.Fatalf("the control stream holds no %s, so their absence under json-brief proves nothing", typ)
		}
	}

	root := e2eGitRepo(t, config)
	got := e2eRunWith(t, root, pipeline, "--output", "json-brief")
	if got.code != control.code || got.code == 0 {
		t.Errorf("exit code = %d, control = %d, want the same non-zero code of a failed job", got.code, control.code)
	}
	if consolePrefix.MatchString(got.stderr) || strings.Contains(got.stderr, "zzz-bad-out") {
		t.Errorf("stderr carries console lines of a job under json-brief:\n%s", got.stderr)
	}

	evs := briefJobEvents(t, got.stdout)
	for _, ev := range evs {
		switch ev.Event {
		case "job_log", "job_started", "pipeline_resolved", "checks_planned", "check_started", "jobs_selected":
			t.Errorf("stdout carries %s under json-brief", ev.Event)
		}
	}
	finished := finishedJobs(evs)
	if len(finished) != 1 || finished[0].Data.Name != "bad" || finished[0].Data.Status != "failed" {
		t.Fatalf("job_finished events = %+v, want only the failed job bad (the successful job good is dropped)", finished)
	}
	if finished[0].Data.Log == nil || *finished[0].Data.Log != ".glci/logs/7/bad.log" {
		t.Fatalf("log = %v, want .glci/logs/7/bad.log", finished[0].Data.Log)
	}
	text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(*finished[0].Data.Log)))
	if err != nil {
		t.Fatalf("the log named by job_finished is not a file: %v", err)
	}
	if !strings.Contains(string(text), "zzz-bad-out") {
		t.Errorf("the log file holds %q, want the output of the job", text)
	}
	if _, err := os.Stat(filepath.Join(root, ".glci", "logs", "7", "good.log")); err != nil {
		t.Errorf("the log of the successful job is not kept although its event is dropped: %v", err)
	}
}

func TestE2EBriefRunWritesTheAttemptsOfARetryToOneLog(t *testing.T) {
	t.Parallel()
	requireRealDaemon(t)

	const config = "stages: [one]\ndefault:\n  image: alpine:3\n" +
		"flaky:\n  stage: one\n  retry: 1\n  script:\n    - echo zzz-attempt\n    - exit 1\n"
	root := e2eGitRepo(t, config)
	got := e2eRunWith(t, root, e2ePipelineID(310), "--output", "json-brief")

	finished := finishedJobs(briefJobEvents(t, got.stdout))
	if len(finished) != 2 {
		t.Fatalf("job_finished events = %+v, want one per attempt, both failed", finished)
	}
	if finished[0].Data.Log == nil || finished[1].Data.Log == nil || *finished[0].Data.Log != *finished[1].Data.Log {
		t.Fatalf("log of the attempts = %v, %v, want one path", finished[0].Data.Log, finished[1].Data.Log)
	}
	text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(*finished[0].Data.Log)))
	if err != nil {
		t.Fatalf("the log named by job_finished is not a file: %v", err)
	}
	if n := strings.Count(string(text), "zzz-attempt\n"); n != 2 {
		t.Errorf("the log holds the output of %d attempts, want 2 appended to one file:\n%s", n, text)
	}
}

func TestE2EBriefRunNamesTheFileOfEveryJobWhateverItsName(t *testing.T) {
	t.Parallel()
	requireRealDaemon(t)

	jobs := []string{"zzz: deploy west", "zzz x y", "zzz_x_y", "Zzz-Plain"}
	var config strings.Builder
	config.WriteString("stages: [one]\ndefault:\n  image: alpine:3\n")
	for _, name := range jobs {
		config.WriteString("\"" + name + "\":\n  stage: one\n  script:\n    - 'echo \"marker " + name + "\"'\n    - exit 1\n")
	}
	root := e2eGitRepo(t, config.String())
	got := e2eRunWith(t, root, e2ePipelineID(320), "--output", "json-brief", "--concurrency", "1")

	paths := map[string]string{}
	for _, ev := range finishedJobs(briefJobEvents(t, got.stdout)) {
		if ev.Data.Log == nil || *ev.Data.Log == "" {
			t.Errorf("job %q finished with log %v, want a path", ev.Data.Name, ev.Data.Log)

			continue
		}
		paths[ev.Data.Name] = *ev.Data.Log
	}
	if len(paths) != len(jobs) {
		t.Fatalf("jobs with a log path = %d, want %d\nstdout: %s", len(paths), len(jobs), got.stdout)
	}
	seen := map[string]string{}
	for name, path := range paths {
		if prev, dup := seen[strings.ToLower(path)]; dup {
			t.Errorf("jobs %q and %q share the log %q", prev, name, path)
		}
		seen[strings.ToLower(path)] = name

		text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			t.Errorf("the log of %q named %q is not a file: %v", name, path, err)

			continue
		}
		if !strings.Contains(string(text), "marker "+name+"\n") {
			t.Errorf("the log %q of job %q holds %q, want the marker of that job", path, name, text)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(filepath.Join(root, filepath.FromSlash(paths[jobs[0]]))))
	if err != nil {
		t.Fatalf("reading the log directory: %v", err)
	}
	if len(entries) != len(jobs) {
		t.Errorf("the log directory holds %d files, want %d: one per job", len(entries), len(jobs))
	}
}
