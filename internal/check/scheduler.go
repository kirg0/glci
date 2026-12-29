package check

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	maxParallelism    = 8
	connectionsBudget = 30 * time.Second
)

var errConnectionsBudget = fmt.Errorf("the %s budget of network checks ran out", connectionsBudget)

func DefaultParallelism() int {
	return min(maxParallelism, runtime.NumCPU())
}

type RunOptions struct {
	Parallelism    int
	Now            func() time.Time
	NonInteractive bool
	Completed      func(ID)
	// Both are called in plan order from the goroutine of Run, Started only for a check that runs
	Started func(Spec)
	Settled func(Outcome)
}

type Outcome struct {
	Spec     Spec
	Severity Severity
	Result   Result
}

func effectiveSeverity(s Spec) Severity {
	return s.Severity
}

func Run(ctx context.Context, plan []Step, env *Env, opts RunOptions) ([]Outcome, error) {
	g, err := newGraph(plan)
	if err != nil {
		return nil, err
	}

	limit := opts.Parallelism
	if limit <= 0 {
		limit = DefaultParallelism()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	s := &scheduler{plan: plan, graph: g, results: make([]Result, len(plan)), done: make([]bool, len(plan)), nonInteractive: opts.NonInteractive, completed: opts.Completed}
	s.launched = make([]bool, len(plan))
	s.onStarted, s.onSettled = opts.Started, opts.Settled
	s.asTemplate = env != nil && env.opts.AsTemplate
	for i, p := range g.pending {
		if p == 0 {
			s.ready = append(s.ready, i)
		}
	}

	type completion struct {
		step        int
		result      Result
		interrupted bool
	}
	finished := make(chan completion, len(plan))
	running := 0
	var connections context.Context

	for ctx.Err() == nil {
		for len(s.ready) > 0 && ctx.Err() == nil {
			i := s.ready[0]
			if r, decided := s.decide(i); decided {
				s.ready = s.ready[1:]
				s.complete(i, r)

				continue
			}
			if running == limit {
				break
			}
			s.ready = s.ready[1:]
			running++
			s.launched[i] = true
			s.report()
			stepCtx := ctx
			if asksConnections(plan[i].Check, env) {
				if connections == nil {
					var cancel context.CancelFunc
					connections, cancel = context.WithTimeoutCause(ctx, connectionsBudget, errConnectionsBudget)
					defer cancel()
				}
				stepCtx = connections
			}
			go runOne(stepCtx, plan[i].Check, env, now, func(r Result) {
				finished <- completion{step: i, result: r, interrupted: ctx.Err() != nil && r.Status != StatusPass}
			})
		}
		if running == 0 {
			break
		}
		select {
		case c := <-finished:
			running--
			if !c.interrupted {
				s.complete(c.step, c.result)
			}
		case <-ctx.Done():
		}
	}

	for ; running > 0; running-- {
		if c := <-finished; !c.interrupted {
			s.complete(c.step, c.result)
		}
	}
	s.reportRest()

	outcomes := make([]Outcome, 0, len(plan))
	for i := range plan {
		if s.done[i] {
			outcomes = append(outcomes, s.outcome(i))
		}
	}
	if len(outcomes) < len(plan) {
		return outcomes, ctx.Err()
	}

	return outcomes, nil
}

func asksConnections(c Check, env *Env) bool {
	return c.Group == GroupConnections && c.Resources != nil && len(c.Resources(env)) > 0
}

type graph struct {
	deps       [][]int
	dependants [][]int
	pending    []int
}

func newGraph(plan []Step) (*graph, error) {
	pos := make(map[ID]int, len(plan))
	for i, st := range plan {
		if _, dup := pos[st.ID]; dup {
			return nil, fmt.Errorf("check %q is in the plan twice", st.ID)
		}
		pos[st.ID] = i
	}

	g := &graph{deps: make([][]int, len(plan)), dependants: make([][]int, len(plan)), pending: make([]int, len(plan))}
	for i, st := range plan {
		for _, dep := range st.DependsOn {
			j, ok := pos[dep]
			if !ok {
				continue
			}
			g.deps[i] = append(g.deps[i], j)
			g.dependants[j] = append(g.dependants[j], i)
			g.pending[i]++
		}
	}

	pending := slices.Clone(g.pending)
	queue := make([]int, 0, len(plan))
	for i, p := range pending {
		if p == 0 {
			queue = append(queue, i)
		}
	}
	for k := 0; k < len(queue); k++ {
		for _, d := range g.dependants[queue[k]] {
			pending[d]--
			if pending[d] == 0 {
				queue = append(queue, d)
			}
		}
	}
	if len(queue) < len(plan) {
		var cyclic []ID
		for i, p := range pending {
			if p > 0 {
				cyclic = append(cyclic, plan[i].ID)
			}
		}

		return nil, fmt.Errorf("checks %v depend on each other in a cycle", cyclic)
	}

	return g, nil
}

type scheduler struct {
	plan    []Step
	graph   *graph
	results []Result
	done    []bool
	ready   []int

	nonInteractive bool
	asTemplate     bool
	completed      func(ID)

	launched  []bool
	next      int
	announced bool
	onStarted func(Spec)
	onSettled func(Outcome)
}

func (s *scheduler) outcome(i int) Outcome {
	return Outcome{Spec: s.plan[i].Spec, Severity: effectiveSeverity(s.plan[i].Spec), Result: s.results[i]}
}

func (s *scheduler) report() {
	for s.next < len(s.plan) && s.done[s.next] {
		s.settle()
	}
	if s.next < len(s.plan) {
		s.announce()
	}
}

// A cancelled run leaves holes in the plan: the finished checks behind them still settle
func (s *scheduler) reportRest() {
	for s.next < len(s.plan) {
		if s.done[s.next] {
			s.settle()

			continue
		}
		s.advance()
	}
}

func (s *scheduler) announce() {
	if !s.launched[s.next] || s.announced {
		return
	}
	s.announced = true
	if s.onStarted != nil {
		s.onStarted(s.plan[s.next].Spec)
	}
}

func (s *scheduler) settle() {
	s.announce()
	if s.onSettled != nil {
		s.onSettled(s.outcome(s.next))
	}
	s.advance()
}

func (s *scheduler) advance() {
	s.next++
	s.announced = false
}

func (s *scheduler) decide(i int) (Result, bool) {
	st := s.plan[i]
	if st.Skipped {
		return Result{Status: StatusSkip, Reason: SkipReasonUserSkipped, Detail: "skipped by --skip-checks or checks.skip"}, true
	}

	for _, d := range s.graph.deps[i] {
		dep, r := s.plan[d], s.results[d]
		switch {
		case r.Status == StatusFail && effectiveSeverity(dep.Spec) == SeverityBlock:
			return dependsFailed(dep.Spec, st.Spec), true
		case r.Status == StatusSkip && r.Reason == SkipReasonDependsFailed:
			return Result{Status: StatusSkip, Reason: SkipReasonDependsFailed, Detail: fmt.Sprintf("depends on %s, which was skipped for a failed dependency", dep.ID)}, true
		}
	}

	if s.asTemplate && templateSkipOf(st.ID) == templateSkipAlways {
		return templateMode(), true
	}
	if st.Run == nil {
		return NotImplemented(), true
	}

	return Result{}, false
}

// The note speaks for dependants of the same group: sec.store explains private includes, not the data checks
func dependsFailed(dep, dependant Spec) Result {
	r := Result{Status: StatusSkip, Reason: SkipReasonDependsFailed, Detail: fmt.Sprintf("depends on %s, which failed", dep.ID)}
	if dep.DependentsNote != "" && dependant.Group == dep.Group {
		r.Long, r.Detail = r.Detail, dep.DependentsNote
	}

	return r
}

func (s *scheduler) complete(i int, r Result) {
	if s.nonInteractive && r.Status == StatusNeedsInput {
		r = collapseNeedsInput(r)
	}
	s.results[i] = r
	s.done[i] = true
	for _, d := range s.graph.dependants[i] {
		s.graph.pending[d]--
		if s.graph.pending[d] == 0 {
			s.ready = insertSorted(s.ready, d)
		}
	}
	if s.completed != nil {
		s.completed(s.plan[i].ID)
	}
	s.report()
}

const nonInteractiveNote = "input was not asked for: --non-interactive is set"

func collapseNeedsInput(r Result) Result {
	r.Status = StatusFail
	if r.Long == "" {
		r.Long = nonInteractiveNote
	} else {
		r.Long += "\n" + nonInteractiveNote
	}

	return r
}

func insertSorted(xs []int, v int) []int {
	at, _ := slices.BinarySearch(xs, v)

	return slices.Insert(xs, at, v)
}

func runOne(ctx context.Context, c Check, env *Env, now func() time.Time, report func(Result)) {
	start := now()
	var (
		res      Result
		returned bool
	)
	defer func() {
		v := recover()
		switch {
		case v != nil:
			res = Result{Status: StatusFail, Detail: oneLine(fmt.Sprintf("check panicked: %v", v))}
		case !returned:
			res = Result{Status: StatusFail, Detail: "check exited without returning"}
		case res.Status == 0:
			res = Result{Status: StatusFail, Detail: "check returned no status"}
		}
		res.Duration = now().Sub(start)
		report(res)
	}()

	res = c.Run(ctx, env)
	returned = true
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
