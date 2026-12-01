package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/tui"
)

func WithTUIRunner(ctx context.Context, run func(ctx context.Context, in io.Reader, out io.Writer, opts tui.Options) error) context.Context {
	return context.WithValue(ctx, tuiRunnerKey{}, tuiRunner(run))
}

type TestQueue struct {
	Emit    func(events.Event)
	Close   func()
	Abandon func()
	Out     <-chan events.Event
}

func StartTestQueue() TestQueue {
	q := newEventQueue()
	go q.pump()

	return TestQueue{Emit: q.Emit, Close: q.close, Abandon: q.abandon, Out: q.out}
}

func ExecuteRoot(root *cobra.Command) int { return execute(root) }
