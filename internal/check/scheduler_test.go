package check_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
)

const guard = 10 * time.Second

type calls struct {
	mu  sync.Mutex
	ran []check.ID
}

func (c *calls) record(id check.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ran = append(c.ran, id)
}

func (c *calls) sorted() []check.ID {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := slices.Clone(c.ran)
	slices.Sort(out)

	return out
}

func (c *calls) returning(id check.ID, r check.Result) func(context.Context, *check.Env) check.Result {
	return func(context.Context, *check.Env) check.Result {
		c.record(id)

		return r
	}
}

func step(id check.ID, sev check.Severity, run func(context.Context, *check.Env) check.Result, deps ...check.ID) check.Step {
	return check.Step{Check: check.Check{
		Spec:      check.Spec{ID: id, Title: string(id), Group: check.GroupEnvironment, Severity: sev, Scope: check.ScopeResolve, Implemented: run != nil},
		DependsOn: deps,
		Run:       run,
	}}
}

func skipped(st check.Step) check.Step {
	st.Skipped = true

	return st
}

type outcomeRow struct {
	ID       check.ID
	Severity check.Severity
	Status   check.Status
	Reason   check.SkipReason
	Detail   string
}

func rows(outcomes []check.Outcome) []outcomeRow {
	out := make([]outcomeRow, len(outcomes))
	for i, o := range outcomes {
		out[i] = outcomeRow{ID: o.Spec.ID, Severity: o.Severity, Status: o.Result.Status, Reason: o.Result.Reason, Detail: o.Result.Detail}
	}

	return out
}

var (
	pass       = check.Result{Status: check.StatusPass}
	fail       = check.Result{Status: check.StatusFail, Detail: "broken"}
	warn       = check.Result{Status: check.StatusWarn, Detail: "shaky"}
	needsInput = check.Result{Status: check.StatusNeedsInput, Detail: "give me"}
	notApplic  = check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "nothing here"}
)

const (
	block = check.SeverityBlock
	sWarn = check.SeverityWarn
	sInfo = check.SeverityInfo

	userSkippedDetail = "skipped by --skip-checks or checks.skip"
)

func passRow(id check.ID) outcomeRow {
	return outcomeRow{ID: id, Severity: block, Status: check.StatusPass}
}

func notImplementedRow(id check.ID) outcomeRow {
	r := check.NotImplemented()

	return outcomeRow{ID: id, Severity: block, Status: r.Status, Reason: r.Reason, Detail: r.Detail}
}

func TestRunGating(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		plan    func(c *calls) []check.Step
		want    []outcomeRow
		wantRan []check.ID
	}{
		{
			name: "pass lets the dependant run",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", block, c.returning("dep", pass)), step("user", block, c.returning("user", pass), "dep")}
			},
			want:    []outcomeRow{passRow("dep"), passRow("user")},
			wantRan: []check.ID{"dep", "user"},
		},
		{
			name: "block failure silences the dependant",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", block, c.returning("dep", fail)), step("user", block, c.returning("user", pass), "dep")}
			},
			want: []outcomeRow{
				{ID: "dep", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "user", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on dep, which failed"},
			},
			wantRan: []check.ID{"dep"},
		},
		{
			name: "silencing is transitive",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("a", block, c.returning("a", fail)),
					step("b", sInfo, c.returning("b", pass), "a"),
					step("c", block, c.returning("c", pass), "b"),
					step("d", block, c.returning("d", pass), "c"),
				}
			},
			want: []outcomeRow{
				{ID: "a", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "b", Severity: sInfo, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on a, which failed"},
				{ID: "c", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on b, which was skipped for a failed dependency"},
				{ID: "d", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on c, which was skipped for a failed dependency"},
			},
			wantRan: []check.ID{"a"},
		},
		{
			name: "one failed dependency among several is enough",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("ok", block, c.returning("ok", pass)),
					step("bad", block, c.returning("bad", fail)),
					step("user", block, c.returning("user", pass), "ok", "bad"),
				}
			},
			want: []outcomeRow{
				passRow("ok"),
				{ID: "bad", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "user", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on bad, which failed"},
			},
			wantRan: []check.ID{"bad", "ok"},
		},
		{
			name: "failure of a warn check does not silence",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", sWarn, c.returning("dep", fail)), step("user", block, c.returning("user", pass), "dep")}
			},
			want:    []outcomeRow{{ID: "dep", Severity: sWarn, Status: check.StatusFail, Detail: "broken"}, passRow("user")},
			wantRan: []check.ID{"dep", "user"},
		},
		{
			name: "failure of an info check does not silence",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", sInfo, c.returning("dep", fail)), step("user", block, c.returning("user", pass), "dep")}
			},
			want:    []outcomeRow{{ID: "dep", Severity: sInfo, Status: check.StatusFail, Detail: "broken"}, passRow("user")},
			wantRan: []check.ID{"dep", "user"},
		},
		{
			name: "warn of a block check does not silence",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", block, c.returning("dep", warn)), step("user", block, c.returning("user", pass), "dep")}
			},
			want:    []outcomeRow{{ID: "dep", Severity: block, Status: check.StatusWarn, Detail: "shaky"}, passRow("user")},
			wantRan: []check.ID{"dep", "user"},
		},
		{
			name: "needs input of a block check does not silence",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", block, c.returning("dep", needsInput)), step("user", block, c.returning("user", pass), "dep")}
			},
			want:    []outcomeRow{{ID: "dep", Severity: block, Status: check.StatusNeedsInput, Detail: "give me"}, passRow("user")},
			wantRan: []check.ID{"dep", "user"},
		},
		{
			name: "skip not_applicable does not silence",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", block, c.returning("dep", notApplic)), step("user", block, c.returning("user", pass), "dep")}
			},
			want: []outcomeRow{
				{ID: "dep", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "nothing here"},
				passRow("user"),
			},
			wantRan: []check.ID{"dep", "user"},
		},
		{
			name: "not implemented dependency does not silence",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("dep", block, nil), step("user", block, c.returning("user", pass), "dep")}
			},
			want:    []outcomeRow{notImplementedRow("dep"), passRow("user")},
			wantRan: []check.ID{"user"},
		},
		{
			name: "user skipped dependency does not silence and does not run",
			plan: func(c *calls) []check.Step {
				return []check.Step{skipped(step("dep", block, c.returning("dep", fail))), step("user", block, c.returning("user", pass), "dep")}
			},
			want: []outcomeRow{
				{ID: "dep", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: userSkippedDetail},
				passRow("user"),
			},
			wantRan: []check.ID{"user"},
		},
		{
			name: "not implemented link carries the silencing on",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("a", block, c.returning("a", fail)),
					step("b", block, nil, "a"),
					step("c", block, c.returning("c", pass), "b"),
				}
			},
			want: []outcomeRow{
				{ID: "a", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "b", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on a, which failed"},
				{ID: "c", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on b, which was skipped for a failed dependency"},
			},
			wantRan: []check.ID{"a"},
		},
		{
			name: "edge to a step outside the plan gates nothing",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("user", block, c.returning("user", pass), "absent")}
			},
			want:    []outcomeRow{passRow("user")},
			wantRan: []check.ID{"user"},
		},
		{
			name: "instant decisions rank user_skipped over depends_failed over not_implemented",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("a", block, c.returning("a", fail)),
					skipped(step("both", block, nil, "a")),
					skipped(step("skipped", block, c.returning("skipped", pass), "a")),
					step("absent", block, nil, "a"),
					step("gated", block, c.returning("gated", pass), "a"),
					step("idle", block, nil),
				}
			},
			want: []outcomeRow{
				{ID: "a", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "both", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: userSkippedDetail},
				{ID: "skipped", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: userSkippedDetail},
				{ID: "absent", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on a, which failed"},
				{ID: "gated", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on a, which failed"},
				notImplementedRow("idle"),
			},
			wantRan: []check.ID{"a"},
		},
		{
			name: "a panic is a failure that gates like one and nothing more",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("boom", block, func(context.Context, *check.Env) check.Result { panic("kaput") }),
					step("user", block, c.returning("user", pass), "boom"),
					step("bystander", block, c.returning("bystander", pass)),
				}
			},
			want: []outcomeRow{
				{ID: "boom", Severity: block, Status: check.StatusFail, Detail: "check panicked: kaput"},
				{ID: "user", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on boom, which failed"},
				passRow("bystander"),
			},
			wantRan: []check.ID{"bystander"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := &calls{}
			out, err := check.Run(context.Background(), tc.plan(c), &check.Env{}, check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
			if diff := cmp.Diff(tc.want, rows(out)); diff != "" {
				t.Errorf("outcomes (-want +got):\n%s", diff)
			}
			wantRan := slices.Clone(tc.wantRan)
			slices.Sort(wantRan)
			if diff := cmp.Diff(wantRan, c.sorted()); diff != "" {
				t.Errorf("checks that ran (-want +got):\n%s", diff)
			}
			for _, o := range out {
				decided := o.Result.Reason == check.SkipReasonUserSkipped ||
					o.Result.Reason == check.SkipReasonNotImplemented ||
					o.Result.Reason == check.SkipReasonDependsFailed
				if decided && o.Result.Duration != 0 {
					t.Errorf("%s decided without running has duration %v, want 0", o.Spec.ID, o.Result.Duration)
				}
			}
		})
	}
}

func TestRunTurnsBrokenChecksIntoFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		run        func(context.Context, *check.Env) check.Result
		wantDetail string
		prefixOnly bool
	}{
		{
			name:       "panic with a string",
			run:        func(context.Context, *check.Env) check.Result { panic("boom") },
			wantDetail: "check panicked: boom",
		},
		{
			name:       "panic with an error",
			run:        func(context.Context, *check.Env) check.Result { panic(errors.New("bad state")) },
			wantDetail: "check panicked: bad state",
		},
		{
			name:       "panic text folded onto one line",
			run:        func(context.Context, *check.Env) check.Result { panic("line one\nline two\r\n\tindented  end\n") },
			wantDetail: "check panicked: line one line two indented end",
		},
		{
			name: "panic with nil",
			run: func(context.Context, *check.Env) check.Result {
				panic(nil)
			},
			wantDetail: "check panicked: ",
			prefixOnly: true,
		},
		{
			name:       "zero status",
			run:        func(context.Context, *check.Env) check.Result { return check.Result{Detail: "forgot the status"} },
			wantDetail: "check returned no status",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := &calls{}
			plan := []check.Step{step("broken", block, tc.run), step("fine", block, c.returning("fine", pass))}
			out, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
			if len(out) != 2 {
				t.Fatalf("Run returned %d outcomes, want 2", len(out))
			}
			got := out[0].Result
			if got.Status != check.StatusFail {
				t.Errorf("status = %s, want fail", got.Status)
			}
			if got.Reason != check.SkipReasonNone {
				t.Errorf("reason = %q, want none", got.Reason)
			}
			if tc.prefixOnly {
				if !strings.HasPrefix(got.Detail, tc.wantDetail) {
					t.Errorf("detail = %q, want prefix %q", got.Detail, tc.wantDetail)
				}
			} else if got.Detail != tc.wantDetail {
				t.Errorf("detail = %q, want %q", got.Detail, tc.wantDetail)
			}
			if strings.ContainsAny(got.Detail, "\r\n") {
				t.Errorf("detail %q spans several lines", got.Detail)
			}
			if neighbour := out[1].Result; neighbour.Status != check.StatusPass || neighbour.Detail != "" {
				t.Errorf("neighbour = %+v, want a pass", out[1].Result)
			}
		})
	}
}

func TestRunKeepsPlanOrder(t *testing.T) {
	t.Parallel()

	const n = 5
	for round := range 20 {
		var (
			mu       sync.Mutex
			finished []check.ID
		)
		done := make([]chan struct{}, n)
		for i := range done {
			done[i] = make(chan struct{})
		}
		plan := make([]check.Step, n)
		want := make([]check.ID, n)
		for i := range n {
			id := check.ID("s" + string(rune('a'+i)))
			want[i] = id
			plan[i] = step(id, block, func(context.Context, *check.Env) check.Result {
				if i+1 < n {
					select {
					case <-done[i+1]:
					case <-time.After(guard):
						return check.Result{Status: check.StatusFail, Detail: "never released"}
					}
				}
				mu.Lock()
				finished = append(finished, id)
				mu.Unlock()
				close(done[i])

				return pass
			})
		}

		out, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{Parallelism: n})
		if err != nil {
			t.Fatalf("round %d: Run = %v", round, err)
		}
		got := make([]check.ID, len(out))
		for i, o := range out {
			got[i] = o.Spec.ID
			if o.Result.Status != check.StatusPass {
				t.Errorf("round %d: %s = %+v, want a pass", round, o.Spec.ID, o.Result)
			}
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("round %d: outcome order (-plan +got):\n%s", round, diff)
		}
		reversed := slices.Clone(want)
		slices.Reverse(reversed)
		if diff := cmp.Diff(reversed, finished); diff != "" {
			t.Fatalf("round %d: the test did not finish the checks in reverse (-want +got):\n%s", round, diff)
		}
	}
}

func TestRunHonoursTheParallelismLimit(t *testing.T) {
	t.Parallel()

	if got, want := check.DefaultParallelism(), min(8, runtime.NumCPU()); got != want {
		t.Errorf("DefaultParallelism() = %d, want min(8, NumCPU) = %d", got, want)
	}

	tests := []struct {
		name        string
		parallelism int
		limit       int
		steps       int
	}{
		{name: "one", parallelism: 1, limit: 1, steps: 4},
		{name: "two", parallelism: 2, limit: 2, steps: 7},
		{name: "three", parallelism: 3, limit: 3, steps: 9},
		{name: "above the plan size", parallelism: 16, limit: 16, steps: 5},
		{name: "zero is the default", parallelism: 0, limit: check.DefaultParallelism(), steps: check.DefaultParallelism() + 3},
		{name: "negative is the default", parallelism: -1, limit: check.DefaultParallelism(), steps: check.DefaultParallelism() + 3},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var inFlight, peak atomic.Int64
			started := make(chan struct{}, tc.steps)
			release := make(chan struct{}, tc.steps)
			plan := make([]check.Step, tc.steps)
			for i := range plan {
				id := check.ID("p" + string(rune('a'+i)))
				plan[i] = step(id, block, func(context.Context, *check.Env) check.Result {
					now := inFlight.Add(1)
					for {
						old := peak.Load()
						if now <= old || peak.CompareAndSwap(old, now) {
							break
						}
					}
					started <- struct{}{}
					<-release
					inFlight.Add(-1)

					return pass
				})
			}

			type result struct {
				out []check.Outcome
				err error
			}
			resc := make(chan result, 1)
			go func() {
				out, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{Parallelism: tc.parallelism})
				resc <- result{out, err}
			}()

			expect := min(tc.limit, tc.steps)
			released := 0
			for i := range tc.steps {
				select {
				case <-started:
				case <-time.After(guard):
					close(release)
					t.Fatalf("only %d of %d checks started; the scheduler stopped below %d running at once", i, tc.steps, expect)
				}
				if i+1 >= expect {
					release <- struct{}{}
					released++
				}
			}
			for ; released < tc.steps; released++ {
				release <- struct{}{}
			}

			res := <-resc
			if res.err != nil {
				t.Fatalf("Run = %v", res.err)
			}
			if len(res.out) != tc.steps {
				t.Errorf("Run returned %d outcomes, want %d", len(res.out), tc.steps)
			}
			if got := peak.Load(); got != int64(expect) {
				t.Errorf("peak checks in flight = %d, want %d", got, expect)
			}
		})
	}
}

func TestRunCancellation(t *testing.T) {
	t.Parallel()

	t.Run("cancelled mid-run", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &calls{}
		started := make(chan struct{})
		plan := []check.Step{
			step("running", block, func(ctx context.Context, _ *check.Env) check.Result {
				close(started)
				<-ctx.Done()
				c.record("running")

				return pass
			}),
			step("waiting", block, nil, "running"),
			step("queued", block, c.returning("queued", pass)),
		}

		type result struct {
			out []check.Outcome
			err error
		}
		resc := make(chan result, 1)
		go func() {
			out, err := check.Run(ctx, plan, &check.Env{}, check.RunOptions{Parallelism: 1})
			resc <- result{out, err}
		}()
		select {
		case <-started:
		case <-time.After(guard):
			t.Fatal("the first check never started")
		}
		cancel()

		res := <-resc
		if !errors.Is(res.err, context.Canceled) {
			t.Errorf("Run error = %v, want context.Canceled", res.err)
		}
		if diff := cmp.Diff([]outcomeRow{passRow("running")}, rows(res.out)); diff != "" {
			t.Errorf("outcomes (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]check.ID{"running"}, c.sorted()); diff != "" {
			t.Errorf("checks that ran (-want +got):\n%s", diff)
		}
	})

	t.Run("cancelled before the start", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := &calls{}
		plan := []check.Step{
			skipped(step("skipped", block, c.returning("skipped", pass))),
			step("absent", block, nil),
			step("runnable", block, c.returning("runnable", pass)),
		}

		out, err := check.Run(ctx, plan, &check.Env{}, check.RunOptions{})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run error = %v, want context.Canceled", err)
		}
		if len(out) != 0 {
			t.Errorf("Run returned %v, want no outcomes", rows(out))
		}
		if ran := c.sorted(); len(ran) != 0 {
			t.Errorf("checks ran after cancellation: %v", ran)
		}
	})

	t.Run("cancelled by the last check", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		plan := []check.Step{step("only", block, func(context.Context, *check.Env) check.Result {
			cancel()

			return pass
		})}

		out, err := check.Run(ctx, plan, &check.Env{}, check.RunOptions{})
		if err != nil {
			t.Errorf("Run error = %v, want nil: every step finished", err)
		}
		if diff := cmp.Diff([]outcomeRow{passRow("only")}, rows(out)); diff != "" {
			t.Errorf("outcomes (-want +got):\n%s", diff)
		}
	})

	t.Run("cancelled by a check before the rest", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &calls{}
		plan := []check.Step{
			step("first", block, func(context.Context, *check.Env) check.Result {
				cancel()

				return pass
			}),
			step("second", block, c.returning("second", pass)),
		}

		out, err := check.Run(ctx, plan, &check.Env{}, check.RunOptions{Parallelism: 1})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run error = %v, want context.Canceled", err)
		}
		if diff := cmp.Diff([]outcomeRow{passRow("first")}, rows(out)); diff != "" {
			t.Errorf("outcomes (-want +got):\n%s", diff)
		}
		if ran := c.sorted(); len(ran) != 0 {
			t.Errorf("checks ran after cancellation: %v", ran)
		}
	})
}

type fakeClock struct {
	elapsed atomic.Int64
}

func (c *fakeClock) now() time.Time {
	return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC).Add(time.Duration(c.elapsed.Load()))
}

func (c *fakeClock) advance(d time.Duration) { c.elapsed.Add(int64(d)) }

func TestRunMeasuresDurations(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	takes := func(d time.Duration, r check.Result) func(context.Context, *check.Env) check.Result {
		return func(context.Context, *check.Env) check.Result {
			clock.advance(d)
			r.Duration = time.Hour

			return r
		}
	}
	plan := []check.Step{
		step("seven", block, takes(7*time.Millisecond, pass)),
		step("failing", block, takes(42*time.Millisecond, fail)),
		step("gated", block, takes(time.Minute, pass), "failing"),
		step("absent", block, nil),
		skipped(step("skipped", block, takes(time.Minute, pass))),
		step("panics", block, func(context.Context, *check.Env) check.Result {
			clock.advance(5 * time.Millisecond)
			panic("late")
		}),
		step("statusless", block, takes(3*time.Millisecond, check.Result{})),
	}

	out, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{Parallelism: 1, Now: clock.now})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	got := make(map[check.ID]time.Duration, len(out))
	for _, o := range out {
		got[o.Spec.ID] = o.Result.Duration
	}
	want := map[check.ID]time.Duration{
		"seven":      7 * time.Millisecond,
		"failing":    42 * time.Millisecond,
		"gated":      0,
		"absent":     0,
		"skipped":    0,
		"panics":     5 * time.Millisecond,
		"statusless": 3 * time.Millisecond,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("durations (-want +got):\n%s", diff)
	}
}

func TestRunRefusesBrokenHandMadePlans(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		plan func(c *calls) []check.Step
		want string
	}{
		{
			name: "repeated id",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("a", block, c.returning("a", pass)), step("a", block, c.returning("a", pass))}
			},
			want: `check "a" is in the plan twice`,
		},
		{
			name: "cycle",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("free", block, c.returning("free", pass)),
					step("x", block, c.returning("x", pass), "y"),
					step("y", block, c.returning("y", pass), "x"),
				}
			},
			want: "checks [x y] depend on each other in a cycle",
		},
		{
			name: "self edge",
			plan: func(c *calls) []check.Step {
				return []check.Step{step("x", block, c.returning("x", pass), "x")}
			},
			want: "cycle",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := &calls{}
			out, err := check.Run(context.Background(), tc.plan(c), &check.Env{}, check.RunOptions{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Run error = %v, want one containing %q", err, tc.want)
			}
			if out != nil {
				t.Errorf("Run returned outcomes %v next to a refused plan", rows(out))
			}
			if ran := c.sorted(); len(ran) != 0 {
				t.Errorf("checks ran from a refused plan: %v", ran)
			}
		})
	}
}

func TestRunSurvivesGoexit(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	c := &calls{}
	plan := []check.Step{
		step("exits", block, func(context.Context, *check.Env) check.Result {
			clock.advance(4 * time.Millisecond)
			runtime.Goexit()

			return pass
		}),
		step("dependent", block, c.returning("dependent", pass), "exits"),
		step("bystander", block, c.returning("bystander", pass)),
	}

	type result struct {
		out []check.Outcome
		err error
	}
	resc := make(chan result, 1)
	go func() {
		out, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{Parallelism: 1, Now: clock.now})
		resc <- result{out, err}
	}()

	var res result
	select {
	case res = <-resc:
	case <-time.After(guard):
		t.Fatal("Run did not return after a check called runtime.Goexit")
	}
	if res.err != nil {
		t.Fatalf("Run = %v, want nil", res.err)
	}

	want := []outcomeRow{
		{ID: "exits", Severity: block, Status: check.StatusFail, Detail: "check exited without returning"},
		{ID: "dependent", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on exits, which failed"},
		passRow("bystander"),
	}
	if diff := cmp.Diff(want, rows(res.out)); diff != "" {
		t.Errorf("outcomes (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]check.ID{"bystander"}, c.sorted()); diff != "" {
		t.Errorf("checks that ran (-want +got):\n%s", diff)
	}
	if len(res.out) == 0 {
		t.Fatal("Run returned no outcomes")
	}
	if got := res.out[0].Result.Duration; got != 4*time.Millisecond {
		t.Errorf("duration of the exiting check = %v, want 4ms", got)
	}
}

func TestRunPassesEnvAndEmptyPlan(t *testing.T) {
	t.Parallel()

	env := &check.Env{}
	var seen atomic.Pointer[check.Env]
	plan := []check.Step{step("env", block, func(_ context.Context, e *check.Env) check.Result {
		seen.Store(e)

		return pass
	})}
	if _, err := check.Run(context.Background(), plan, env, check.RunOptions{}); err != nil {
		t.Fatalf("Run = %v", err)
	}
	if seen.Load() != env {
		t.Error("the check saw a different Env than the one Run was given")
	}

	out, err := check.Run(context.Background(), nil, env, check.RunOptions{})
	if err != nil || len(out) != 0 {
		t.Errorf("Run(empty plan) = %v, %v; want no outcomes and nil", out, err)
	}
}

func TestRunNonInteractiveCollapsesNeedsInput(t *testing.T) {
	t.Parallel()

	chain := func(sev check.Severity) func(c *calls) []check.Step {
		return func(c *calls) []check.Step {
			return []check.Step{
				step("dep", sev, c.returning("dep", needsInput)),
				step("user", block, c.returning("user", pass), "dep"),
				step("next", block, c.returning("next", pass), "user"),
			}
		}
	}
	mixed := func(c *calls) []check.Step {
		return []check.Step{
			step("p", block, c.returning("p", pass)),
			step("w", block, c.returning("w", warn)),
			step("f", sWarn, c.returning("f", fail)),
			step("n", block, c.returning("n", notApplic)),
			skipped(step("u", block, c.returning("u", needsInput))),
			step("x", block, nil),
			step("b", block, c.returning("b", fail)),
			step("g", block, c.returning("g", pass), "b"),
		}
	}
	mixedWant := []outcomeRow{
		passRow("p"),
		{ID: "w", Severity: block, Status: check.StatusWarn, Detail: "shaky"},
		{ID: "f", Severity: sWarn, Status: check.StatusFail, Detail: "broken"},
		{ID: "n", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "nothing here"},
		{ID: "u", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: userSkippedDetail},
		notImplementedRow("x"),
		{ID: "b", Severity: block, Status: check.StatusFail, Detail: "broken"},
		{ID: "g", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on b, which failed"},
	}
	unsilenced := func(sev check.Severity) []outcomeRow {
		return []outcomeRow{{ID: "dep", Severity: sev, Status: check.StatusFail, Detail: "give me"}, passRow("user"), passRow("next")}
	}

	tests := []struct {
		name           string
		why            string
		nonInteractive bool
		plan           func(c *calls) []check.Step
		want           []outcomeRow
		wantRan        []check.ID
	}{
		{
			name:           "block needs input fails and silences dependants transitively",
			why:            "ADR-0049: NeedsInput collapses into its severity; ADR-0185 D4: Fail at Block silences, depends_failed propagates",
			nonInteractive: true,
			plan:           chain(block),
			want: []outcomeRow{
				{ID: "dep", Severity: block, Status: check.StatusFail, Detail: "give me"},
				{ID: "user", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on dep, which failed"},
				{ID: "next", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on user, which was skipped for a failed dependency"},
			},
			wantRan: []check.ID{"dep"},
		},
		{
			name:    "control: interactive block needs input stays and silences nothing",
			why:     "ADR-0185 D4: NeedsInput does not silence; the collapse belongs to --non-interactive only",
			plan:    chain(block),
			want:    []outcomeRow{{ID: "dep", Severity: block, Status: check.StatusNeedsInput, Detail: "give me"}, passRow("user"), passRow("next")},
			wantRan: []check.ID{"dep", "next", "user"},
		},
		{
			name:           "warn needs input fails and silences nothing",
			why:            "ADR-0185 D4: Fail at Warn does not silence",
			nonInteractive: true,
			plan:           chain(sWarn),
			want:           unsilenced(sWarn),
			wantRan:        []check.ID{"dep", "next", "user"},
		},
		{
			name:           "info needs input fails and silences nothing",
			why:            "ADR-0185 D4: Fail at Info does not silence",
			nonInteractive: true,
			plan:           chain(sInfo),
			want:           unsilenced(sInfo),
			wantRan:        []check.ID{"dep", "next", "user"},
		},
		{
			name:           "other statuses pass through untouched",
			why:            "ADR-0049: only NeedsInput collapses; a user skip of a NeedsInput check is decided before it runs",
			nonInteractive: true,
			plan:           mixed,
			want:           mixedWant,
			wantRan:        []check.ID{"b", "f", "n", "p", "w"},
		},
		{
			name:    "control: the same statuses interactively",
			why:     "the row above must match the interactive run of the same plan",
			plan:    mixed,
			want:    mixedWant,
			wantRan: []check.ID{"b", "f", "n", "p", "w"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := &calls{}
			out, err := check.Run(context.Background(), tc.plan(c), &check.Env{}, check.RunOptions{NonInteractive: tc.nonInteractive})
			if err != nil {
				t.Fatalf("why: %s\nRun = %v, want nil", tc.why, err)
			}
			if diff := cmp.Diff(tc.want, rows(out)); diff != "" {
				t.Errorf("why: %s\noutcomes (-want +got):\n%s", tc.why, diff)
			}
			wantRan := slices.Clone(tc.wantRan)
			slices.Sort(wantRan)
			if diff := cmp.Diff(wantRan, c.sorted()); diff != "" {
				t.Errorf("why: %s\nchecks that ran (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunNonInteractiveCollapseKeepsTheAccount(t *testing.T) {
	t.Parallel()

	epoch := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	frozen := func() time.Time { return epoch }

	for _, sev := range []check.Severity{block, sWarn, sInfo} {
		for _, long := range []string{"", "FOO is declared nowhere in the configuration"} {
			t.Run(sev.String()+"/long="+long, func(t *testing.T) {
				t.Parallel()

				in := check.Result{Status: check.StatusNeedsInput, Detail: "FOO has no value", Long: long}
				plan := []check.Step{step("ask", sev, func(context.Context, *check.Env) check.Result { return in })}

				out, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{NonInteractive: true, Now: frozen})
				if err != nil || len(out) != 1 {
					t.Fatalf("Run = %v, %v; want one outcome and nil", out, err)
				}
				got := out[0]
				if !strings.Contains(got.Result.Long, "--non-interactive") {
					t.Errorf("long = %q, want it to name --non-interactive", got.Result.Long)
				}
				if long != "" && !strings.Contains(got.Result.Long, long) {
					t.Errorf("long = %q, want it to keep the check's own %q", got.Result.Long, long)
				}
				want := check.Outcome{
					Spec:     plan[0].Spec,
					Severity: sev,
					Result:   check.Result{Status: check.StatusFail, Reason: check.SkipReasonNone, Detail: "FOO has no value", Long: got.Result.Long},
				}
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("outcome (-want +got):\n%s", diff)
				}

				ctl, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{Now: frozen})
				if err != nil || len(ctl) != 1 {
					t.Fatalf("interactive Run = %v, %v; want one outcome and nil", ctl, err)
				}
				if diff := cmp.Diff(check.Outcome{Spec: plan[0].Spec, Severity: sev, Result: in}, ctl[0]); diff != "" {
					t.Errorf("interactive outcome (-want +got):\n%s", diff)
				}
			})
		}
	}
}

func TestRunNonInteractiveLeavesOtherResultsVerbatim(t *testing.T) {
	t.Parallel()

	epoch := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	frozen := func() time.Time { return epoch }
	const long = "the explanation of the check itself"

	for _, in := range []check.Result{
		{Status: check.StatusPass, Detail: "fine", Long: long},
		{Status: check.StatusWarn, Detail: "shaky", Long: long},
		{Status: check.StatusFail, Detail: "broken", Long: long},
		{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "nothing here", Long: long},
		{Status: check.StatusSkip, Reason: check.SkipReasonOffline, Detail: "offline", Long: long},
	} {
		t.Run(in.Status.String()+"/"+in.Reason.String(), func(t *testing.T) {
			t.Parallel()

			plan := []check.Step{step("other", block, func(context.Context, *check.Env) check.Result { return in })}
			out, err := check.Run(context.Background(), plan, &check.Env{}, check.RunOptions{NonInteractive: true, Now: frozen})
			if err != nil || len(out) != 1 {
				t.Fatalf("Run = %v, %v; want one outcome and nil", out, err)
			}
			if diff := cmp.Diff(in, out[0].Result); diff != "" {
				t.Errorf("result under --non-interactive (-want +got):\n%s", diff)
			}
		})
	}
}

type reports struct {
	mu  sync.Mutex
	log []string
}

func (r *reports) add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log = append(r.log, line)
}

func (r *reports) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.log)
}

func (r *reports) options(parallelism int) check.RunOptions {
	return check.RunOptions{
		Parallelism: parallelism,
		Started:     func(s check.Spec) { r.add("start " + string(s.ID)) },
		Settled:     func(o check.Outcome) { r.add(o.Result.Status.String() + " " + string(o.Spec.ID)) },
	}
}

func TestRunReportsInPlanOrderAtAnyParallelism(t *testing.T) {
	t.Parallel()

	want := []string{"start a", "pass a", "skip b", "start c", "fail c", "skip d", "skip e", "start f", "pass f"}
	for _, parallelism := range []int{1, 8} {
		for round := range 20 {
			c := &calls{}
			failed := check.Result{Status: check.StatusFail}
			plan := []check.Step{
				step("a", block, func(context.Context, *check.Env) check.Result {
					time.Sleep(time.Millisecond)

					return pass
				}),
				skipped(step("b", block, c.returning("b", pass))),
				step("c", block, c.returning("c", failed), "f"),
				step("d", block, c.returning("d", pass), "c"),
				step("e", block, nil),
				step("f", block, c.returning("f", pass)),
			}
			r := &reports{}
			if _, err := check.Run(t.Context(), plan, &check.Env{}, r.options(parallelism)); err != nil {
				t.Fatalf("Run = %v", err)
			}
			if diff := cmp.Diff(want, r.lines()); diff != "" {
				t.Fatalf("parallelism %d, round %d: reports (-want +got):\n%s", parallelism, round, diff)
			}
		}
	}
}

func TestRunReportsACheckBeforeTheLaterOnesFinish(t *testing.T) {
	t.Parallel()

	settled := make(chan struct{})
	plan := []check.Step{
		step("first", block, func(context.Context, *check.Env) check.Result { return pass }),
		step("last", block, func(context.Context, *check.Env) check.Result {
			select {
			case <-settled:
				return pass
			case <-time.After(guard):
				return check.Result{Status: check.StatusFail, Detail: "the first check was not reported while this one ran"}
			}
		}),
	}
	out, err := check.Run(t.Context(), plan, &check.Env{}, check.RunOptions{Parallelism: 2, Settled: func(o check.Outcome) {
		if o.Spec.ID == "first" {
			close(settled)
		}
	}})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if diff := cmp.Diff([]outcomeRow{passRow("first"), passRow("last")}, rows(out)); diff != "" {
		t.Errorf("outcomes (-want +got):\n%s", diff)
	}
}

func TestRunReportsTheFinishedChecksBehindACancelledOne(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	held := func(ctx context.Context, _ *check.Env) check.Result {
		<-ctx.Done()

		return check.Result{Status: check.StatusFail}
	}
	c := &calls{}
	plan := []check.Step{
		step("held", block, held),
		step("done", block, c.returning("done", pass)),
		step("held too", block, held),
		step("absent", block, nil),
		step("never", block, c.returning("never", pass), "held"),
	}
	r := &reports{}
	opts := r.options(8)
	finished := map[check.ID]bool{}
	opts.Completed = func(id check.ID) {
		finished[id] = true
		if finished["done"] && finished["absent"] {
			cancel()
		}
	}
	if _, err := check.Run(ctx, plan, &check.Env{}, opts); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if diff := cmp.Diff([]string{"start held", "start done", "pass done", "skip absent"}, r.lines()); diff != "" {
		t.Errorf("reports (-want +got):\n%s", diff)
	}
}
