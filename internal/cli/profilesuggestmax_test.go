package cli_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

type suggestGoal struct {
	Job      string `json:"job"`
	Workflow bool   `json:"workflow"`
	Rule     int    `json:"rule"`
}

type suggestStreamRun struct {
	run       cliRun
	profiles  []json.RawMessage
	covers    [][]suggestGoal
	uncovered []suggestGoal
	finished  string
}

func runSuggestStream(t *testing.T, dir string, extra ...string) suggestStreamRun {
	t.Helper()

	got := runCLI(t, suggestArgs(dir, slices.Concat([]string{"--output", "json"}, extra)...))
	out := suggestStreamRun{run: got}
	for _, raw := range streamEvents(t, got.stderr, "profile_suggested") {
		var p struct {
			Covers []suggestGoal `json:"covers"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("profile_suggested data is not JSON: %v\n%s", err, raw)
		}
		out.profiles = append(out.profiles, raw)
		out.covers = append(out.covers, p.Covers)
	}
	for _, raw := range streamEvents(t, got.stderr, "branch_uncovered") {
		var g suggestGoal
		if err := json.Unmarshal(raw, &g); err != nil {
			t.Fatalf("branch_uncovered data is not JSON: %v\n%s", err, raw)
		}
		out.uncovered = append(out.uncovered, g)
	}
	finished := streamEvents(t, got.stderr, "pipeline_finished")
	if len(finished) != 1 {
		t.Fatalf("stream holds %d pipeline_finished events, want 1\n%s", len(finished), got.stderr)
	}
	out.finished = string(finished[0])

	return out
}

func sortedGoals(goals []suggestGoal) []suggestGoal {
	out := slices.Clone(goals)
	slices.SortFunc(out, func(a, b suggestGoal) int {
		return strings.Compare(fmt.Sprintf("%q/%t/%04d", a.Job, a.Workflow, a.Rule), fmt.Sprintf("%q/%t/%04d", b.Job, b.Workflow, b.Rule))
	})

	return out
}

func TestProfilesSuggestMaxLimitsTheProfiles(t *testing.T) {
	t.Parallel()

	dir, _ := suggestCaseRepo(t, "rules")
	free := runSuggestStream(t, dir)
	if free.run.code != 0 {
		t.Fatalf("the unlimited run exits %d, want 0\n%s", free.run.code, free.run.stderr)
	}
	if len(free.profiles) < 3 {
		t.Fatalf("the unlimited run suggests %d profiles; the fixture must give at least 3 for the limit to show", len(free.profiles))
	}
	var all []suggestGoal
	for _, c := range free.covers {
		all = append(all, c...)
	}
	all = append(all, free.uncovered...)
	if len(free.uncovered) == 0 {
		t.Fatalf("the unlimited run leaves no goal uncovered; the control for the limit is lost")
	}

	tests := []struct {
		name string
		max  int
		why  string
	}{
		{name: "1 keeps the base", max: 1, why: "ADR-0260 D1: the base is in N and chosen always"},
		{name: "2 keeps the first two", max: 2, why: "ADR-0260 D4: the order of the search is unchanged, the limit only stops it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := runSuggestStream(t, dir, "--max", fmt.Sprint(tt.max))
			if got.run.code != 0 {
				t.Fatalf("exit code = %d, want 0 (ADR-0260 D5)\n%s\nwhy: %s", got.run.code, got.run.stderr, tt.why)
			}
			if diff := cmp.Diff(rawStrings(free.profiles[:tt.max]), rawStrings(got.profiles)); diff != "" {
				t.Errorf("profile_suggested events (-unlimited prefix +limited):\n%s\nwhy: %s", diff, tt.why)
			}

			var covered []suggestGoal
			for _, c := range got.covers {
				covered = append(covered, c...)
			}
			want := slices.DeleteFunc(slices.Clone(all), func(g suggestGoal) bool { return slices.Contains(covered, g) })
			if diff := cmp.Diff(sortedGoals(want), sortedGoals(got.uncovered)); diff != "" {
				t.Errorf("branch_uncovered (-every goal not covered by the kept profiles +got):\n%s\nwhy: %s", diff, tt.why)
			}
			if len(got.uncovered) <= len(free.uncovered) {
				t.Errorf("branch_uncovered holds %d goals, the unlimited run %d; the limit must add goals", len(got.uncovered), len(free.uncovered))
			}

			var gotFinished struct {
				Counters map[string]int `json:"counters"`
			}
			if err := json.Unmarshal([]byte(got.finished), &gotFinished); err != nil {
				t.Fatalf("pipeline_finished is not JSON: %v", err)
			}
			wantCounters := map[string]int{"branches_covered": len(covered), "branches_total": len(all), "errors": 0, "profiles": tt.max, "warnings": 1}
			if diff := cmp.Diff(wantCounters, gotFinished.Counters); diff != "" {
				t.Errorf("pipeline_finished counters (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}

func TestProfilesSuggestMaxAboveTheCountChangesNothing(t *testing.T) {
	t.Parallel()

	dir, _ := suggestCaseRepo(t, "rules")
	free := runCLI(t, suggestArgs(dir, "--output", "json"))
	if free.code != 0 {
		t.Fatalf("the unlimited run exits %d\n%s", free.code, free.stderr)
	}
	count := len(streamEvents(t, free.stderr, "profile_suggested"))

	for _, max := range []int{count, count + 1, 1000} {
		t.Run(fmt.Sprintf("max %d against %d profiles", max, count), func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, suggestArgs(dir, "--output", "json", "--max", fmt.Sprint(max)))
			if diff := cmp.Diff(normalisedRun(t, free, dir), normalisedRun(t, got, dir)); diff != "" {
				t.Errorf("a limit that does not bind must not change the run (-default +limited):\n%s", diff)
			}
		})
	}

	zero := runCLI(t, suggestArgs(dir, "--output", "json", "--max", "0"))
	if diff := cmp.Diff(normalisedRun(t, free, dir), normalisedRun(t, zero, dir)); diff != "" {
		t.Errorf("--max 0 is the default, no limit (-default +zero):\n%s", diff)
	}
}

func TestProfilesSuggestMaxRefusesANegativeNumber(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		args   []string
		stderr string
	}{
		{name: "-1", args: []string{"--max", "-1"}, stderr: "glci: flag --max must not be negative, got -1\n"},
		{name: "-7 joined", args: []string{"--max=-7"}, stderr: "glci: flag --max must not be negative, got -7\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, _ := suggestCaseRepo(t, "rules")
			got := runCLI(t, suggestArgs(dir, slices.Concat([]string{"--output", "plain"}, tt.args)...))
			want := cliRun{code: 3, stderr: tt.stderr}
			if diff := cmp.Diff(want, got, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("(-want +got):\n%s\nwhy: ADR-0260 D3: a negative limit is a usage error, nothing is printed", diff)
			}
		})
	}
}

func rawStrings(raws []json.RawMessage) []string {
	out := make([]string, len(raws))
	for i, r := range raws {
		out[i] = string(r)
	}

	return out
}

func normalisedRun(t *testing.T, r cliRun, dir string) [3]string {
	t.Helper()

	return [3]string{fmt.Sprint(r.code), r.stdout, normaliseGoldenStream(t, r.stderr, dir)}
}
