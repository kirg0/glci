package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

type initCancelTTY struct {
	*ssTTY
	cancel context.CancelFunc
	at     int
	calls  int
}

func (c *initCancelTTY) ReadPassword(prompt string) ([]byte, error) {
	if c.calls++; c.calls == c.at {
		c.cancel()
	}

	return c.ssTTY.ReadPassword(prompt)
}

func TestInitAsksTheURLThroughAskURL(t *testing.T) {
	t.Parallel()

	r := newInitRig(t).typing(initMaster, initMaster, "")
	// Stdin would answer something else: it must not be read
	r.in = "https://from-stdin.invalid\n"
	answer := []byte("  http://gitlab.invalid/  ")
	var prompts []string
	err := app.Init{
		Store: r.store(), Lint: r.lint, Git: r.git, Em: events.NewEmitter(nil, nil),
		AskURL: func(prompt string) ([]byte, error) {
			prompts = append(prompts, prompt)

			return answer, nil
		},
	}.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if diff := cmp.Diff([]string{"GitLab URL (empty to skip): "}, prompts); diff != "" {
		t.Errorf("prompts (-want +got):\n%s", diff)
	}
	if got := r.document().url(); got != "http://gitlab.invalid" {
		t.Errorf("url = %q", got)
	}
	if strings.Contains(r.prompt.String(), "GitLab URL") {
		t.Errorf("the question was printed besides being asked: %q", r.prompt.String())
	}
	if !slices.Equal(answer, make([]byte, len(answer))) {
		t.Errorf("why: the answer is cleared once read\nanswer = %q", answer)
	}
}

func TestInitAskURLFailureWritesNothing(t *testing.T) {
	t.Parallel()

	failure := errors.New("zzz no answer")
	r := newInitRig(t).typing(initMaster, initMaster)
	err := app.Init{
		Store: r.store(), Lint: r.lint, Git: r.git, Em: events.NewEmitter(nil, nil),
		AskURL: func(string) ([]byte, error) { return nil, failure },
	}.Run()
	if !errors.Is(err, failure) {
		t.Errorf("Run = %v, want the failure of the question", err)
	}
	r.assertNothingWritten("the URL question failed")
}

func TestInitCanceledAfterTheLastAnswerWritesNothing(t *testing.T) {
	t.Parallel()

	for _, token := range []string{initToken, ""} {
		t.Run("token="+token, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t).typing(initMaster, initMaster, token)
			r.in = "http://gitlab.invalid\n"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			store := r.store()
			tty := &initCancelTTY{ssTTY: r.tty, cancel: cancel, at: 3}
			store.Term = tty

			err := app.Init{Store: store, Lint: r.lint, Git: r.git, Em: events.NewEmitter(nil, nil), Ctx: ctx}.Run()

			if tty.calls != 3 {
				t.Fatalf("control: %d questions to the terminal, want 3", tty.calls)
			}
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Run = %v, want context.Canceled", err)
			}
			r.assertNothingWritten("canceled before the first write")
		})
	}
}
