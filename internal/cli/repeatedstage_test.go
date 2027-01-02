package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const repeatedStageConfig = "stages: [a, a, b, a]\n" +
	"zzz-first:\n  stage: a\n  script: [make]\n  when: manual\n" +
	"zzz-second:\n  stage: a\n  script: [make]\n  when: manual\n" +
	"zzz-other:\n  stage: b\n  script: [make]\n  when: manual\n"

func TestARepeatedStageStandsOnceInTheOutput(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": repeatedStageConfig})

	tree := runCLI(t, treeArgs(dir))
	if tree.code != 0 {
		t.Fatalf("tree: exit code %d\nstderr: %s", tree.code, tree.stderr)
	}
	diagram, _, _ := strings.Cut(tree.stdout, "\n\n")
	for word, times := range map[string]int{"─ a ": 1, "─ b ": 1, "zzz-first": 1, "zzz-second": 1, "zzz-other": 1} {
		if got := strings.Count(diagram, word); got != times {
			t.Errorf("why: one column per stage, every job once\n%q is drawn %d times, want %d:\n%s", word, got, times, diagram)
		}
	}

	list := runCLI(t, listArgs(dir+"/.gitlab-ci.yml", "--output", "json"))
	if list.code != 0 {
		t.Fatalf("list: exit code %d\nstderr: %s", list.code, list.stderr)
	}
	var stages []string
	for _, line := range strings.Split(strings.TrimSuffix(list.stdout, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Stages []string `json:"stages"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if ev.Event == "pipeline_resolved" {
			stages = ev.Data.Stages
		}
	}
	if diff := cmp.Diff([]string{".pre", "a", "b", ".post"}, stages); diff != "" {
		t.Errorf("why: a repeated stage stands once, at its first place\nstages (-want +got):\n%s", diff)
	}
	if got := finishedCounters(t, list.stdout)["stages"]; got != 4 {
		t.Errorf("counters stages = %d, want 4", got)
	}
}

func TestRunStageOfARepeatedStageSelectsItsJobs(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": repeatedStageConfig})
	got := runCLI(t, runArgs(dir, "--stage", "a", "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code %d\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}
	var selected []string
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Jobs []struct {
					Name string `json:"name"`
				} `json:"jobs"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if ev.Event == "jobs_selected" {
			for _, j := range ev.Data.Jobs {
				selected = append(selected, j.Name)
			}
		}
	}
	if diff := cmp.Diff([]string{"zzz-first", "zzz-second"}, selected); diff != "" {
		t.Errorf("why: --stage takes the jobs of the stage, once each\njobs_selected (-want +got):\n%s", diff)
	}
}
