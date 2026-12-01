package cli

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/tui"
)

func cancelFixture(t *testing.T, runner tuiRunner) (*cobra.Command, *screenRun, context.Context) {
	t.Helper()
	cmd := &cobra.Command{Use: "zzz"}
	cmd.SetContext(WithTUIRunner(context.Background(), runner))
	cmd.SetOut(io.Discard)
	cmd.SetIn(&emptyReader{})
	queue := newEventQueue()
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	return cmd, &screenRun{
		queue:  queue,
		queues: []*eventQueue{queue},
		wake:   make(chan struct{}, 1),
		quit:   make(chan struct{}),
		cancel: cancel,
	}, runCtx
}

type emptyReader struct{}

func (*emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

func within(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not happen within 10s", what)
	}
}

func TestScreenQuitBeforeTheEndCancelsTheRunAndKeepsItsCode(t *testing.T) {
	t.Parallel()

	want := errors.New("zzz run result")
	quit := func(context.Context, io.Reader, io.Writer, tui.Options) error { return nil }
	cmd, s, runCtx := cancelFixture(t, quit)
	cancelled := make(chan struct{})

	err := s.run(cmd, func() error {
		<-runCtx.Done()
		close(cancelled)

		return want
	})

	within(t, "the cancellation of the run", cancelled)
	if !errors.Is(err, want) {
		t.Errorf("why: ADR-0324 D3 q before the end cancels the run and the code is the run's result\nerr = %v, want %v", err, want)
	}
}

func TestScreenDoesNotCancelTheRunWhileItIsDrawn(t *testing.T) {
	t.Parallel()

	released := make(chan struct{})
	observed := make(chan bool, 1)
	var runCtx context.Context
	screen := func(context.Context, io.Reader, io.Writer, tui.Options) error {
		<-released

		return nil
	}
	cmd, s, ctx := cancelFixture(t, screen)
	runCtx = ctx

	err := s.run(cmd, func() error {
		observed <- runCtx.Err() == nil
		close(released)

		return nil
	})
	if err != nil {
		t.Fatalf("serve returned %v, want nil", err)
	}
	if !<-observed {
		t.Error("why: ADR-0324 D3 the run is cancelled only once the screen has returned\nthe context was already cancelled while the screen was open")
	}
	if runCtx.Err() == nil {
		t.Error("why: ADR-0324 D3 the context is released when the screen is closed, finished run or not\nthe context is still live after serve")
	}
}

func TestScreenQuitAfterTheEndJustCloses(t *testing.T) {
	t.Parallel()

	want := errors.New("zzz finished run")
	finished := make(chan struct{})
	screen := func(context.Context, io.Reader, io.Writer, tui.Options) error {
		<-finished

		return nil
	}
	cmd, s, _ := cancelFixture(t, screen)

	err := s.run(cmd, func() error {
		close(finished)

		return want
	})
	if !errors.Is(err, want) {
		t.Errorf("why: ADR-0324 D3 after the end the code is still the run's\nerr = %v, want %v", err, want)
	}
}
