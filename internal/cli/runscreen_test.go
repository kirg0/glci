package cli_test

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/term"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

const delayedConfig = "stages: [build]\nzzz-delayed:\n  stage: build\n  script: [x]\n  when: delayed\n  start_in: 1 hour\n"

func TestRunQuitBeforeTheEndCancelsTheRun(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, delayedConfig)
	var seen []events.Event
	quitAtChecksFinished := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
		for ev := range opts.Events {
			seen = append(seen, ev)
			if ev.Type == events.TypeChecksFinished {
				return nil
			}
		}

		return nil
	}
	done := make(chan cliRun, 1)
	go func() { done <- runCLIWithScreen(t, runArgs(dir), true, quitAtChecksFinished) }()

	select {
	case got := <-done:
		if got.code != 3 {
			t.Errorf("why: ADR-0324 D3, the code is the run's result, a run cut short is 3\nexit code = %d, want 3\nstderr: %s", got.code, got.stderr)
		}
		for _, ev := range seen {
			if ev.Type == events.TypePipelineFinished {
				t.Errorf("pipeline_finished came before the quit: the run was over already and the test proves nothing")
			}
		}
		if last := seen[len(seen)-1].Type; last != events.TypeChecksFinished {
			t.Errorf("the screen quit at %s, want checks_finished", last)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("why: ADR-0324 D3, q before the end cancels the run\nthe command did not return in 30s: a one hour start_in was waited out")
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestRunUnderTheScreenIsNonInteractiveOffATerminalStdin(t *testing.T) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		t.Skip("stdin is a terminal: the run would prompt for the master password; the case needs a stdin that is not one, as under go test in CI")
	}
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	verdict := func(t *testing.T, args []string) (string, int) {
		t.Helper()

		got := runCLI(t, args)
		store := checksByID(t, streamedChecks(t, got.stdout))["sec.store"]
		if store.Severity != "block" {
			t.Fatalf("sec.store at %q (%q), want block: the fixture does not reach the collapse", store.Severity, store.Detail)
		}

		return store.verdict(), got.code
	}

	dir := checkStoreDir(t, checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1"}))
	control, controlCode := verdict(t, checkArgs(dir, "--output", "json"))
	if control != "needs_input" || controlCode != 0 {
		t.Fatalf("control run of check without --non-interactive: sec.store %s, exit code %d, want needs_input and 0", control, controlCode)
	}

	want, wantCode := verdict(t, runArgs(dir, "--output", "json", "--non-interactive"))
	if want != "fail" {
		t.Fatalf("control run with --non-interactive: sec.store %s, want fail", want)
	}
	got, code := verdict(t, runArgs(dir, "--output", "json"))
	if got != want || code != wantCode {
		t.Errorf("why: ADR-0324 D7, stdin that is no terminal makes run non-interactive without the flag\nsec.store %s and exit code %d, want %s and %d", got, code, want, wantCode)
	}
}
