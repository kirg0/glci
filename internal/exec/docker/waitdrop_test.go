//go:build docker

package docker

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/testfs"
)

func droppedWait(after time.Duration) client.ContainerWaitResult {
	errC := make(chan error, 1)
	time.AfterFunc(after, func() { errC <- io.ErrUnexpectedEOF })

	return client.ContainerWaitResult{Result: make(chan container.WaitResponse), Error: errC}
}

func dropFirstWaits(s *Session, drops int, after time.Duration) *[]container.WaitCondition {
	daemon := s.wait
	var conds []container.WaitCondition
	s.wait = func(ctx context.Context, cond container.WaitCondition) client.ContainerWaitResult {
		conds = append(conds, cond)
		if len(conds) <= drops {
			return droppedWait(after)
		}

		return daemon(ctx, cond)
	}

	return &conds
}

func TestRunWaitsAgainWhenTheDaemonDropsTheWait(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		script []string
		after  time.Duration
		want   int
	}{
		{name: "while the script runs", script: []string{"sleep 2", "exit 7"}, after: 300 * time.Millisecond, want: 7},
		{name: "after the script exited", script: []string{"exit 5"}, after: 2 * time.Second, want: 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := testClient(t)
			s := createJob(t, c, newSpec(t, testfs.TempDir(t)))
			conds := dropFirstWaits(s, 1, tc.after)

			code, err := s.Run(context.Background(), exec.PhaseScript, tc.script)
			if err != nil || code != tc.want {
				t.Fatalf("Run = (%d, %v), want (%d, nil): a dropped wait is not the job's failure", code, err, tc.want)
			}
			want := []container.WaitCondition{container.WaitConditionNextExit, container.WaitConditionNotRunning}
			if !slices.Equal(*conds, want) {
				t.Errorf("wait conditions = %v, want %v", *conds, want)
			}

			code, err = s.Run(context.Background(), exec.PhaseAfter, []string{"exit 3"})
			if err != nil || code != 3 {
				t.Errorf("after_script Run = (%d, %v), want (3, nil): the next phase waits for its own exit", code, err)
			}
		})
	}
}

func TestRunGivesUpWhenTheWaitKeepsDropping(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	s := createJob(t, c, newSpec(t, testfs.TempDir(t)))
	conds := dropFirstWaits(s, waitRetries+1, 10*time.Millisecond)

	code, err := s.Run(context.Background(), exec.PhaseScript, []string{"sleep 60"})
	if code != -1 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("Run = (%d, %v), want (-1, an error matching unexpected EOF)", code, err)
	}
	if len(*conds) != waitRetries+1 {
		t.Errorf("wait was asked %d times, want %d", len(*conds), waitRetries+1)
	}

	res, ierr := c.api.ContainerInspect(context.Background(), s.ID(), client.ContainerInspectOptions{})
	if ierr == nil && res.Container.State != nil && res.Container.State.Running {
		t.Errorf("container %s is still running after run gave up on the wait", s.ID())
	}
}
