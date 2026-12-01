package app

import (
	"context"
	"errors"

	"github.com/kirg0/glci/internal/events"
)

type canceledError struct {
	err error
}

func (e canceledError) Error() string { return "canceled" }

func (e canceledError) Unwrap() error { return e.err }

// The error event goes out once per run: an error that already announced it passes through.
// A nil emitter announces nothing, so the caller that owns the stream announces it later
func canceled(ctx context.Context, em *events.Emitter, err error) error {
	if errors.As(err, new(canceledError)) {
		return err
	}
	if em == nil {
		return ctx.Err()
	}
	em.Emit(events.TypeError, events.Error{Message: "canceled"})

	return canceledError{err: ctx.Err()}
}
