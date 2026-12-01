package exec

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/graph"
	"github.com/kiril/glci/internal/model"
)

type whenSpec struct {
	name         string
	stage        string
	needs        []string
	when         model.When
	allowFailure bool
	startIn      time.Duration
	played       bool
}

func whenBuild(t *testing.T, stages []string, specs []whenSpec, concurrency int) (*graph.Graph, Plan) {
	t.Helper()

	jobs := make([]model.ResolvedJob, 0, len(specs))
	for _, s := range specs {
		var needs []model.Need
		if s.needs != nil {
			needs = make([]model.Need, 0, len(s.needs))
			for _, n := range s.needs {
				needs = append(needs, model.Need{Job: n})
			}
		}
		jobs = append(jobs, model.ResolvedJob{
			Job:            &model.Job{Name: s.name, Stage: s.stage, Needs: needs},
			Name:           s.name,
			Included:       true,
			EffectiveWhen:  model.WhenOnSuccess,
			EffectiveNeeds: needs,
		})
	}
	g := graph.Build(graph.ComposeStages(stages), jobs)

	plan := Plan{Concurrency: concurrency, Jobs: make([]JobPolicy, len(g.Nodes))}
	for _, s := range specs {
		plan.Jobs[schedNode(t, g, s.name)] = JobPolicy{
			When:         s.when,
			AllowFailure: s.allowFailure,
			StartIn:      s.startIn,
			Played:       s.played,
		}
	}

	return g, plan
}

func whenSchedule(t *testing.T, g *graph.Graph, plan Plan, run RunJob) ([]JobStatus, error) {
	t.Helper()

	type result struct {
		st  []JobStatus
		err error
	}
	done := make(chan result, 1)
	go func() {
		st, err := Schedule(context.Background(), g, plan, run)
		done <- result{st, err}
	}()

	select {
	case r := <-done:
		return r.st, r.err
	case <-time.After(schedGuard):
		t.Fatal("Schedule did not return")
	}

	return nil, nil
}

func whenByName(g *graph.Graph, st []JobStatus) map[string]JobStatus {
	out := map[string]JobStatus{}
	for i, n := range g.Nodes {
		out[n.Name] = st[i]
	}

	return out
}

func TestScheduleWhenSemantics(t *testing.T) {
	t.Parallel()

	abc := []string{"a", "b", "c"}
	dag := []string{}

	tests := []struct {
		name    string
		why     string
		specs   []whenSpec
		fail    []string
		want    map[string]JobStatus
		wantRan []string
	}{
		{
			name: "on_success stage descendant of failed is skipped",
			why:  "aggregate failed is outside {success, skipped}",
			specs: []whenSpec{
				{name: "bad", stage: "a"},
				{name: "child", stage: "b"},
			},
			fail:    []string{"bad"},
			want:    map[string]JobStatus{"bad": JobFailed, "child": JobSkipped},
			wantRan: []string{"bad"},
		},
		{
			name: "on_success stage descendant of skipped runs when the rest succeeded",
			why:  "stage-based on_success accepts {success, skipped}",
			specs: []whenSpec{
				{name: "ok", stage: "a"},
				{name: "only-on-failure", stage: "a", when: model.WhenOnFailure},
				{name: "child", stage: "b"},
			},
			want:    map[string]JobStatus{"ok": JobSucceeded, "only-on-failure": JobSkipped, "child": JobSucceeded},
			wantRan: []string{"child", "ok"},
		},
		{
			name: "on_success DAG descendant of skipped is skipped down the chain",
			why:  "a DAG node with a skipped ancestor is skipped",
			specs: []whenSpec{
				{name: "ok", stage: "a", needs: dag},
				{name: "only-on-failure", stage: "a", needs: []string{"ok"}, when: model.WhenOnFailure},
				{name: "child", stage: "b", needs: []string{"only-on-failure"}},
				{name: "grandchild", stage: "c", needs: []string{"child"}},
			},
			want: map[string]JobStatus{
				"ok": JobSucceeded, "only-on-failure": JobSkipped, "child": JobSkipped, "grandchild": JobSkipped,
			},
			wantRan: []string{"ok"},
		},
		{
			name: "on_failure stage job runs when an early stage failed and the middle one is skipped",
			why:  "aggregate {failed, skipped} is failed",
			specs: []whenSpec{
				{name: "bad", stage: "a"},
				{name: "middle", stage: "b"},
				{name: "cleanup", stage: "c", when: model.WhenOnFailure},
			},
			fail:    []string{"bad"},
			want:    map[string]JobStatus{"bad": JobFailed, "middle": JobSkipped, "cleanup": JobSucceeded},
			wantRan: []string{"bad", "cleanup"},
		},
		{
			name: "on_failure is skipped when every ancestor succeeded",
			why:  "aggregate success is outside {failed}",
			specs: []whenSpec{
				{name: "ok", stage: "a"},
				{name: "cleanup", stage: "b", when: model.WhenOnFailure},
			},
			want:    map[string]JobStatus{"ok": JobSucceeded, "cleanup": JobSkipped},
			wantRan: []string{"ok"},
		},
		{
			name: "on_failure DAG needing only a skipped job is skipped",
			why:  "a DAG node with a skipped ancestor is skipped",
			specs: []whenSpec{
				{name: "ok", stage: "a", needs: dag},
				{name: "skipper", stage: "a", needs: []string{"ok"}, when: model.WhenOnFailure},
				{name: "cleanup", stage: "b", needs: []string{"skipper"}, when: model.WhenOnFailure},
			},
			want:    map[string]JobStatus{"ok": JobSucceeded, "skipper": JobSkipped, "cleanup": JobSkipped},
			wantRan: []string{"ok"},
		},
		{
			name: "on_failure DAG needing failed and skipped is skipped",
			why:  "the DAG skipped branch is checked before failed",
			specs: []whenSpec{
				{name: "bad", stage: "a", needs: dag},
				{name: "skipper", stage: "a", needs: dag, when: model.WhenNever},
				{name: "cleanup", stage: "b", needs: []string{"bad", "skipper"}, when: model.WhenOnFailure},
			},
			fail:    []string{"bad"},
			want:    map[string]JobStatus{"bad": JobFailed, "skipper": JobSkipped, "cleanup": JobSkipped},
			wantRan: []string{"bad"},
		},
		{
			name: "always runs after failed",
			why:  "always accepts failed",
			specs: []whenSpec{
				{name: "bad", stage: "a"},
				{name: "notify", stage: "b", when: model.WhenAlways},
			},
			fail:    []string{"bad"},
			want:    map[string]JobStatus{"bad": JobFailed, "notify": JobSucceeded},
			wantRan: []string{"bad", "notify"},
		},
		{
			name: "always runs after skipped",
			why:  "aggregate skipped is inside the always set",
			specs: []whenSpec{
				{name: "off", stage: "a", when: model.WhenNever},
				{name: "notify", stage: "b", when: model.WhenAlways},
			},
			want:    map[string]JobStatus{"off": JobSkipped, "notify": JobSucceeded},
			wantRan: []string{"notify"},
		},
		{
			name: "always descendant of a blocking manual is blocked",
			why:  "incomplete ancestors block every when, always included",
			specs: []whenSpec{
				{name: "gate", stage: "a", when: model.WhenManual},
				{name: "notify", stage: "b", when: model.WhenAlways},
			},
			want: map[string]JobStatus{"gate": JobManual, "notify": JobBlocked},
		},
		{
			name:  "manual not played stays manual and is not run",
			why:   "an unplayed manual job waits for a player",
			specs: []whenSpec{{name: "deploy", stage: "a", when: model.WhenManual, allowFailure: true}},
			want:  map[string]JobStatus{"deploy": JobManual},
		},
		{
			name:    "manual played is run",
			why:     "a played manual job is dispatched",
			specs:   []whenSpec{{name: "deploy", stage: "a", when: model.WhenManual, played: true}},
			want:    map[string]JobStatus{"deploy": JobSucceeded},
			wantRan: []string{"deploy"},
		},
		{
			name: "stage descendant of allow_failure manual runs",
			why:  "ignored folds into skipped, which stage-based on_success accepts",
			specs: []whenSpec{
				{name: "gate", stage: "a", when: model.WhenManual, allowFailure: true},
				{name: "child", stage: "b"},
			},
			want:    map[string]JobStatus{"gate": JobManual, "child": JobSucceeded},
			wantRan: []string{"child"},
		},
		{
			name: "DAG descendants of allow_failure manual follow the skipped rule",
			why:  "DAG on_success is skipped, always still runs",
			specs: []whenSpec{
				{name: "gate", stage: "a", needs: dag, when: model.WhenManual, allowFailure: true},
				{name: "child", stage: "b", needs: []string{"gate"}},
				{name: "notify", stage: "b", needs: []string{"gate"}, when: model.WhenAlways},
			},
			want:    map[string]JobStatus{"gate": JobManual, "child": JobSkipped, "notify": JobSucceeded},
			wantRan: []string{"notify"},
		},
		{
			name: "blocking manual blocks descendants transitively",
			why:  "blocked ancestors are incomplete for their own descendants",
			specs: []whenSpec{
				{name: "gate", stage: "a", needs: dag, when: model.WhenManual},
				{name: "child", stage: "b", needs: []string{"gate"}},
				{name: "grandchild", stage: "c", needs: []string{"child"}},
				{name: "stage-child", stage: "b"},
			},
			want: map[string]JobStatus{
				"gate": JobManual, "child": JobBlocked, "grandchild": JobBlocked, "stage-child": JobBlocked,
			},
		},
		{
			name: "DAG node needing blocking manual and skipped is skipped",
			why:  "the DAG skipped branch precedes the incomplete branch",
			specs: []whenSpec{
				{name: "gate", stage: "a", needs: dag, when: model.WhenManual},
				{name: "skipper", stage: "a", needs: dag, when: model.WhenNever},
				{name: "child", stage: "b", needs: []string{"gate", "skipper"}},
			},
			want: map[string]JobStatus{"gate": JobManual, "skipper": JobSkipped, "child": JobSkipped},
		},
		{
			name:  "never is skipped and not run",
			why:   "the never set is empty",
			specs: []whenSpec{{name: "off", stage: "a", when: model.WhenNever}},
			want:  map[string]JobStatus{"off": JobSkipped},
		},
		{
			name: "stage descendant of never runs",
			why:  "skipped ancestors are acceptable for stage-based on_success",
			specs: []whenSpec{
				{name: "off", stage: "a", when: model.WhenNever},
				{name: "child", stage: "b"},
			},
			want:    map[string]JobStatus{"off": JobSkipped, "child": JobSucceeded},
			wantRan: []string{"child"},
		},
		{
			name: "DAG descendant of never is skipped",
			why:  "a DAG node with a skipped ancestor is skipped",
			specs: []whenSpec{
				{name: "off", stage: "a", needs: dag, when: model.WhenNever},
				{name: "child", stage: "b", needs: []string{"off"}},
			},
			want: map[string]JobStatus{"off": JobSkipped, "child": JobSkipped},
		},
	}

	for _, tt := range tests {
		for _, concurrency := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s/concurrency=%d", tt.name, concurrency), func(t *testing.T) {
				t.Parallel()

				g, plan := whenBuild(t, abc, tt.specs, concurrency)
				var mu sync.Mutex
				var ran []string
				run := func(_ context.Context, node int) error {
					name := g.Nodes[node].Name
					mu.Lock()
					ran = append(ran, name)
					mu.Unlock()
					if slices.Contains(tt.fail, name) {
						return errors.New("boom")
					}

					return nil
				}

				st, err := whenSchedule(t, g, plan, run)
				if err != nil {
					t.Fatalf("Schedule error: %v (why: %s)", err, tt.why)
				}
				if diff := cmp.Diff(tt.want, whenByName(g, st)); diff != "" {
					t.Errorf("statuses mismatch (-want +got), why: %s\n%s", tt.why, diff)
				}
				slices.Sort(ran)
				if diff := cmp.Diff(tt.wantRan, ran, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("run calls mismatch (-want +got), why: %s\n%s", tt.why, diff)
				}
			})
		}
	}
}

func TestScheduleAlwaysStartsOnlyAfterAncestorsFinished(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		specs []whenSpec
	}{
		{
			name: "stage based",
			specs: []whenSpec{
				{name: "bad", stage: "a"},
				{name: "notify", stage: "b", when: model.WhenAlways},
			},
		},
		{
			name: "DAG",
			specs: []whenSpec{
				{name: "bad", stage: "a", needs: []string{}},
				{name: "notify", stage: "b", needs: []string{"bad"}, when: model.WhenAlways},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g, plan := whenBuild(t, []string{"a", "b"}, tt.specs, 4)
			var mu sync.Mutex
			var events []string
			run := func(_ context.Context, node int) error {
				name := g.Nodes[node].Name
				mu.Lock()
				defer mu.Unlock()
				if name == "bad" {
					events = append(events, "bad:end")

					return errors.New("boom")
				}
				events = append(events, name+":start")

				return nil
			}

			if _, err := whenSchedule(t, g, plan, run); err != nil {
				t.Fatalf("Schedule error: %v", err)
			}
			if diff := cmp.Diff([]string{"bad:end", "notify:start"}, events); diff != "" {
				t.Errorf("event order mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScheduleDelayedWaitsForTimerWithoutHoldingWorker(t *testing.T) {
	t.Parallel()

	g, plan := whenBuild(t, []string{"a"}, []whenSpec{
		{name: "wait", stage: "a", when: model.WhenDelayed, startIn: 5 * time.Minute},
		{name: "other", stage: "a"},
	}, 1)

	timer := make(chan time.Time, 1)
	afterCalls := make(chan time.Duration, 4)
	plan.After = func(d time.Duration) <-chan time.Time {
		afterCalls <- d

		return timer
	}

	var waitRan atomic.Bool
	otherRan := make(chan struct{})
	run := func(_ context.Context, node int) error {
		switch g.Nodes[node].Name {
		case "wait":
			waitRan.Store(true)
		case "other":
			close(otherRan)
		}

		return nil
	}

	type result struct {
		st  []JobStatus
		err error
	}
	done := make(chan result, 1)
	go func() {
		st, err := Schedule(context.Background(), g, plan, run)
		done <- result{st, err}
	}()

	select {
	case d := <-afterCalls:
		if d != 5*time.Minute {
			t.Errorf("After duration = %v, want 5m0s", d)
		}
	case <-time.After(schedGuard):
		t.Fatal("After was not called")
	}
	schedWait(t, otherRan, "the independent job to run while the timer is pending")
	if waitRan.Load() {
		t.Error("delayed job ran before its timer fired")
	}

	timer <- time.Time{}

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Schedule error: %v", r.err)
		}
		want := map[string]JobStatus{"wait": JobSucceeded, "other": JobSucceeded}
		if diff := cmp.Diff(want, whenByName(g, r.st)); diff != "" {
			t.Errorf("statuses mismatch (-want +got):\n%s", diff)
		}
	case <-time.After(schedGuard):
		t.Fatal("Schedule did not return after the timer fired")
	}
	if !waitRan.Load() {
		t.Error("delayed job did not run after its timer fired")
	}
	if n := len(afterCalls); n != 0 {
		t.Errorf("After called %d more times, want exactly once", n)
	}
}

func TestScheduleDelayedWithoutStartInSkipsTimer(t *testing.T) {
	t.Parallel()

	g, plan := whenBuild(t, []string{"a"}, []whenSpec{
		{name: "now", stage: "a", when: model.WhenDelayed},
	}, 1)
	var afterCalls atomic.Int64
	plan.After = func(time.Duration) <-chan time.Time {
		afterCalls.Add(1)

		return make(chan time.Time)
	}

	var ran atomic.Int64
	st, err := whenSchedule(t, g, plan, func(context.Context, int) error {
		ran.Add(1)

		return nil
	})
	if err != nil {
		t.Fatalf("Schedule error: %v", err)
	}
	if diff := cmp.Diff([]JobStatus{JobSucceeded}, st); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	if n := afterCalls.Load(); n != 0 {
		t.Errorf("After called %d times for StartIn 0, want 0", n)
	}
	if n := ran.Load(); n != 1 {
		t.Errorf("run called %d times, want 1", n)
	}
}

func TestScheduleNoDelayRunsDelayedJobsWithoutTimer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		failing string
		want    map[string]JobStatus
		ran     []string
	}{
		{
			name: "delayed chain runs at once",
			want: map[string]JobStatus{"build": JobSucceeded, "deploy": JobSucceeded, "notify": JobSucceeded},
			ran:  []string{"build", "deploy", "notify"},
		},
		{
			name:    "delayed descendant of failed stays skipped",
			failing: "build",
			want:    map[string]JobStatus{"build": JobFailed, "deploy": JobSkipped, "notify": JobSkipped},
			ran:     []string{"build"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g, plan := whenBuild(t, []string{"a", "b", "c"}, []whenSpec{
				{name: "build", stage: "a"},
				{name: "deploy", stage: "b", when: model.WhenDelayed, startIn: 30 * time.Minute},
				{name: "notify", stage: "c", when: model.WhenDelayed, startIn: time.Hour},
			}, 1)
			plan.NoDelay = true
			var afterCalls atomic.Int64
			plan.After = func(time.Duration) <-chan time.Time {
				afterCalls.Add(1)

				return make(chan time.Time)
			}

			var mu sync.Mutex
			var ran []string
			st, err := whenSchedule(t, g, plan, func(_ context.Context, node int) error {
				name := g.Nodes[node].Name
				mu.Lock()
				ran = append(ran, name)
				mu.Unlock()
				if name == tt.failing {
					return errors.New("boom")
				}

				return nil
			})
			if err != nil {
				t.Fatalf("Schedule error: %v", err)
			}
			if diff := cmp.Diff(tt.want, whenByName(g, st)); diff != "" {
				t.Errorf("statuses mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.ran, ran); diff != "" {
				t.Errorf("run calls mismatch (-want +got):\n%s", diff)
			}
			if n := afterCalls.Load(); n != 0 {
				t.Errorf("After called %d times under NoDelay, want 0", n)
			}
		})
	}
}

func TestScheduleDelayedDescendantOfFailedIsSkippedWithoutTimer(t *testing.T) {
	t.Parallel()

	g, plan := whenBuild(t, []string{"a", "b"}, []whenSpec{
		{name: "bad", stage: "a"},
		{name: "later", stage: "b", when: model.WhenDelayed, startIn: time.Minute},
	}, 2)
	var afterCalls atomic.Int64
	plan.After = func(time.Duration) <-chan time.Time {
		afterCalls.Add(1)

		return make(chan time.Time)
	}

	var mu sync.Mutex
	var ran []string
	st, err := whenSchedule(t, g, plan, func(_ context.Context, node int) error {
		mu.Lock()
		ran = append(ran, g.Nodes[node].Name)
		mu.Unlock()

		return errors.New("boom")
	})
	if err != nil {
		t.Fatalf("Schedule error: %v", err)
	}
	want := map[string]JobStatus{"bad": JobFailed, "later": JobSkipped}
	if diff := cmp.Diff(want, whenByName(g, st)); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"bad"}, ran); diff != "" {
		t.Errorf("run calls mismatch (-want +got):\n%s", diff)
	}
	if n := afterCalls.Load(); n != 0 {
		t.Errorf("After called %d times for a skipped delayed job, want 0", n)
	}
}

func TestScheduleCancelWhileTimerPendingLeavesJobNotRun(t *testing.T) {
	t.Parallel()

	g, plan := whenBuild(t, []string{"a"}, []whenSpec{
		{name: "wait", stage: "a", when: model.WhenDelayed, startIn: time.Hour},
	}, 1)
	afterCalls := make(chan struct{}, 4)
	plan.After = func(time.Duration) <-chan time.Time {
		afterCalls <- struct{}{}

		return make(chan time.Time)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var ran atomic.Int64
	type result struct {
		st  []JobStatus
		err error
	}
	done := make(chan result, 1)
	go func() {
		st, err := Schedule(ctx, g, plan, func(context.Context, int) error {
			ran.Add(1)

			return nil
		})
		done <- result{st, err}
	}()

	schedWait(t, afterCalls, "the timer to be armed")
	cancel()

	select {
	case r := <-done:
		if !errors.Is(r.err, context.Canceled) {
			t.Errorf("Schedule error = %v, want context.Canceled", r.err)
		}
		if diff := cmp.Diff([]JobStatus{JobNotRun}, r.st); diff != "" {
			t.Errorf("statuses mismatch (-want +got):\n%s", diff)
		}
	case <-time.After(schedGuard):
		t.Fatal("Schedule did not return after cancel")
	}
	if n := ran.Load(); n != 0 {
		t.Errorf("run called %d times, want 0", n)
	}
}

func TestScheduleRejectsPolicyLengthMismatch(t *testing.T) {
	t.Parallel()

	g := schedIndependent(t, 3)
	for _, n := range []int{0, 2, 4} {
		t.Run(fmt.Sprintf("policies=%d", n), func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int64
			plan := Plan{Concurrency: 2, Jobs: make([]JobPolicy, n)}
			_, err := Schedule(context.Background(), g, plan, func(context.Context, int) error {
				calls.Add(1)

				return nil
			})
			if err == nil {
				t.Errorf("Schedule with %d policies for %d nodes: error = nil, want error", n, len(g.Nodes))
			}
			if got := calls.Load(); got != 0 {
				t.Errorf("run called %d times, want 0", got)
			}
		})
	}
}

func TestJobPoliciesMapsFieldsThroughNodeJobIndex(t *testing.T) {
	t.Parallel()

	jobs := []model.ResolvedJob{
		{
			EffectiveWhen:         model.WhenManual,
			EffectiveAllowFailure: model.AllowFailure{Allowed: true},
		},
		{
			EffectiveWhen:         model.WhenDelayed,
			EffectiveStartIn:      30 * time.Second,
			EffectiveAllowFailure: model.AllowFailure{Allowed: true, ExitCodes: []int{137}},
		},
		{},
		{
			EffectiveWhen:         model.WhenAlways,
			EffectiveAllowFailure: model.AllowFailure{Allowed: true},
		},
	}
	g := &graph.Graph{Nodes: []graph.Node{{Job: 1}, {Job: 0}, {Job: 2}, {Job: 3}}}

	got := JobPolicies(g, jobs)
	want := []JobPolicy{
		{When: model.WhenDelayed, AllowFailure: false, AllowFailureExitCodes: []int{137}, StartIn: 30 * time.Second},
		{When: model.WhenManual, AllowFailure: true},
		{},
		{When: model.WhenAlways, AllowFailure: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("JobPolicies mismatch (-want +got):\n%s", diff)
	}
}
