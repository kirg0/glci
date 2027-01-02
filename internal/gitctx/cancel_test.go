package gitctx_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/testfs"
)

const sleeperMode = "GLCI_TEST_GITCTX_SLEEPER"

func TestMain(m *testing.M) {
	if os.Getenv(sleeperMode) == "1" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCLIRunReturnsWhenTheContextIsCancelled(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv(sleeperMode, "1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := time.Now()
	time.AfterFunc(100*time.Millisecond, cancel)

	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := gitctx.CLI{Binary: self}.Run(ctx, testfs.TempDir(t), "zzz-sleep")
		done <- result{out, err}
	}()

	select {
	case got := <-done:
		if elapsed := time.Since(started); elapsed > 5*time.Second {
			t.Errorf("why: SPEC §25.1 reaction to Ctrl-C is within 2 s\nRun returned after %v", elapsed)
		}
		if !errors.Is(got.err, context.Canceled) {
			t.Errorf("why: a cancelled run is told apart from a git failure (ADR-0377)\nerr = %v (%T), want one wrapping context.Canceled", got.err, got.err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run still waits for a 30 s child 20 s after its context was cancelled")
	}
}

func TestCLIRunUnderACancelledContextReturnsAtOnce(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv(sleeperMode, "1")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	_, err = gitctx.CLI{Binary: self}.Run(ctx, testfs.TempDir(t), "zzz-sleep")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("why: a context cancelled before the call is the answer, not a git failure\nerr = %v, want one wrapping context.Canceled", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("why: a cancelled context starts no process to wait for\nRun returned after %v", elapsed)
	}
}

// git answers and exits at once, and its background sleep keeps the pipes open
func holdingGit(seconds string) []string {
	return []string{"-c", "alias.zzz-hold=!sleep " + seconds + " & echo answer", "zzz-hold"}
}

func TestCLIRunWaitsForTheOutputOfAGitThatHasExited(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	out, err := gitctx.CLI{}.Run(context.Background(), os.TempDir(), holdingGit("2")...)
	if err != nil || out != "answer\n" {
		t.Errorf("why: ADR-0343, a stalled machine reads the pipes late, and an error here turns rules:exists true\nRun = %q, %v; want %q, nil", out, err, "answer\n")
	}
}

func TestCLIRunCanceledWhileThePipesAreHeld(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(time.Second, cancel)
	started := time.Now()
	_, err := gitctx.CLI{}.Run(ctx, os.TempDir(), holdingGit("8")...)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("why: SPEC §25.1 reaction to Ctrl-C is within 2 s\nRun returned after %v", elapsed)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want one wrapping context.Canceled", err)
	}
}
