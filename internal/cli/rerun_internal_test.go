package cli

import (
	"context"
	"io"
	"testing"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

func closedWithin(t *testing.T, what string, ch <-chan events.Event) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ch {
		}
	}()
	within(t, what, done)
}

func TestScreenRepeatAfterAPanicStartsNothing(t *testing.T) {
	t.Parallel()

	var queued <-chan events.Event
	var late <-chan events.Event
	ready := make(chan struct{})
	panicked := make(chan struct{})
	var s *screenRun
	screen := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
		queued = opts.Rerun("")
		close(ready)
		for range opts.Events {
		}
		closedWithin(t, "the closing of the queued repeat", queued)
		late = opts.Rerun("zzz")
		close(panicked)

		return nil
	}
	cmd, fixture, _ := cancelFixture(t, screen)
	s = fixture
	s.opts.Events = s.queue.out
	runs := 0

	got := func() (r any) {
		defer func() { r = recover() }()
		_ = s.repeat(cmd, func(string) error {
			runs++
			<-ready
			panic("zzz run broke")
		})

		return nil
	}()

	within(t, "the screen", panicked)
	if got != "zzz run broke" {
		t.Errorf("why: the panic of the run reaches execute\nrecovered %v", got)
	}
	if queued == nil {
		t.Error("setup: the repeat asked before the panic was refused")
	}
	if late != nil {
		t.Error("why: nobody runs a repeat after a panic, the screen must not wait for it\nRerun returned a channel")
	}
	if runs != 1 {
		t.Errorf("runs = %d, want 1", runs)
	}
}
