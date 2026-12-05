package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

func TestCancellationCodeAgainstTheOtherOutcomes(t *testing.T) {
	t.Parallel()

	var diags errs.List
	diags.Addf("zzz.diag", errs.Position{File: "zzz.yml", Line: 1, Col: 1}, "zzz")
	crossing := []check.Outcome{{
		Spec:     check.Spec{ID: "zzz.check"},
		Severity: check.SeverityBlock,
		Result:   check.Result{Status: check.StatusFail},
	}}
	failed := app.CheckResult{ListResult: app.ListResult{LintResult: app.LintResult{Diags: diags}}}
	crossed := app.CheckResult{Checks: crossing, FailOn: config.FailOnBlock}
	both := app.CheckResult{ListResult: failed.ListResult, Checks: crossing, FailOn: config.FailOnBlock}
	canceled := fmt.Errorf("zzz: %w", context.Canceled)

	tests := []struct {
		name string
		res  app.CheckResult
		err  error
		want int
		why  string
	}{
		{"diagnostics only", failed, nil, 2, "control: the code 2 the cancellation overrides"},
		{"threshold only", crossed, nil, 4, "control: the code 4 the cancellation overrides"},
		{"cancellation only", app.CheckResult{}, canceled, 3, "SPEC §4.3 a cancelled command is code 3"},
		{"cancellation and diagnostics", failed, canceled, 3, "ADR-0377 D1: diagnostics of code 2 stay in the output, the code is 3"},
		{"cancellation and threshold", crossed, canceled, 3, "ADR-0377 D1: a threshold of code 4 stays in the output, the code is 3"},
		{"cancellation, diagnostics and threshold", both, canceled, 3, "ADR-0377 D1"},
	}
	for _, tc := range tests {
		if got := CombinedExitCode(checkOutcomes(tc.res, tc.err)...); got != tc.want {
			t.Errorf("why: %s\n%s: exit code = %d, want %d", tc.why, tc.name, got, tc.want)
		}
	}
}

func TestCancellationDoesNotOutrankTheSecretStore(t *testing.T) {
	t.Parallel()

	if got := CombinedExitCode(OutcomeEnvironment, OutcomeSecretStore); got != 5 {
		t.Errorf("why: SPEC §4.3 only code 5 outranks a cancelled command\nexit code of cancellation and store failure = %d, want 5", got)
	}
	if got := CombinedExitCode(OutcomeEnvironment, OutcomeConfigInvalid, OutcomeThreshold); got != 3 {
		t.Errorf("why: SPEC §4.3 the environment error outranks 2 and 4\nexit code = %d, want 3", got)
	}
}

type pipeGate struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func newPipeGate(t *testing.T) pipeGate {
	t.Helper()

	r, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })

	return pipeGate{r: r, w: w}
}

func TestCancelReaderReturnsTheContextErrorWhileTheInputIsSilent(t *testing.T) {
	t.Parallel()

	gate := newPipeGate(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		n   int
		err error
		at  time.Time
	}
	done := make(chan result, 1)
	go func() {
		n, err := cancelReader{ctx: ctx, r: gate.r}.Read(make([]byte, 8))
		done <- result{n, err, time.Now()}
	}()

	time.Sleep(50 * time.Millisecond)
	cancelledAt := time.Now()
	cancel()

	select {
	case got := <-done:
		if got.n != 0 || !errors.Is(got.err, context.Canceled) {
			t.Errorf("why: ADR-0377 D6 a read blocked on the terminal is abandoned on cancellation\nRead = %d, %v; want 0, %v", got.n, got.err, context.Canceled)
		}
		if took := got.at.Sub(cancelledAt); took > 2*time.Second {
			t.Errorf("why: SPEC §25.1 reaction to Ctrl-C is within 2 s\nRead returned %v after the cancellation", took)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Read still waits for input 20 s after the cancellation")
	}
}

func TestCancelReaderPassesTheBytesWhileTheContextIsLive(t *testing.T) {
	t.Parallel()

	got, err := io.ReadAll(cancelReader{ctx: t.Context(), r: strings.NewReader("zzz answer\n")})
	if err != nil || string(got) != "zzz answer\n" {
		t.Errorf("control: ReadAll = %q, %v; want the whole input and no error", got, err)
	}
}

func TestCancelReaderUnderACancelledContextReadsNothing(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	src := &countingReader{}
	n, err := cancelReader{ctx: ctx, r: src}.Read(make([]byte, 8))
	if n != 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("Read = %d, %v; want 0, %v", n, err, context.Canceled)
	}
	if src.reads != 0 {
		t.Errorf("why: nothing is asked of the terminal once the run is cancelled\nthe source was read %d times", src.reads)
	}
}

type countingReader struct{ reads int }

func (c *countingReader) Read([]byte) (int, error) {
	c.reads++

	return 0, io.EOF
}

const cancelLine = "glci: canceling the run\n"

func TestScreenQuitBeforeTheEndPrintsTheCancelLineOnce(t *testing.T) {
	t.Parallel()

	quit := func(context.Context, io.Reader, io.Writer, tui.Options) error { return nil }
	cmd, s, runCtx := cancelFixture(t, quit)
	var stderr strings.Builder
	cmd.SetErr(&stderr)

	err := s.run(cmd, func() error {
		<-runCtx.Done()

		return nil
	})
	if err != nil {
		t.Fatalf("run = %v, want nil", err)
	}
	if got := stderr.String(); got != cancelLine {
		t.Errorf("why: ADR-0377 D4 one line tells that the run is being cancelled\nstderr = %q, want %q", got, cancelLine)
	}
}

func TestScreenQuitAfterTheEndPrintsNothing(t *testing.T) {
	t.Parallel()

	var out <-chan events.Event
	screen := func(context.Context, io.Reader, io.Writer, tui.Options) error {
		for range out {
		}

		return nil
	}
	cmd, s, _ := cancelFixture(t, screen)
	out = s.queue.out
	var stderr strings.Builder
	cmd.SetErr(&stderr)

	if err := s.run(cmd, func() error { return nil }); err != nil {
		t.Fatalf("run = %v, want nil", err)
	}
	if got := stderr.String(); got != "" {
		t.Errorf("why: ADR-0377 D4 after the end of the run q is only a close\nstderr = %q, want nothing", got)
	}
}

func TestScreenPanicPrintsNoCancelLine(t *testing.T) {
	t.Parallel()

	boom := func(context.Context, io.Reader, io.Writer, tui.Options) error { panic("zzz screen") }
	cmd, s, runCtx := cancelFixture(t, boom)
	var stderr strings.Builder
	cmd.SetErr(&stderr)

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic of the screen was swallowed, want it raised again for execute")
			}
		}()
		_ = s.run(cmd, func() error {
			<-runCtx.Done()

			return nil
		})
	}()
	if got := stderr.String(); got != "" {
		t.Errorf("why: ADR-0377 D4 a screen that crashed did not take a q\nstderr = %q, want nothing", got)
	}
}
