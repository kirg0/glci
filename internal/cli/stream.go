package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/events"
)

type streamFile struct {
	what     string
	path     string
	f        *os.File
	err      error
	closed   bool
	reported bool
	watch    *watchedStream
}

// The path is relative to the process, not to -C: --json stands in for a shell redirection, ADR-0223
func createStream(path string) (*streamFile, error) {
	return createOutput("event stream", path)
}

func createOutput(what, path string) (*streamFile, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, outputError(what, path, err)
	}

	return &streamFile{what: what, path: path, f: f}, nil
}

func (s *streamFile) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.f.Write(p)
	if err != nil {
		s.err = err
	}

	return n, err
}

// A stream without pipeline_finished stays open: a panic unwinds through here before execute can end the stream
func (s *streamFile) finish(err error) error {
	if s == nil {
		return err
	}
	if s.watch == nil || s.watch.ended() {
		s.close()
	}
	if s.err != nil {
		s.reported = true
		failure := outputError(s.what, s.path, s.err)
		var reported ReportedError
		if errors.As(err, &reported) {
			return exitError{err: failure, outcome: CombinedOutcome(reported.Outcome, OutcomeEnvironment)}
		}

		return failure
	}

	return err
}

func (s *streamFile) close() {
	if s.closed {
		return
	}
	s.closed = true
	if closeErr := s.f.Close(); s.err == nil {
		s.err = closeErr
	}
}

func (s *streamFile) closeLate() error {
	s.close()
	if s.err != nil && !s.reported {
		s.reported = true

		return outputError(s.what, s.path, s.err)
	}

	return nil
}

func outputError(what, path string, err error) error {
	return fmt.Errorf("cannot write the %s to %q: %w", what, path, err)
}

type openStreamsKey struct{}

type openStreams struct {
	mu      sync.Mutex
	watched []*watchedStream
}

func withOpenStreams(ctx context.Context, open *openStreams) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}

	return context.WithValue(ctx, openStreamsKey{}, open)
}

func watchStream(cmd *cobra.Command, sink events.Sink, file *streamFile) events.Sink {
	ctx := cmd.Context()
	if ctx == nil {
		return sink
	}
	open, ok := ctx.Value(openStreamsKey{}).(*openStreams)
	if !ok {
		return sink
	}
	w := &watchedStream{sink: sink}
	if file != nil {
		file.watch = w
		w.file = file
	}
	open.mu.Lock()
	open.watched = append(open.watched, w)
	open.mu.Unlock()

	return w
}

func (o *openStreams) internalError(v any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	for _, w := range o.watched {
		w.internalError(v, now)
	}
}

func (o *openStreams) close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	var first error
	for _, w := range o.watched {
		if w.file == nil {
			continue
		}
		if err := w.file.closeLate(); err != nil && first == nil {
			first = err
		}
	}

	return first
}

type watchedStream struct {
	mu       sync.Mutex
	sink     events.Sink
	file     *streamFile
	started  bool
	since    time.Time
	finished bool
}

func (w *watchedStream) Emit(ev events.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch ev.Type {
	case events.TypeRunStarted:
		w.started, w.since, w.finished = true, ev.TS, false
	case events.TypePipelineFinished:
		w.finished = true
	}
	w.sink.Emit(ev)
}

func (w *watchedStream) ended() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.finished
}

// Without run_started the profile and the config hash are unknown, so the stream is left as it is
func (w *watchedStream) internalError(v any, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.started || w.finished {
		return
	}
	em := events.NewEmitter(w.sink, func() time.Time { return now })
	em.Emit(events.TypeError, events.Error{Message: fmt.Sprintf("internal error: %v", v)})
	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(OutcomeSecretStore),
		ExitCode:   ExitCode(OutcomeSecretStore),
		DurationMS: now.Sub(w.since).Milliseconds(),
		Counters:   map[string]int{},
	})
	w.finished = true
}
