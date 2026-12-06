package check

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"
)

const maxParallelism = 8

func DefaultParallelism() int {
	return min(maxParallelism, runtime.NumCPU())
}

type RunOptions struct {
	Parallelism    int
	Now            func() time.Time
	NonInteractive bool
	Completed      func(ID)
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
			go runOne(ctx, plan[i].Check, env, now, func(r Result) {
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

	outcomes := make([]Outcome, 0, len(plan))
	for i, st := range plan {
		if s.done[i] {
			outcomes = append(outcomes, Outcome{Spec: st.Spec, Severity: effectiveSeverity(st.Spec), Result: s.results[i]})
		}
	}
	if len(outcomes) < len(plan) {
		return outcomes, ctx.Err()
	}

	return outcomes, nil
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
