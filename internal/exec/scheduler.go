package exec

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
)

type JobStatus int

const (
	JobNotRun JobStatus = iota
	JobSucceeded
	JobFailed
	JobSkipped
	JobManual
	// GitLab keeps such a job "created": it waits on an unplayed blocking manual ancestor
	JobBlocked
	JobFailedAllowed
	// SPEC §13.4
	JobResolvedNotRun
)

type JobPolicy struct {
	When                  model.When
	AllowFailure          bool
	AllowFailureExitCodes []int
	StartIn               time.Duration
	Played                bool
	Retry                 model.Retry
	ResourceGroup         string
	Bridge                bool
	Blocked               bool
}

type Plan struct {
	Concurrency int
	Jobs        []JobPolicy
	After       func(time.Duration) <-chan time.Time
	NoDelay     bool
}

type RunJob func(ctx context.Context, node int) error

// ErrJobFailed marks the job's own failure; any other error from a RunJob is the environment's
var ErrJobFailed = errors.New("job failed")

type finished struct {
	node int
	err  error
}

func JobPolicies(g *graph.Graph, jobs []model.ResolvedJob) []JobPolicy {
	out := make([]JobPolicy, len(g.Nodes))
	for i, n := range g.Nodes {
		j := jobs[n.Job]
		out[i] = JobPolicy{
			When:                  j.EffectiveWhen,
			AllowFailure:          j.EffectiveAllowFailure.Allowed && len(j.EffectiveAllowFailure.ExitCodes) == 0,
			AllowFailureExitCodes: j.EffectiveAllowFailure.ExitCodes,
			StartIn:               j.EffectiveStartIn,
		}
		if j.Job != nil {
			out[i].Bridge = j.Bridge()
			out[i].ResourceGroup = j.ResourceGroup
			if j.Retry != nil {
				out[i].Retry = *j.Retry
			}
		}
	}
	return out
}

func Schedule(ctx context.Context, g *graph.Graph, plan Plan, run RunJob) ([]JobStatus, error) {
	if plan.Concurrency < 1 {
		return nil, fmt.Errorf("concurrency must be at least 1, got %d", plan.Concurrency)
	}
	if len(plan.Jobs) != len(g.Nodes) {
		return nil, fmt.Errorf("plan has %d job policies for %d graph nodes", len(plan.Jobs), len(g.Nodes))
	}
	after := plan.After
	if after == nil {
		after = time.After
	}

	statuses := make([]JobStatus, len(g.Nodes))
	pending := make([]int, len(g.Nodes))
	succ := make([][]int, len(g.Nodes))
	for i, n := range g.Nodes {
		pending[i] = len(n.Needs)
		for _, p := range n.Needs {
			succ[p] = append(succ[p], i)
		}
	}
	blocked := make([]bool, len(g.Nodes))
	for i := range blocked {
		blocked[i] = plan.Jobs[i].Blocked
		if blocked[i] {
			statuses[i] = JobBlocked
		}
	}

	var ready []int
	byStage := func(a, b int) int {
		if sa, sb := g.Nodes[a].Stage, g.Nodes[b].Stage; sa != sb {
			return sa - sb
		}
		return a - b
	}
	push := func(i int) {
		pos, _ := slices.BinarySearchFunc(ready, i, byStage)
		ready = slices.Insert(ready, pos, i)
	}

	stop := make(chan struct{})
	defer close(stop)
	fired := make(chan int)
	timers := 0
	place := func(i int) bool {
		v := decide(g.Nodes[i], plan.Jobs[i], statuses, plan.Jobs)
		if plan.Jobs[i].Bridge && (v == verdictRun || v == verdictDelay) {
			statuses[i] = JobResolvedNotRun
			return true
		}
		switch v {
		case verdictRun:
			push(i)
		case verdictDelay:
			if plan.NoDelay {
				push(i)

				break
			}
			timers++
			wake := after(plan.Jobs[i].StartIn)
			go func() {
				select {
				case <-wake:
					select {
					case fired <- i:
					case <-stop:
					}
				case <-stop:
				}
			}()
		case verdictSkip:
			statuses[i] = JobSkipped
			return true
		case verdictManual:
			statuses[i] = JobManual
			return true
		case verdictBlock:
			statuses[i] = JobBlocked
			return true
		}
		return false
	}

	// Own stack, not recursion: needs chains come from untrusted YAML, SPEC §24
	settle := func(i int) {
		for stack := []int{i}; len(stack) > 0; {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, s := range succ[top] {
				pending[s]--
				if pending[s] == 0 && !blocked[s] && place(s) {
					stack = append(stack, s)
				}
			}
		}
	}
	var roots []int
	for i := range g.Nodes {
		if pending[i] == 0 && !blocked[i] {
			roots = append(roots, i)
		}
	}
	for _, i := range roots {
		if place(i) {
			settle(i)
		}
	}

	held := map[string]bool{}
	free := func(i int) bool { return !held[plan.Jobs[i].ResourceGroup] }
	done := make(chan finished, plan.Concurrency)
	running := 0
	abandoned := false
	for {
		for running < plan.Concurrency && ctx.Err() == nil {
			k := slices.IndexFunc(ready, free)
			if k < 0 {
				break
			}
			i := ready[k]
			ready = slices.Delete(ready, k, k+1)
			if grp := plan.Jobs[i].ResourceGroup; grp != "" {
				held[grp] = true
			}
			running++
			go func() { done <- finished{i, run(ctx, i)} }()
		}
		if ctx.Err() != nil && timers > 0 {
			abandoned = true
			timers = 0
		}
		if running == 0 && timers == 0 {
			break
		}
		var wakes <-chan int
		var canceled <-chan struct{}
		if timers > 0 {
			wakes, canceled = fired, ctx.Done()
		}
		select {
		case f := <-done:
			running--
			delete(held, plan.Jobs[f.node].ResourceGroup)
			statuses[f.node] = jobStatus(plan.Jobs[f.node], f.err)
			settle(f.node)
		case i := <-wakes:
			timers--
			push(i)
		case <-canceled:
		}
	}
	if len(ready) > 0 || abandoned {
		return statuses, ctx.Err()
	}

	return statuses, nil
}

// GitLab stops processing at the stage of a cycle: that stage and every later one stay created
func CycleBlocked(g *graph.Graph) []bool {
	pending := make([]int, len(g.Nodes))
	succ := make([][]int, len(g.Nodes))
	var ready []int
	for i, n := range g.Nodes {
		pending[i] = len(n.Needs)
		for _, p := range n.Needs {
			succ[p] = append(succ[p], i)
		}
		if pending[i] == 0 {
			ready = append(ready, i)
		}
	}
	for len(ready) > 0 {
		i := ready[len(ready)-1]
		ready = ready[:len(ready)-1]
		for _, s := range succ[i] {
			pending[s]--
			if pending[s] == 0 {
				ready = append(ready, s)
			}
		}
	}

	boundary, cyclic := 0, false
	for i, p := range pending {
		if p > 0 && (!cyclic || g.Nodes[i].Stage < boundary) {
			boundary, cyclic = g.Nodes[i].Stage, true
		}
	}
	if !cyclic {
		return nil
	}
	out := make([]bool, len(g.Nodes))
	for i, n := range g.Nodes {
		out[i] = n.Stage >= boundary
	}

	return out
}
