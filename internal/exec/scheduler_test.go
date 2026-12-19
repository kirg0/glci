package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
)

const schedGuard = 10 * time.Second

type schedSpec struct {
	name  string
	stage string
	needs []string
}

func schedGraph(t *testing.T, stages []string, specs []schedSpec) *graph.Graph {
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

	return graph.Build(graph.ComposeStages(stages), jobs)
}

func schedIndependent(t *testing.T, n int) *graph.Graph {
	t.Helper()

	specs := make([]schedSpec, 0, n)
	for i := range n {
		specs = append(specs, schedSpec{name: fmt.Sprintf("job%02d", i), stage: "test"})
	}

	return schedGraph(t, []string{"test"}, specs)
}

func schedNode(t *testing.T, g *graph.Graph, name string) int {
	t.Helper()

	for i, n := range g.Nodes {
		if n.Name == name {
			return i
		}
	}
	t.Fatalf("node %q not in graph", name)

	return -1
}

func schedWait(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-ch:
	case <-time.After(schedGuard):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func schedRun(t *testing.T, g *graph.Graph, concurrency int, run RunJob) ([]JobStatus, error) {
	t.Helper()

	return schedRunPlan(t, g, schedPlan(g, concurrency), run)
}

func schedRunPlan(t *testing.T, g *graph.Graph, plan Plan, run RunJob) ([]JobStatus, error) {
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

func TestScheduleRunsAllReadyJobsConcurrently(t *testing.T) {
	t.Parallel()

	for _, n := range []int{1, 2, 4, 8, 16} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			t.Parallel()

			g := schedIndependent(t, n)
			var entered atomic.Int64
			all := make(chan struct{})
			var once sync.Once

			run := func(_ context.Context, _ int) error {
				if entered.Add(1) == int64(n) {
					once.Do(func() { close(all) })
				}
				select {
				case <-all:
					return nil
				case <-time.After(schedGuard):
					return fmt.Errorf("only %d of %d jobs entered together", entered.Load(), n)
				}
			}

			got, err := schedRun(t, g, n, run)
			if err != nil {
				t.Fatalf("Schedule(concurrency=%d) error: %v", n, err)
			}

			want := slices.Repeat([]JobStatus{JobSucceeded}, n)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Schedule(concurrency=%d) statuses mismatch (-want +got):\n%s", n, diff)
			}
		})
	}
}

func TestScheduleNeverExceedsConcurrency(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		jobs        int
		concurrency int
	}{
		{name: "10 jobs, 3 workers", jobs: 10, concurrency: 3},
		{name: "7 jobs, 1 worker", jobs: 7, concurrency: 1},
		{name: "9 jobs, 4 workers", jobs: 9, concurrency: 4},
		{name: "5 jobs, 5 workers", jobs: 5, concurrency: 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := schedIndependent(t, tt.jobs)
			var cur, peak, started atomic.Int64
			var ran sync.Map
			full := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once

			run := func(_ context.Context, node int) error {
				c := cur.Add(1)
				for {
					p := peak.Load()
					if c <= p || peak.CompareAndSwap(p, c) {
						break
					}
				}
				started.Add(1)
				ran.Store(node, true)
				if c == int64(tt.concurrency) {
					once.Do(func() { close(full) })
				}
				<-release
				cur.Add(-1)

				return nil
			}

			type result struct {
				st  []JobStatus
				err error
			}
			done := make(chan result, 1)
			go func() {
				st, err := Schedule(context.Background(), g, schedPlan(g, tt.concurrency), run)
				done <- result{st, err}
			}()

			schedWait(t, full, "the pool to fill")
			for range 2000 {
				runtime.Gosched()
			}
			if got := started.Load(); got != int64(min(tt.concurrency, tt.jobs)) {
				t.Errorf("started while the pool is held = %d, want %d", got, min(tt.concurrency, tt.jobs))
			}
			close(release)

			var r result
			select {
			case r = <-done:
			case <-time.After(schedGuard):
				t.Fatal("Schedule did not return")
			}
			if r.err != nil {
				t.Fatalf("Schedule error: %v", r.err)
			}
			if got := peak.Load(); got != int64(tt.concurrency) {
				t.Errorf("peak concurrency = %d, want %d", got, tt.concurrency)
			}
			count := 0
			ran.Range(func(_, _ any) bool { count++; return true })
			if count != tt.jobs {
				t.Errorf("distinct jobs run = %d, want %d", count, tt.jobs)
			}
			want := slices.Repeat([]JobStatus{JobSucceeded}, tt.jobs)
			if diff := cmp.Diff(want, r.st); diff != "" {
				t.Errorf("statuses mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func schedLayered() []schedSpec {
	return []schedSpec{
		{name: "build-a", stage: "build"},
		{name: "build-b", stage: "build"},
		{name: "test-a", stage: "test"},
		{name: "test-needs", stage: "test", needs: []string{"build-a"}},
		{name: "deploy", stage: "deploy"},
		{name: "deploy-needs", stage: "deploy", needs: []string{"test-needs"}},
	}
}

func TestScheduleStartsJobsOnlyAfterAllAncestorsFinished(t *testing.T) {
	t.Parallel()

	stages := []string{"build", "test", "deploy"}
	for _, concurrency := range []int{1, 2, 3, 6} {
		t.Run(fmt.Sprintf("concurrency=%d", concurrency), func(t *testing.T) {
			t.Parallel()

			g := schedGraph(t, stages, schedLayered())
			var mu sync.Mutex
			finished := map[int]bool{}
			var violations []string

			run := func(_ context.Context, node int) error {
				mu.Lock()
				for _, a := range g.Nodes[node].Needs {
					if !finished[a] {
						violations = append(violations, fmt.Sprintf("%s started before %s finished", g.Nodes[node].Name, g.Nodes[a].Name))
					}
				}
				mu.Unlock()
				runtime.Gosched()
				mu.Lock()
				finished[node] = true
				mu.Unlock()

				return nil
			}

			got, err := schedRun(t, g, concurrency, run)
			if err != nil {
				t.Fatalf("Schedule error: %v", err)
			}
			if len(violations) > 0 {
				t.Errorf("ordering violations: %v", violations)
			}
			want := slices.Repeat([]JobStatus{JobSucceeded}, len(g.Nodes))
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("statuses mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScheduleNeedsStartsBeforeItsStageEnds(t *testing.T) {
	t.Parallel()

	g := schedGraph(t, []string{"build", "test"}, []schedSpec{
		{name: "build-fast", stage: "build"},
		{name: "build-slow", stage: "build"},
		{name: "test-early", stage: "test", needs: []string{"build-fast"}},
		{name: "test-late", stage: "test"},
	})
	slow := schedNode(t, g, "build-slow")
	early := schedNode(t, g, "test-early")
	late := schedNode(t, g, "test-late")

	earlyEntered := make(chan struct{})
	var slowDone, lateBeforeSlow atomic.Bool

	run := func(_ context.Context, node int) error {
		switch node {
		case slow:
			select {
			case <-earlyEntered:
			case <-time.After(schedGuard):
				return errors.New("test-early did not start while build-slow was running")
			}
			slowDone.Store(true)
		case early:
			close(earlyEntered)
		case late:
			if !slowDone.Load() {
				lateBeforeSlow.Store(true)
			}
		}

		return nil
	}

	got, err := schedRun(t, g, 4, run)
	if err != nil {
		t.Fatalf("Schedule error: %v", err)
	}
	if lateBeforeSlow.Load() {
		t.Error("test-late (stage barrier) started before build-slow finished")
	}
	want := slices.Repeat([]JobStatus{JobSucceeded}, len(g.Nodes))
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
}

func TestScheduleFailureSkipsDescendantsTransitively(t *testing.T) {
	t.Parallel()

	stages := []string{"build", "test", "deploy"}
	specs := []schedSpec{
		{name: "bad", stage: "build"},
		{name: "good", stage: "build", needs: []string{}},
		{name: "child", stage: "test", needs: []string{"bad"}},
		{name: "grandchild", stage: "deploy", needs: []string{"child"}},
		{name: "after-good", stage: "test", needs: []string{"good"}},
		{name: "after-good-2", stage: "deploy", needs: []string{"after-good"}},
		{name: "stage-barrier", stage: "deploy"},
	}

	for _, concurrency := range []int{1, 4} {
		t.Run(fmt.Sprintf("concurrency=%d", concurrency), func(t *testing.T) {
			t.Parallel()

			g := schedGraph(t, stages, specs)
			boom := errors.New("boom")
			var mu sync.Mutex
			var called []string

			run := func(_ context.Context, node int) error {
				mu.Lock()
				called = append(called, g.Nodes[node].Name)
				mu.Unlock()
				if g.Nodes[node].Name == "bad" {
					return boom
				}

				return nil
			}

			got, err := schedRun(t, g, concurrency, run)
			if err != nil {
				t.Fatalf("Schedule error: %v; a failed job is a status, not an error", err)
			}

			wantByName := map[string]JobStatus{
				"bad":           JobFailed,
				"good":          JobSucceeded,
				"child":         JobSkipped,
				"grandchild":    JobSkipped,
				"after-good":    JobSucceeded,
				"after-good-2":  JobSucceeded,
				"stage-barrier": JobSkipped,
			}
			if len(got) != len(g.Nodes) {
				t.Fatalf("len(statuses) = %d, want %d", len(got), len(g.Nodes))
			}
			gotByName := map[string]JobStatus{}
			for i, n := range g.Nodes {
				gotByName[n.Name] = got[i]
			}
			if diff := cmp.Diff(wantByName, gotByName); diff != "" {
				t.Errorf("statuses mismatch (-want +got):\n%s", diff)
			}

			slices.Sort(called)
			wantCalled := []string{"after-good", "after-good-2", "bad", "good"}
			if diff := cmp.Diff(wantCalled, called); diff != "" {
				t.Errorf("run calls mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScheduleSingleWorkerFollowsGraphOrder(t *testing.T) {
	t.Parallel()

	g := schedGraph(t, []string{"build", "test", "deploy"}, []schedSpec{
		{name: "deploy-1", stage: "deploy"},
		{name: "test-needs", stage: "test", needs: []string{"build-2"}},
		{name: "build-2", stage: "build"},
		{name: "test-1", stage: "test"},
		{name: "build-1", stage: "build"},
		{name: "deploy-2", stage: "deploy", needs: []string{"test-needs"}},
	})
	if len(g.Order) != len(g.Nodes) {
		t.Fatalf("len(g.Order) = %d, want %d", len(g.Order), len(g.Nodes))
	}

	var calls []int
	run := func(_ context.Context, node int) error {
		calls = append(calls, node)

		return nil
	}

	if _, err := schedRun(t, g, 1, run); err != nil {
		t.Fatalf("Schedule error: %v", err)
	}
	if diff := cmp.Diff(g.Order, calls); diff != "" {
		t.Errorf("run order differs from g.Order (-want +got):\n%s", diff)
	}
}

func TestScheduleBlocksTheStageOfACycleRulesNeedsClose(t *testing.T) {
	t.Parallel()

	tests := []struct {
		dir         string
		stages      []string
		specs       []schedSpec
		wantBlocked []string
	}{
		{
			dir:    "push.rules-needs-cycle",
			stages: []string{"build", "test"},
			specs: []schedSpec{
				{name: "p", stage: ".pre"},
				{name: "a", stage: "build", needs: []string{"b"}},
				{name: "b", stage: "build", needs: []string{"a"}},
				{name: "c", stage: "build"},
				{name: "d", stage: "test"},
			},
			wantBlocked: []string{"a", "b", "c", "d"},
		},
		{
			dir:    "push.rules-needs-cycle-no-pre",
			stages: []string{"build", "test"},
			specs: []schedSpec{
				{name: "a", stage: "build", needs: []string{"b"}},
				{name: "b", stage: "build", needs: []string{"a"}},
				{name: "c", stage: "build"},
				{name: "d", stage: "test"},
			},
			wantBlocked: []string{"a", "b", "c", "d"},
		},
		{
			dir:    "push.rules-needs-nocycle-no-pre",
			stages: []string{"build", "test"},
			specs: []schedSpec{
				{name: "a", stage: "build", needs: []string{"c"}},
				{name: "b", stage: "build", needs: []string{"c"}},
				{name: "c", stage: "build"},
				{name: "d", stage: "test"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.dir, func(t *testing.T) {
			t.Parallel()

			var answer []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			}
			path := "../../testdata/needs/oracle/level2/" + tc.dir + "/jobs.json"
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			if err := json.Unmarshal(data, &answer); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
			var pending []string
			for _, j := range answer {
				if j.Status == "pending" {
					pending = append(pending, j.Name)
				} else if j.Status != "created" {
					t.Fatalf("%s: job %s is %q, the table knows pending and created", path, j.Name, j.Status)
				}
			}
			slices.Sort(pending)

			g := schedGraph(t, tc.stages, tc.specs)
			var mu sync.Mutex
			var ran []string
			run := func(_ context.Context, node int) error {
				mu.Lock()
				ran = append(ran, g.Nodes[node].Name)
				mu.Unlock()

				return nil
			}
			plan := schedPlan(g, 1)
			for i, blocked := range CycleBlocked(g) {
				plan.Jobs[i].Blocked = blocked
			}
			got, err := schedRunPlan(t, g, plan, run)
			if err != nil {
				t.Fatalf("Schedule error: %v; a cycle that rules:needs closes is no error of the run", err)
			}

			gotBlocked := []string{}
			for i, n := range g.Nodes {
				switch got[i] {
				case JobBlocked:
					gotBlocked = append(gotBlocked, n.Name)
				case JobSucceeded:
				default:
					t.Errorf("job %s ends %v, want succeeded or blocked", n.Name, got[i])
				}
			}
			slices.Sort(gotBlocked)
			want := tc.wantBlocked
			if want == nil {
				want = []string{}
			}
			if diff := cmp.Diff(want, gotBlocked); diff != "" {
				t.Errorf("blocked jobs (-want +got):\n%s", diff)
			}

			if len(ran) < len(pending) {
				t.Fatalf("the run started %q, the instance started %q at once", ran, pending)
			}
			first := slices.Clone(ran[:len(pending)])
			slices.Sort(first)
			if diff := cmp.Diff(pending, first); diff != "" {
				t.Errorf("the jobs the run starts first against the jobs the instance made pending (-instance +glci):\n%s", diff)
			}
			if len(tc.wantBlocked) > 0 && len(ran) != len(pending) {
				t.Errorf("the run started %q, want only %q: the rest of a cycle's stage and the later ones stay created on the instance", ran, pending)
			}
		})
	}
}

func TestScheduleRejectsBadInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		g           *graph.Graph
		concurrency int
	}{
		{name: "zero concurrency", g: schedIndependent(t, 2), concurrency: 0},
		{name: "negative concurrency", g: schedIndependent(t, 2), concurrency: -3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int64
			run := func(context.Context, int) error {
				calls.Add(1)

				return nil
			}

			_, err := Schedule(context.Background(), tt.g, schedPlan(tt.g, tt.concurrency), run)
			if err == nil {
				t.Errorf("Schedule(concurrency=%d) error = nil, want error", tt.concurrency)
			}
			if got := calls.Load(); got != 0 {
				t.Errorf("run called %d times, want 0", got)
			}
		})
	}
}

func TestScheduleCancelStopsDispatchAndWaitsForRunning(t *testing.T) {
	t.Parallel()

	g := schedIndependent(t, 5)
	var started atomic.Int64
	var finished atomic.Int64
	var ran sync.Map
	both := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	run := func(_ context.Context, node int) error {
		ran.Store(node, true)
		if started.Add(1) == 2 {
			once.Do(func() { close(both) })
		}
		<-release
		finished.Add(1)

		return nil
	}

	type result struct {
		st  []JobStatus
		err error
	}
	done := make(chan result, 1)
	go func() {
		st, err := Schedule(ctx, g, schedPlan(g, 2), run)
		done <- result{st, err}
	}()

	schedWait(t, both, "two jobs to start")
	cancel()
	select {
	case r := <-done:
		t.Fatalf("Schedule returned %v before running jobs finished", r.err)
	default:
	}
	runtime.Gosched()
	close(release)

	var r result
	select {
	case r = <-done:
	case <-time.After(schedGuard):
		t.Fatal("Schedule did not return")
	}

	if !errors.Is(r.err, context.Canceled) {
		t.Errorf("Schedule error = %v, want context.Canceled", r.err)
	}
	if got := finished.Load(); got != 2 {
		t.Errorf("finished jobs at return = %d, want 2", got)
	}
	if got := started.Load(); got != 2 {
		t.Errorf("started jobs = %d, want 2", got)
	}
	var wantStatuses []JobStatus
	for i := range g.Nodes {
		if _, ok := ran.Load(i); ok {
			wantStatuses = append(wantStatuses, JobSucceeded)
		} else {
			wantStatuses = append(wantStatuses, JobNotRun)
		}
	}
	if diff := cmp.Diff(wantStatuses, r.st); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	if got := countStatus(r.st, JobNotRun); got != 3 {
		t.Errorf("JobNotRun count = %d, want 3", got)
	}
}

func TestScheduleCanceledBeforeStartRunsNothing(t *testing.T) {
	t.Parallel()

	g := schedIndependent(t, 3)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var calls atomic.Int64
	got, err := Schedule(ctx, g, schedPlan(g, 2), func(context.Context, int) error {
		calls.Add(1)

		return nil
	})

	if !errors.Is(err, context.Canceled) {
		t.Errorf("Schedule error = %v, want context.Canceled", err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("run called %d times, want 0", n)
	}
	want := slices.Repeat([]JobStatus{JobNotRun}, 3)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
}

func TestScheduleEmptyGraph(t *testing.T) {
	t.Parallel()

	g := schedGraph(t, []string{"test"}, nil)
	var calls atomic.Int64

	got, err := schedRun(t, g, 4, func(context.Context, int) error {
		calls.Add(1)

		return nil
	})
	if err != nil {
		t.Fatalf("Schedule error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("statuses = %v, want none", got)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("run called %d times, want 0", n)
	}
}

func countStatus(st []JobStatus, want JobStatus) int {
	n := 0
	for _, s := range st {
		if s == want {
			n++
		}
	}

	return n
}

func TestScheduleCancelAfterEveryNodeSettledReturnsNil(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		specs    []schedSpec
		cancelAt string
		failAt   string
		want     map[string]JobStatus
	}{
		{
			name: "cancel inside the last job",
			specs: []schedSpec{
				{name: "first", stage: "test"},
				{name: "last", stage: "deploy"},
			},
			cancelAt: "last",
			want:     map[string]JobStatus{"first": JobSucceeded, "last": JobSucceeded},
		},
		{
			name: "cancel inside a failing job whose descendants are skipped",
			specs: []schedSpec{
				{name: "bad", stage: "test"},
				{name: "child", stage: "deploy", needs: []string{"bad"}},
				{name: "grandchild", stage: "deploy", needs: []string{"child"}},
			},
			cancelAt: "bad",
			failAt:   "bad",
			want:     map[string]JobStatus{"bad": JobFailed, "child": JobSkipped, "grandchild": JobSkipped},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := schedGraph(t, []string{"test", "deploy"}, tt.specs)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			run := func(_ context.Context, node int) error {
				name := g.Nodes[node].Name
				if name == tt.cancelAt {
					cancel()
				}
				if name == tt.failAt {
					return errors.New("boom")
				}

				return nil
			}

			got, err := Schedule(ctx, g, schedPlan(g, 1), run)
			if err != nil {
				t.Errorf("Schedule error = %v, want nil: every node had a final status", err)
			}
			gotByName := map[string]JobStatus{}
			for i, n := range g.Nodes {
				gotByName[n.Name] = got[i]
			}
			if diff := cmp.Diff(tt.want, gotByName); diff != "" {
				t.Errorf("statuses mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func schedPlan(g *graph.Graph, concurrency int) Plan {
	return Plan{Concurrency: concurrency, Jobs: make([]JobPolicy, len(g.Nodes))}
}

const resNoise = 50 * time.Millisecond

type resResult struct {
	st  []JobStatus
	err error
}

func resBuild(t *testing.T, specs []whenSpec, groups map[string]string, concurrency int) (*graph.Graph, Plan) {
	t.Helper()

	g, plan := whenBuild(t, []string{"test", "deploy"}, specs, concurrency)
	for name, group := range groups {
		plan.Jobs[schedNode(t, g, name)].ResourceGroup = group
	}

	return g, plan
}

func resStart(ctx context.Context, g *graph.Graph, plan Plan, run RunJob) <-chan resResult {
	done := make(chan resResult, 1)
	go func() {
		st, err := Schedule(ctx, g, plan, run)
		done <- resResult{st, err}
	}()

	return done
}

func resFinish(t *testing.T, done <-chan resResult) resResult {
	t.Helper()

	select {
	case r := <-done:
		return r
	case <-time.After(schedGuard):
		t.Fatal("Schedule did not return")
	}

	return resResult{}
}

func resQuiet(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-ch:
		t.Fatal(what)
	case <-time.After(resNoise):
	}
}

func resSignals(g *graph.Graph) map[string]chan struct{} {
	m := map[string]chan struct{}{}
	for _, n := range g.Nodes {
		m[n.Name] = make(chan struct{})
	}

	return m
}

func resSpecs(stage string, names ...string) []whenSpec {
	out := make([]whenSpec, 0, len(names))
	for _, n := range names {
		out = append(out, whenSpec{name: n, stage: stage, when: model.WhenOnSuccess})
	}

	return out
}

func TestScheduleResourceGroupNeverRunsTwoJobsAtOnce(t *testing.T) {
	t.Parallel()

	g, plan := resBuild(t, resSpecs("test", "a", "b"), map[string]string{"a": "prod", "b": "prod"}, 4)
	entered := resSignals(g)
	release := make(chan struct{})
	var active, peak atomic.Int64

	run := func(_ context.Context, node int) error {
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		close(entered[g.Nodes[node].Name])
		<-release
		active.Add(-1)

		return nil
	}

	done := resStart(context.Background(), g, plan, run)
	first, second := "a", "b"
	select {
	case <-entered["a"]:
	case <-entered["b"]:
		first, second = "b", "a"
	case <-time.After(schedGuard):
		t.Fatal("no job entered the group")
	}
	resQuiet(t, entered[second], "second job of the group started while "+first+" held it")
	close(release)

	r := resFinish(t, done)
	if r.err != nil {
		t.Fatalf("Schedule error: %v", r.err)
	}
	if diff := cmp.Diff(slices.Repeat([]JobStatus{JobSucceeded}, 2), r.st); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	if got := peak.Load(); got != 1 {
		t.Errorf("peak active jobs in group = %d, want 1", got)
	}
}

func TestScheduleResourceGroupDoesNotBlockOthers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		groups map[string]string
	}{
		{name: "other group", groups: map[string]string{"holder": "g1", "other": "g2", "free": "g3"}},
		{name: "no group", groups: map[string]string{"holder": "g1"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g, plan := resBuild(t, resSpecs("test", "holder", "other", "free"), tt.groups, 4)
			entered := resSignals(g)
			release := make(chan struct{})

			run := func(_ context.Context, node int) error {
				close(entered[g.Nodes[node].Name])
				if g.Nodes[node].Name == "holder" {
					<-release
				}

				return nil
			}

			done := resStart(context.Background(), g, plan, run)
			for _, name := range []string{"holder", "other", "free"} {
				schedWait(t, entered[name], name+" to start beside the holder")
			}
			close(release)

			r := resFinish(t, done)
			if r.err != nil {
				t.Fatalf("Schedule error: %v", r.err)
			}
			if diff := cmp.Diff(slices.Repeat([]JobStatus{JobSucceeded}, 3), r.st); diff != "" {
				t.Errorf("statuses mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScheduleResourceGroupWaiterKeepsNoSlot(t *testing.T) {
	t.Parallel()

	g, plan := resBuild(t, resSpecs("test", "a", "b", "c"), map[string]string{"a": "g", "b": "g"}, 2)
	entered := resSignals(g)
	release := make(chan struct{})

	run := func(_ context.Context, node int) error {
		close(entered[g.Nodes[node].Name])
		if g.Nodes[node].Name == "a" {
			<-release
		}

		return nil
	}

	done := resStart(context.Background(), g, plan, run)
	schedWait(t, entered["a"], "a to start")
	schedWait(t, entered["c"], "c to start while b waits for the group")
	resQuiet(t, entered["b"], "b started while a held the group")
	close(release)

	r := resFinish(t, done)
	if r.err != nil {
		t.Fatalf("Schedule error: %v", r.err)
	}
	if diff := cmp.Diff(slices.Repeat([]JobStatus{JobSucceeded}, 3), r.st); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
}

func TestScheduleResourceGroupRunsInReadyOrder(t *testing.T) {
	t.Parallel()

	g, plan := resBuild(t, resSpecs("test", "a", "b", "c"), map[string]string{"a": "g", "b": "g", "c": "g"}, 4)
	var mu sync.Mutex
	var order []string

	run := func(_ context.Context, node int) error {
		mu.Lock()
		order = append(order, g.Nodes[node].Name)
		mu.Unlock()

		return nil
	}

	r := resFinish(t, resStart(context.Background(), g, plan, run))
	if r.err != nil {
		t.Fatalf("Schedule error: %v", r.err)
	}
	mu.Lock()
	defer mu.Unlock()
	if diff := cmp.Diff([]string{"a", "b", "c"}, order); diff != "" {
		t.Errorf("start order (-want +got):\n%s", diff)
	}
}

func TestScheduleResourceGroupReleasedByEveryOutcome(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		holderErr error
		wantA     JobStatus
	}{
		{name: "success", holderErr: nil, wantA: JobSucceeded},
		{name: "job failure", holderErr: ErrJobFailed, wantA: JobFailed},
		{name: "environment error", holderErr: errors.New("docker is gone"), wantA: JobFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g, plan := resBuild(t, resSpecs("test", "a", "b"), map[string]string{"a": "g", "b": "g"}, 4)
			var ran atomic.Int64

			run := func(_ context.Context, node int) error {
				ran.Add(1)
				if g.Nodes[node].Name == "a" {
					return tt.holderErr
				}

				return nil
			}

			r := resFinish(t, resStart(context.Background(), g, plan, run))
			if n := ran.Load(); n != 2 {
				t.Errorf("run called %d times, want 2: the group was not released", n)
			}
			if got := r.st[schedNode(t, g, "b")]; got != JobSucceeded {
				t.Errorf("status of b = %v, want JobSucceeded", got)
			}
			if got := r.st[schedNode(t, g, "a")]; got != tt.wantA {
				t.Errorf("status of a = %v, want %v", got, tt.wantA)
			}
		})
	}
}

func TestScheduleResourceGroupHeldBetweenRetryAttempts(t *testing.T) {
	t.Parallel()

	g, plan := resBuild(t, resSpecs("test", "a", "b"), map[string]string{"a": "g", "b": "g"}, 4)
	a := schedNode(t, g, "a")
	plan.Jobs[a].Retry = model.Retry{Max: 1}
	bEntered := make(chan struct{})
	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	run := func(ctx context.Context, node int) error {
		if node != a {
			record("b")
			close(bEntered)

			return nil
		}
		attempt := 0
		inner := func(context.Context) error {
			attempt++
			record(fmt.Sprintf("a:attempt%d", attempt))
			if attempt == 1 {
				return &JobFailure{Reason: ScriptFailure}
			}

			return nil
		}
		err := Attempts(ctx, plan.Jobs[node], inner, func(Retrying) {
			select {
			case <-bEntered:
				record("b started between attempts")
			case <-time.After(resNoise):
			}
		})
		record("a:done")

		return err
	}

	r := resFinish(t, resStart(context.Background(), g, plan, run))
	if r.err != nil {
		t.Fatalf("Schedule error: %v", r.err)
	}
	if diff := cmp.Diff(slices.Repeat([]JobStatus{JobSucceeded}, 2), r.st); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"a:attempt1", "a:attempt2", "a:done", "b"}
	if diff := cmp.Diff(want, events); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
}

func TestScheduleResourceGroupTakenWhenDelayedJobStarts(t *testing.T) {
	t.Parallel()

	specs := []whenSpec{
		{name: "holder", stage: "test", when: model.WhenOnSuccess},
		{name: "late", stage: "test", when: model.WhenDelayed, startIn: time.Minute},
	}
	g, plan := resBuild(t, specs, map[string]string{"holder": "g", "late": "g"}, 4)
	tick := make(chan time.Time, 1)
	var afterCalls atomic.Int64
	plan.After = func(d time.Duration) <-chan time.Time {
		afterCalls.Add(1)
		if d != time.Minute {
			t.Errorf("After(%v), want %v", d, time.Minute)
		}

		return tick
	}
	entered := resSignals(g)
	release := make(chan struct{})

	run := func(_ context.Context, node int) error {
		close(entered[g.Nodes[node].Name])
		if g.Nodes[node].Name == "holder" {
			<-release
		}

		return nil
	}

	done := resStart(context.Background(), g, plan, run)
	schedWait(t, entered["holder"], "holder to start")
	tick <- time.Time{}
	resQuiet(t, entered["late"], "delayed job started while the holder held the group")
	close(release)
	schedWait(t, entered["late"], "delayed job to start after the group was released")

	r := resFinish(t, done)
	if r.err != nil {
		t.Fatalf("Schedule error: %v", r.err)
	}
	if diff := cmp.Diff(slices.Repeat([]JobStatus{JobSucceeded}, 2), r.st); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	if n := afterCalls.Load(); n != 1 {
		t.Errorf("After called %d times, want 1", n)
	}
}

func TestScheduleResourceGroupCancelDropsWaiters(t *testing.T) {
	t.Parallel()

	g, plan := resBuild(t, resSpecs("test", "a", "b"), map[string]string{"a": "g", "b": "g"}, 4)
	entered := resSignals(g)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	run := func(_ context.Context, node int) error {
		close(entered[g.Nodes[node].Name])
		<-release

		return nil
	}

	done := resStart(ctx, g, plan, run)
	schedWait(t, entered["a"], "a to start")
	resQuiet(t, entered["b"], "b started while a held the group")
	cancel()
	close(release)

	r := resFinish(t, done)
	if !errors.Is(r.err, context.Canceled) {
		t.Errorf("Schedule error = %v, want context.Canceled", r.err)
	}
	if diff := cmp.Diff([]JobStatus{JobSucceeded, JobNotRun}, r.st); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	select {
	case <-entered["b"]:
		t.Error("b ran after cancel")
	default:
	}
}

func TestJobPoliciesMapsResourceGroup(t *testing.T) {
	t.Parallel()

	jobs := []model.ResolvedJob{
		{Job: &model.Job{ResourceGroup: "prod"}},
		{Job: &model.Job{}},
		{},
	}
	g := &graph.Graph{Nodes: []graph.Node{{Job: 2}, {Job: 0}, {Job: 1}}}

	got := JobPolicies(g, jobs)
	want := []string{"", "prod", ""}
	if len(got) != len(want) {
		t.Fatalf("policies = %d, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i].ResourceGroup != want[i] {
			t.Errorf("node %d: ResourceGroup = %q, want %q", i, got[i].ResourceGroup, want[i])
		}
	}
}
