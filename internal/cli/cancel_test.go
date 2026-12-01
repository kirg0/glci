package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

const cancelLine = "glci: canceling the run\n"

const childEnv = "GLCI_TEST_CLI_CHILD"

func readStream(t *testing.T, path string) []streamLine {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the --json file: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("the --json file is empty")
	}
	var out []streamLine
	for i, raw := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		var l streamLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, raw)
		}
		out = append(out, l)
	}

	return out
}

func eventNames(lines []streamLine) []string {
	names := make([]string, len(lines))
	for i, l := range lines {
		names[i] = l.Event
	}

	return names
}

func requireCanceledStreamEnd(t *testing.T, lines []streamLine) {
	t.Helper()

	names := eventNames(lines)
	if len(lines) < 2 {
		t.Fatalf("the stream holds %d events, want at least the error and pipeline_finished: %v", len(lines), names)
	}
	if slices.Contains(names, string(events.TypeChecksFinished)) {
		t.Errorf("why: ADR-0377 D2 a cancelled run has no checks_finished\nevents: %v", names)
	}
	finished, canceled := lines[len(lines)-1], lines[len(lines)-2]
	if finished.Event != "pipeline_finished" || canceled.Event != "error" {
		t.Fatalf("why: ADR-0377 D2 the stream closes with error, then pipeline_finished\nlast two events = %s, %s; all: %v", canceled.Event, finished.Event, names)
	}

	var fin struct {
		Status   string `json:"status"`
		ExitCode int    `json:"exit_code"`
	}
	if err := json.Unmarshal(finished.Data, &fin); err != nil {
		t.Fatalf("pipeline_finished data: %v", err)
	}
	if fin.Status != "failed" || fin.ExitCode != 3 {
		t.Errorf("why: ADR-0377 D2 a cancelled run is failed with code 3\npipeline_finished = %s, %d; want failed, 3", fin.Status, fin.ExitCode)
	}

	var raw map[string]any
	if err := json.Unmarshal(canceled.Data, &raw); err != nil {
		t.Fatalf("error data: %v", err)
	}
	if code, ok := raw["code"]; !ok || code != "" {
		t.Errorf("why: ADR-0377 D2 the error of a cancellation has an empty code\ncode = %v (present %v)", code, ok)
	}
	if raw["message"] != "canceled" {
		t.Errorf("why: ADR-0377 D2 the message is the literal canceled\nmessage = %v", raw["message"])
	}
	if _, ok := raw["pos"]; ok {
		t.Errorf("why: ADR-0377 D2 the error of a cancellation has no position\npos = %v", raw["pos"])
	}
}

type hangingRemote struct {
	url     string
	arrived chan struct{}
}

func serveHangingRemote(t *testing.T) hangingRemote {
	t.Helper()

	arrived := make(chan struct{})
	var once sync.Once
	srv, _ := serveIncludes(t, func(_ http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(arrived) })
		<-r.Context().Done()
	})

	return hangingRemote{url: srv.URL, arrived: arrived}
}

func hangingConfig(url string) string {
	return "include:\n  - remote: " + url + "/ci/zzz.yml\nzzz_job:\n  stage: test\n  script:\n    - echo zzz\n"
}

func runUnderContext(ctx context.Context, t *testing.T, args []string) cliRun {
	t.Helper()

	var out, errOut strings.Builder
	root := newTree(t)
	root.SetArgs(askGitInRepos(pinVersion(args)))
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetContext(ctx)

	code := cli.ExecuteRoot(root)

	return ranCLI(code, out.String(), errOut.String())
}

func TestLintUnderACancelledRootContextEndsWithCode3(t *testing.T) {
	t.Parallel()

	remote := serveHangingRemote(t)
	dir := localTreeDir(t, map[string]string{".gitlab-ci.yml": hangingConfig(remote.url)})
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-remote.arrived:
		case <-ctx.Done():
			return
		}
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	done := make(chan cliRun, 1)
	go func() { done <- runUnderContext(ctx, t, []string{"lint", "-C", dir, "--json", file}) }()

	select {
	case got := <-done:
		if got.code != 3 {
			t.Errorf("why: ADR-0377 D1 a cancelled command is code 3\nexit code = %d, want 3\nstderr: %s", got.code, got.stderr)
		}
		requireCanceledStreamEnd(t, readStream(t, file))
	case <-time.After(30 * time.Second):
		t.Fatal("lint still waits for the server 30 s after the cancellation")
	}
}

func screenThatLeavesAtOnce(context.Context, io.Reader, io.Writer, tui.Options) error { return nil }

func TestCheckTUIQuitBeforeTheEndCancelsARunHangingOnTheNetwork(t *testing.T) {
	t.Parallel()

	remote := serveHangingRemote(t)
	dir := localTreeDir(t, map[string]string{".gitlab-ci.yml": hangingConfig(remote.url)})
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")

	done := make(chan cliRun, 1)
	go func() {
		done <- runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--json", file), true, screenThatLeavesAtOnce)
	}()

	select {
	case got := <-done:
		if got.code != 3 {
			t.Errorf("why: ADR-0377 D3 q before the end cancels the run, code 3\nexit code = %d, want 3\nstderr: %s", got.code, got.stderr)
		}
		if !strings.Contains(got.stderr, cancelLine) {
			t.Errorf("why: ADR-0377 D4 the cancellation is announced on stderr\nstderr = %q, want it to hold %q", got.stderr, cancelLine)
		}
		if got.stdout != "" {
			t.Errorf("why: ADR-0282 D7 stdout stays empty under the screen\nstdout = %q", got.stdout)
		}
		requireCanceledStreamEnd(t, readStream(t, file))
	case <-time.After(30 * time.Second):
		t.Fatal("why: ADR-0377 D3 the run is cancelled when the screen leaves\nthe command did not return in 30 s: it waits for the hanging server")
	}
}

func TestRunQuitDuringTheChecksStartsNoJob(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, delayedConfig)
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	quitAtThePlan := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
		for ev := range opts.Events {
			if ev.Type == events.TypeChecksPlanned {
				return nil
			}
		}

		return nil
	}

	done := make(chan cliRun, 1)
	go func() {
		done <- runCLIWithScreen(t, runArgs(dir, "--output", "tui", "--json", file), true, quitAtThePlan)
	}()

	select {
	case got := <-done:
		if got.code != 3 {
			t.Errorf("why: ADR-0377 D3 q in the phase of checks cancels the run, code 3\nexit code = %d, want 3\nstderr: %s", got.code, got.stderr)
		}
		if !strings.Contains(got.stderr, cancelLine) {
			t.Errorf("why: ADR-0377 D4 the cancellation is announced on stderr\nstderr = %q, want it to hold %q", got.stderr, cancelLine)
		}
		lines := readStream(t, file)
		if names := eventNames(lines); slices.Contains(names, string(events.TypeJobStarted)) {
			t.Errorf("why: ADR-0377 D2 a job that was never started gives no event\nevents: %v", names)
		}
		requireCanceledStreamEnd(t, lines)
	case <-time.After(30 * time.Second):
		t.Fatal("why: ADR-0377 D3 q before the end cancels the run\nthe command did not return in 30 s")
	}
}

func TestLintTakesAnInterruptSignalAsACancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Process.Signal(os.Interrupt) is not implemented on Windows, so a console interrupt cannot be sent to a child here; the case is obligatory in the Linux job of CI")
	}
	skipWithoutGit(t)

	remote := serveHangingRemote(t)
	dir := localTreeDir(t, map[string]string{".gitlab-ci.yml": hangingConfig(remote.url)})
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	cmd := exec.Command(self, "lint", "-C", dir, "--json", file, "--gitlab-version="+pinnedVersion)
	cmd.Env = append(os.Environ(), childEnv+"=1")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the child: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	select {
	case <-remote.arrived:
	case err := <-waited:
		t.Fatalf("the child ended before it asked the server: %v\nstderr: %s", err, stderr.String())
	case <-time.After(30 * time.Second):
		t.Fatal("the child never asked the server")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("sending the interrupt: %v", err)
	}
	signalled := time.Now()

	select {
	case werr := <-waited:
		t.Logf("the child ended: %v", werr)
		if took := time.Since(signalled); took > 5*time.Second {
			t.Errorf("why: SPEC §25.1 reaction to Ctrl-C is within 2 s\nthe child ended %v after the signal", took)
		}
		if code := cmd.ProcessState.ExitCode(); code != 3 {
			t.Errorf("why: ADR-0377 D1 an interrupted command is code 3\nexit code = %d, want 3\nstderr: %s", code, stderr.String())
		}
		requireCanceledStreamEnd(t, readStream(t, file))
	case <-time.After(30 * time.Second):
		t.Fatalf("the child still runs 30 s after the interrupt\nstderr: %s", stderr.String())
	}
}
