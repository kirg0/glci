package cli_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

type streamEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func eventsOf(t *testing.T, stream string) []streamEvent {
	t.Helper()

	var out []streamEvent
	for _, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev streamEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %q does not parse as JSON: %v", line, err)
		}
		out = append(out, ev)
	}

	return out
}

func eventData[T any](t *testing.T, stream, name string) T {
	t.Helper()

	var found []T
	for _, ev := range eventsOf(t, stream) {
		if ev.Event != name {
			continue
		}
		var v T
		if err := json.Unmarshal(ev.Data, &v); err != nil {
			t.Fatalf("data of %s does not parse: %v\n%s", name, err, ev.Data)
		}
		found = append(found, v)
	}
	if len(found) != 1 {
		t.Fatalf("stream holds %d %s events, want 1:\n%s", len(found), name, stream)
	}

	return found[0]
}

func finishedCounters(t *testing.T, stream string) map[string]int {
	t.Helper()

	return eventData[struct {
		Counters map[string]int `json:"counters"`
	}](t, stream, "pipeline_finished").Counters
}

func stdoutOf(r cliRun) string { return r.stdout }
func stderrOf(r cliRun) string { return r.stderr }

func TestLintAndDumpCarryNoJobsAndStagesCounters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		args   []string
		stream func(cliRun) string
		code   int
		want   map[string]int
	}{
		{name: "lint blocked", config: brokenConfig, args: []string{"lint"}, stream: stdoutOf, code: 2, want: map[string]int{"errors": 1, "warnings": 0}},
		{name: "lint resolves", config: okConfig, args: []string{"lint"}, stream: stdoutOf, code: 0, want: map[string]int{"errors": 0, "warnings": 0}},
		{name: "dump typed", config: okConfig, args: []string{"dump", "--form", "typed"}, stream: stderrOf, code: 0, want: map[string]int{"errors": 0, "warnings": 0}},
		{name: "dump merged", config: okConfig, args: []string{"dump", "--form", "merged"}, stream: stderrOf, code: 0, want: map[string]int{"errors": 0, "warnings": 0}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, tt.config)

			got := runCLI(t, append(slices.Clone(tt.args), "-f", path, "--output", "json"))

			if got.code != tt.code {
				t.Fatalf("exit code = %d, want %d\nstderr: %s", got.code, tt.code, got.stderr)
			}
			if diff := cmp.Diff(tt.want, finishedCounters(t, tt.stream(got))); diff != "" {
				t.Errorf("counters (-want +got):\n%s", diff)
			}
		})
	}
}

func TestListCountersFollowTheResolvedPipeline(t *testing.T) {
	t.Parallel()

	const noStages = "build:\n  script: [make]\ntest:\n  stage: test\n  script: [make]\n"
	tests := []struct {
		name         string
		config       string
		code         int
		jobs, stages int
		resolvedJobs int
		why          string
	}{
		{name: "no stages key", config: noStages, code: 0, jobs: 2, stages: 5, resolvedJobs: 2, why: "tail 284: the effective list holds the five default stages, .pre and .post included"},
		{name: "an excluded job", config: listConfig, code: 0, jobs: 3, stages: 4, resolvedJobs: 4, why: "tail 285: jobs counts included: true, pipeline_resolved.jobs[] holds the excluded one too"},
		{name: "a blocking diagnostic after phase 8", config: cycleConfig, code: 2, jobs: 0, stages: 0, resolvedJobs: -1, why: "SPEC §16.1: no pipeline_resolved, 0 and 0"},
		{name: "not created", config: notCreatedConfig, code: 0, jobs: 0, stages: 0, resolvedJobs: 0, why: "SPEC §16.1: created false gives 0 and 0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, tt.config)

			got := runCLI(t, listArgs(path, "--output", "json"))

			if got.code != tt.code {
				t.Fatalf("exit code = %d, want %d\nstderr: %s", got.code, tt.code, got.stderr)
			}
			counters := finishedCounters(t, got.stdout)
			for _, key := range []string{"jobs", "stages"} {
				if _, ok := counters[key]; !ok {
					t.Errorf("counters = %v, want %s present even when 0", counters, key)
				}
			}
			if counters["jobs"] != tt.jobs || counters["stages"] != tt.stages {
				t.Errorf("jobs = %d, stages = %d, want %d and %d: %s", counters["jobs"], counters["stages"], tt.jobs, tt.stages, tt.why)
			}
			if tt.resolvedJobs < 0 {
				for _, ev := range eventsOf(t, got.stdout) {
					if ev.Event == "pipeline_resolved" {
						t.Errorf("stream holds pipeline_resolved under a blocking diagnostic")
					}
				}

				return
			}
			resolved := eventData[struct {
				Jobs []struct {
					Included bool `json:"included"`
				} `json:"jobs"`
			}](t, got.stdout, "pipeline_resolved")
			if len(resolved.Jobs) != tt.resolvedJobs {
				t.Errorf("pipeline_resolved.jobs holds %d entries, want %d", len(resolved.Jobs), tt.resolvedJobs)
			}
			included := 0
			for _, j := range resolved.Jobs {
				if j.Included {
					included++
				}
			}
			if included != tt.jobs {
				t.Errorf("included entries = %d, want %d: the counter must equal them", included, tt.jobs)
			}
		})
	}
}

func TestRunStartedProfileIsTheCanonicalName(t *testing.T) {
	t.Parallel()

	const profiles = "profiles:\n  nightly:\n    source: schedule\n    ref: main\n"
	tests := []struct {
		name string
		args []string
		want string
		why  string
	}{
		{name: "no flags", args: nil, want: "default", why: "SPEC §16.1: without --source and --ref the profile is default"},
		{name: "source without ref", args: []string{"--source", "push"}, want: "src=push,ref=", why: "SPEC §16.1: src=<source>,ref=<ref>"},
		{name: "source and ref", args: []string{"--source", "merge_request_event", "--ref", "feature"}, want: "src=merge_request_event,ref=feature", why: "SPEC §16.1: src=<source>,ref=<ref>"},
		{name: "a named profile", args: []string{"--profile", "nightly"}, want: "nightly", why: "SPEC §16.1: a named profile is its name"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": profiles})

			for _, command := range []string{"list", "lint"} {
				got := runCLI(t, append([]string{command, "-C", dir, "--no-git", "--output", "json"}, tt.args...))

				if got.code != 0 {
					t.Fatalf("%s: exit code = %d, want 0\nstderr: %s", command, got.code, got.stderr)
				}
				started := eventData[struct {
					Profile string `json:"profile"`
				}](t, got.stdout, "run_started")
				if started.Profile != tt.want {
					t.Errorf("%s: run_started.profile = %q, want %q: %s", command, started.Profile, tt.want, tt.why)
				}
			}
		})
	}
}

func TestRunStartedProfileHasTheFormOfFixtureStarted(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{
		".gitlab-ci.yml":   okConfig,
		".glci/config.yml": "template:\n  fixtures:\n    - path: fx/a.yml\n      ref: v1.2.3\n      tag: true\n      protected: true\n",
		"fx/a.yml":         okConfig,
	})

	got := runCLI(t, []string{"check", "-C", dir, "--no-git", "--source", "push", "--ref", "main", "--fixtures", "fx/a.yml", "--output", "json"})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	type profileOf struct {
		Profile string `json:"profile"`
	}
	started := eventData[profileOf](t, got.stdout, "run_started")
	fixture := eventData[profileOf](t, got.stdout, "fixture_started")
	if want := "src=push,ref=main"; fixture.Profile != want || started.Profile != want {
		t.Errorf("run_started.profile = %q, fixture_started.profile = %q, want both %q", started.Profile, fixture.Profile, want)
	}
}
