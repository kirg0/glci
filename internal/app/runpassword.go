package app

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

func RunMasterPassword(ctx context.Context, flagCommand, localCommand string, environ []string, nonInteractive bool, term secrets.Terminal) ([]byte, error) {
	return secrets.RunPassword(ctx, cmp.Or(flagCommand, localCommand), shellCommand, vars.LookupIn(environ), term, !nonInteractive)
}

const passwordCommandWaitDelay = time.Second

func shellCommand(ctx context.Context, command string) ([]byte, error) {
	cmd := shell(ctx, command)
	cmd.WaitDelay = passwordCommandWaitDelay
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	var out wipingBuffer
	cmd.Stdout = &out

	if err := cmd.Run(); err != nil {
		clear(out.b)

		return nil, err
	}

	return out.b, nil
}

type wipingBuffer struct {
	b []byte
}

func (w *wipingBuffer) Write(p []byte) (int, error) {
	w.reserve(len(p))
	w.b = append(w.b, p...)

	return len(p), nil
}

// ReadFrom keeps io.Copy in os/exec from staging the password in a buffer of its own that nobody wipes
func (w *wipingBuffer) ReadFrom(r io.Reader) (int64, error) {
	var total int64
	for {
		w.reserve(512)
		n, err := r.Read(w.b[len(w.b):cap(w.b)])
		w.b = w.b[:len(w.b)+n]
		total += int64(n)
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

func (w *wipingBuffer) reserve(n int) {
	if cap(w.b)-len(w.b) >= n {
		return
	}
	grown := make([]byte, len(w.b), 2*cap(w.b)+n)
	copy(grown, w.b)
	clear(w.b)
	w.b = grown
}
