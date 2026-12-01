package check_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/check"
)

type ctxBoundGit struct {
	live     atomic.Int64
	started  chan struct{}
	finished chan struct{}
	deadline atomic.Bool
}

func newHangingGit() *ctxBoundGit {
	return &ctxBoundGit{started: make(chan struct{}), finished: make(chan struct{})}
}

func (g *ctxBoundGit) Run(ctx context.Context, _ string, _ ...string) (string, error) {
	g.live.Add(1)
	defer g.live.Add(-1)
	if _, ok := ctx.Deadline(); ok {
		g.deadline.Store(true)
	}
	close(g.started)
	<-ctx.Done()
	close(g.finished)

	return "", ctx.Err()
}

func TestGitProbeHandsItsContextToTheRunner(t *testing.T) {
	t.Parallel()

	git := newHangingGit()
	env := check.NewEnv(check.EnvOptions{Root: testRoot, Git: git})
	ctx, cancel := context.WithCancel(t.Context())
	returned := make(chan check.Result, 1)
	go func() { returned <- envCheck(t, check.EnvGitDirty).Run(ctx, env) }()

	select {
	case <-git.started:
	case <-time.After(10 * time.Second):
		t.Fatal("git was never asked")
	}
	cancel()

	cancelledAt := time.Now()
	select {
	case <-returned:
		if took := time.Since(cancelledAt); took > 2*time.Second {
			t.Errorf("why: SPEC §25.1 the check returns within 2 s of Ctrl-C\nreturned after %v", took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the check still waits for git 10 s after its context was cancelled")
	}
	if !git.deadline.Load() {
		t.Error("why: SPEC §25.2 the port gets the context of the probe, which carries the class timeout\nthe runner saw a context without a deadline")
	}

	select {
	case <-git.finished:
	case <-time.After(40 * time.Second):
		t.Fatalf("why: the probe context ends with the class timeout and the git call ends with it\n%d git calls are still alive 40 s after the start", git.live.Load())
	}
	deadline := time.After(10 * time.Second)
	for git.live.Load() != 0 {
		select {
		case <-deadline:
			t.Fatalf("live git calls = %d after the class timeout, want 0", git.live.Load())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
