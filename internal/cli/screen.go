package cli

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

const cancelingRun = "glci: canceling the run"

type tuiRunner func(ctx context.Context, in io.Reader, out io.Writer, opts tui.Options) error

type tuiRunnerKey struct{}

func tuiRunnerOf(ctx context.Context) tuiRunner {
	if run, ok := ctx.Value(tuiRunnerKey{}).(tuiRunner); ok {
		return run
	}

	return tui.Run
}

type screenRun struct {
	opts   tui.Options
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	pending int
	queue   *eventQueue
	queues  []*eventQueue
	reruns  []rerun
	late    bool
	dead    bool
	wake    chan struct{}
	quit    chan struct{}
	// Called once the run counts as over: the screen that learns the end from it may quit without canceling
	ended func()
}

type rerun struct {
	answers []tui.Answer
	job     string
	queue   *eventQueue
	late    bool
}

// The screen paints its marks as --output pretty does: lookOf colours no other form
func newScreenRun(cmd *cobra.Command, out io.Writer, start tui.ScreenID) (*screenRun, error) {
	l, err := lookOf(cmd, "pretty", out)
	if err != nil {
		return nil, err
	}
	graph, err := treeView(cmd)
	if err != nil {
		return nil, err
	}
	queue := newEventQueue()
	ctx, cancel := context.WithCancel(cmd.Context())

	return &screenRun{
		opts:   tui.Options{Start: start, Events: queue.out, Style: l.style, Depth: l.depth, TreeGraph: graph},
		ctx:    ctx,
		cancel: cancel,
		queue:  queue,
		queues: []*eventQueue{queue},
		wake:   make(chan struct{}, 1),
		quit:   make(chan struct{}),
	}, nil
}

func (s *screenRun) runContext(cmd *cobra.Command) context.Context {
	if s == nil || s.ctx == nil {
		return cmd.Context()
	}

	return s.ctx
}

func (s *screenRun) Emit(ev events.Event) {
	s.mu.Lock()
	q := s.queue
	s.mu.Unlock()
	q.Emit(ev)
}

// Straight to the screen: the sink of the run also feeds --json FILE, whose stream must not depend on the screen
func (s *screenRun) takeJobs(opts *app.LintOptions) {
	if s == nil {
		return
	}
	opts.OnJobs = func(group func(name string) []events.JobShown) {
		s.Emit(events.Event{Data: tui.JobDetails{Group: group}})
	}
}

type runResult struct {
	err      error
	panicked any
}

func (s *screenRun) run(cmd *cobra.Command, run func() error) error {
	return s.serve(cmd, func(rerun) error { return run() })
}

// Each answer set of the form starts one more run after the current one; the exit code is the last run's
func (s *screenRun) rerun(cmd *cobra.Command, run func([]tui.Answer) error) error {
	s.opts.Recheck = s.recheck

	return s.serve(cmd, func(r rerun) error { return run(r.answers) })
}

func (s *screenRun) repeat(cmd *cobra.Command, run func(job string) error) error {
	s.opts.Rerun = func(job string) <-chan events.Event { return s.enqueue(rerun{job: job}) }

	return s.serve(cmd, func(r rerun) error { return run(r.job) })
}

func (s *screenRun) recheck(answers []tui.Answer) <-chan events.Event {
	return s.enqueue(rerun{answers: answers})
}

func (s *screenRun) enqueue(r rerun) <-chan events.Event {
	s.mu.Lock()
	over := s.dead
	select {
	case <-s.quit:
		over = true
	default:
	}
	if over {
		s.mu.Unlock()
		tui.WipeAnswers(r.answers)

		return nil
	}
	q := newEventQueue()
	r.queue, r.late = q, !s.queues[len(s.queues)-1].drained()
	s.reruns = append(s.reruns, r)
	s.queues = append(s.queues, q)
	s.pending++
	s.mu.Unlock()
	go q.pump()
	select {
	case s.wake <- struct{}{}:
	default:
	}

	return q.out
}

// The exit code is the run's, not the screen's, ADR-0282; a panic of the run or of the screen is raised again here once both are over, where execute recovers it
func (s *screenRun) serve(cmd *cobra.Command, run func(rerun) error) error {
	first := s.queue
	s.mu.Lock()
	s.pending++
	s.mu.Unlock()
	done := make(chan runResult, 1)
	go func() { done <- s.runAll(run) }()
	go first.pump()

	drawn := s.draw(cmd)
	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	close(s.quit)
	s.mu.Lock()
	queues := s.queues
	s.mu.Unlock()
	if pending > 0 && drawn.panicked == nil {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), cancelingRun)
	}
	for _, q := range queues {
		q.abandon()
	}
	res := <-done
	s.mu.Lock()
	for _, r := range s.reruns {
		tui.WipeAnswers(r.answers)
	}
	s.reruns = nil
	s.mu.Unlock()
	if res.panicked != nil {
		panic(res.panicked)
	}
	if drawn.panicked != nil {
		panic(drawn.panicked)
	}
	drawErr := drawn.err
	if drawErr != nil {
		return fmt.Errorf("cannot draw the terminal interface: %w", drawErr)
	}

	return res.err
}

func (s *screenRun) runAll(run func(rerun) error) (res runResult) {
	defer func() {
		if res.panicked = recover(); res.panicked != nil {
			s.die()
		}
	}()
	var current rerun
	for {
		res.err = s.runOnce(run, current)
		tui.WipeAnswers(current.answers)
		next, ok := s.next()
		if !ok {
			return res
		}
		current = next
	}
}

// Nobody takes the queued reruns after a panic, and the screen would wait for their events forever
func (s *screenRun) die() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dead = true
	s.pending -= len(s.reruns)
	for _, r := range s.reruns {
		r.queue.close()
	}
}

func (s *screenRun) runOnce(run func(rerun) error, r rerun) error {
	s.mu.Lock()
	q := s.queue
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.pending--
		s.mu.Unlock()
		q.close()
		if s.ended != nil {
			s.ended()
		}
	}()

	return run(r)
}

func (s *screenRun) next() (rerun, bool) {
	for {
		select {
		case <-s.quit:
			return rerun{}, false
		default:
		}
		s.mu.Lock()
		if len(s.reruns) > 0 {
			r := s.reruns[0]
			s.reruns = s.reruns[1:]
			s.queue, s.late = r.queue, r.late
			s.mu.Unlock()

			return r, true
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-s.quit:
			return rerun{}, false
		}
	}
}

func (s *screenRun) answeredLate() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.late
}

func (s *screenRun) draw(cmd *cobra.Command) (res runResult) {
	defer func() { res.panicked = recover() }()
	ctx := cmd.Context()
	res.err = tuiRunnerOf(ctx)(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), s.opts)

	return res
}

// Emit never blocks, ADR-0056: the queue grows while the screen is slower than the run
type eventQueue struct {
	mu     sync.Mutex
	items  []events.Event
	closed bool
	sent   bool
	wake   chan struct{}
	stop   chan struct{}
	out    chan events.Event
}

func newEventQueue() *eventQueue {
	return &eventQueue{
		wake: make(chan struct{}, 1),
		stop: make(chan struct{}),
		out:  make(chan events.Event),
	}
}

func (q *eventQueue) Emit(ev events.Event) {
	q.mu.Lock()
	if !q.closed {
		q.items = append(q.items, ev)
	}
	q.mu.Unlock()
	q.signal()
}

func (q *eventQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

// drained tells that the screen took every event of a run that is over
func (q *eventQueue) drained() bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.sent
}

func (q *eventQueue) abandon() {
	close(q.stop)
}

func (q *eventQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *eventQueue) pump() {
	defer close(q.out)
	for {
		q.mu.Lock()
		items, closed := q.items, q.closed
		q.items = nil
		q.mu.Unlock()

		for _, ev := range items {
			select {
			case q.out <- ev:
			case <-q.stop:
				return
			}
		}
		if len(items) > 0 {
			continue
		}
		if closed {
			q.mu.Lock()
			q.sent = true
			q.mu.Unlock()

			return
		}
		select {
		case <-q.wake:
		case <-q.stop:
			return
		}
	}
}
