package exec

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
)

func bridgeSchedule(t *testing.T, specs []whenSpec, bridges ...string) (map[string]JobStatus, []string) {
	t.Helper()

	g, plan := whenBuild(t, []string{"a", "b"}, specs, 2)
	for _, name := range bridges {
		plan.Jobs[schedNode(t, g, name)].Bridge = true
	}
	var mu sync.Mutex
	var ran []string
	st, err := whenSchedule(t, g, plan, func(_ context.Context, node int) error {
		mu.Lock()
		defer mu.Unlock()
		ran = append(ran, g.Nodes[node].Name)

		return nil
	})
	if err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	slices.Sort(ran)

	return whenByName(g, st), ran
}

func TestScheduleBridgeIsResolvedNotRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		specs   []whenSpec
		bridges []string
		want    map[string]JobStatus
		wantRan []string
	}{
		{
			name:    "bridge never reaches the runner",
			why:     "SPEC 13.4: a trigger job resolves its child pipeline and is not executed",
			specs:   []whenSpec{{name: "down", stage: "a"}, {name: "plain", stage: "a"}},
			bridges: []string{"down"},
			want:    map[string]JobStatus{"down": JobResolvedNotRun, "plain": JobSucceeded},
			wantRan: []string{"plain"},
		},
		{
			name:    "stage descendant of a bridge starts",
			why:     "a resolved bridge counts as success for the next stage",
			specs:   []whenSpec{{name: "down", stage: "a"}, {name: "after", stage: "b"}},
			bridges: []string{"down"},
			want:    map[string]JobStatus{"down": JobResolvedNotRun, "after": JobSucceeded},
			wantRan: []string{"after"},
		},
		{
			name:    "needs descendant of a bridge starts",
			why:     "ancestorState maps JobResolvedNotRun to success for a DAG node",
			specs:   []whenSpec{{name: "down", stage: "a", needs: []string{}}, {name: "after", stage: "b", needs: []string{"down"}}},
			bridges: []string{"down"},
			want:    map[string]JobStatus{"down": JobResolvedNotRun, "after": JobSucceeded},
			wantRan: []string{"after"},
		},
		{
			name:    "bridge in a chain of bridges",
			why:     "a bridge behind a bridge settles the same way",
			specs:   []whenSpec{{name: "one", stage: "a", needs: []string{}}, {name: "two", stage: "b", needs: []string{"one"}}, {name: "end", stage: "b", needs: []string{"two"}}},
			bridges: []string{"one", "two"},
			want:    map[string]JobStatus{"one": JobResolvedNotRun, "two": JobResolvedNotRun, "end": JobSucceeded},
			wantRan: []string{"end"},
		},
		{
			name:    "delayed bridge settles without a timer",
			why:     "a verdictDelay bridge is not held for its start_in",
			specs:   []whenSpec{{name: "down", stage: "a", when: model.WhenDelayed, startIn: time.Hour}},
			bridges: []string{"down"},
			want:    map[string]JobStatus{"down": JobResolvedNotRun},
		},
		{
			name:    "played manual bridge is resolved",
			why:     "a manual bridge that was played behaves like a runnable one",
			specs:   []whenSpec{{name: "down", stage: "a", when: model.WhenManual, played: true}},
			bridges: []string{"down"},
			want:    map[string]JobStatus{"down": JobResolvedNotRun},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ran := bridgeSchedule(t, tc.specs, tc.bridges...)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("statuses (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff(tc.wantRan, ran); diff != "" {
				t.Errorf("runner calls (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestScheduleBridgeKeepsWhenOutcomesOfAPlainJob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		spec whenSpec
	}{
		{"unplayed manual", whenSpec{name: "down", stage: "a", when: model.WhenManual}},
		{"on_failure with nothing failed", whenSpec{name: "down", stage: "a", when: model.WhenOnFailure}},
		{"never", whenSpec{name: "down", stage: "a", when: model.WhenNever}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			control, _ := bridgeSchedule(t, []whenSpec{tc.spec})
			got, ran := bridgeSchedule(t, []whenSpec{tc.spec}, "down")
			if diff := cmp.Diff(control, got); diff != "" {
				t.Errorf("a bridge differs from the same job without Bridge (-plain +bridge):\n%s", diff)
			}
			if got["down"] == JobResolvedNotRun || len(ran) != 0 {
				t.Errorf("status %v, runner calls %v; the job must not be resolved", got["down"], ran)
			}
		})
	}
}

func TestScheduleBridgeFailureStillSkipsDescendants(t *testing.T) {
	t.Parallel()

	g, plan := whenBuild(t, []string{"a", "b"}, []whenSpec{
		{name: "down", stage: "a"}, {name: "bad", stage: "a"}, {name: "after", stage: "b"},
	}, 2)
	plan.Jobs[schedNode(t, g, "down")].Bridge = true
	st, err := whenSchedule(t, g, plan, func(_ context.Context, node int) error {
		if g.Nodes[node].Name == "bad" {
			return ErrJobFailed
		}

		return nil
	})
	if err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	want := map[string]JobStatus{"down": JobResolvedNotRun, "bad": JobFailed, "after": JobSkipped}
	if diff := cmp.Diff(want, whenByName(g, st)); diff != "" {
		t.Errorf("statuses (-want +got):\n%s", diff)
	}
}

func TestJobPoliciesMapsBridge(t *testing.T) {
	t.Parallel()

	jobs := []model.ResolvedJob{
		{Job: &model.Job{Trigger: &model.Trigger{}}},
		{Job: &model.Job{Trigger: &model.Trigger{Project: "g/p"}}},
		{Job: &model.Job{}},
		{},
	}
	g := &graph.Graph{Nodes: []graph.Node{{Job: 3}, {Job: 0}, {Job: 1}, {Job: 2}}}

	var got []bool
	for _, p := range JobPolicies(g, jobs) {
		got = append(got, p.Bridge)
	}
	if diff := cmp.Diff([]bool{false, true, true, false}, got); diff != "" {
		t.Errorf("Bridge per node (-want +got):\n%s", diff)
	}
}

func TestScheduleBridgeWithAnUpstreamNeedWaitsForTheStage(t *testing.T) {
	t.Parallel()

	upstream := model.Need{Pipeline: "zzz/up"}
	tests := []struct {
		name  string
		needs []model.Need
		want  JobStatus
	}{
		{name: "an upstream pipeline need", needs: []model.Need{upstream}, want: JobSkipped},
		{name: "an upstream pipeline need beside a job need", needs: []model.Need{upstream, {Job: "passes"}}, want: JobSkipped},
		{name: "an empty needs", needs: []model.Need{}, want: JobResolvedNotRun},
		{name: "a job need", needs: []model.Need{{Job: "passes"}}, want: JobResolvedNotRun},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var jobs []model.ResolvedJob
			add := func(j *model.Job) {
				jobs = append(jobs, model.ResolvedJob{Job: j, Name: j.Name, Included: true, EffectiveWhen: model.WhenOnSuccess, EffectiveNeeds: j.Needs})
			}
			add(&model.Job{Name: "passes", Stage: "a", Script: []string{"x"}})
			add(&model.Job{Name: "fails", Stage: "a", Script: []string{"x"}})
			add(&model.Job{Name: "down", Stage: "b", Trigger: &model.Trigger{}, Needs: tc.needs})
			g := graph.Build(graph.ComposeStages([]string{"a", "b"}), jobs)
			plan := Plan{Concurrency: 1, Jobs: make([]JobPolicy, len(g.Nodes))}
			for i := range plan.Jobs {
				plan.Jobs[i] = JobPolicy{When: model.WhenOnSuccess, Bridge: g.Nodes[i].Name == "down"}
			}

			st, err := whenSchedule(t, g, plan, func(_ context.Context, node int) error {
				if g.Nodes[node].Name == "fails" {
					return ErrJobFailed
				}

				return nil
			})
			if err != nil {
				t.Fatalf("Schedule: %v", err)
			}
			if got := whenByName(g, st)["down"]; got != tc.want {
				t.Errorf("status of the bridge = %v, want %v", got, tc.want)
			}
		})
	}
}
