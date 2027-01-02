package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

type tuiFunc = func(ctx context.Context, in io.Reader, out io.Writer, opts tui.Options) error

type screenRecorder struct {
	calls   int
	opts    tui.Options
	got     []events.Event
	closed  bool
	drain   bool
	failure error
}

func (r *screenRecorder) run(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
	r.calls++
	r.opts = opts
	if r.drain {
		timeout := time.After(10 * time.Second)
		for !r.closed {
			select {
			case ev, ok := <-opts.Events:
				if !ok {
					r.closed = true

					break
				}
				r.got = append(r.got, ev)
			case <-timeout:
				return errors.New("the event channel was not closed within 10s")
			}
		}
	}

	return r.failure
}

func refuseScreen(t *testing.T) tuiFunc {
	t.Helper()

	return func(context.Context, io.Reader, io.Writer, tui.Options) error {
		t.Error("the screen was started where the output is plain")

		return nil
	}
}

func runCLIWithScreen(t *testing.T, args []string, terminal bool, run tuiFunc) cliRun {
	t.Helper()

	var out io.Writer = &strings.Builder{}
	if terminal {
		out = &terminalBuilder{}
	}
	var errOut strings.Builder
	root := newTree(t)
	root.SetArgs(askGitInRepos(pinVersion(args)))
	root.SetOut(out)
	root.SetErr(&errOut)
	ctx := cli.WithTUIRunner(context.Background(), run)

	code := cli.Report(&errOut, root.ExecuteContext(ctx))

	return ranCLI(code, out.(fmt.Stringer).String(), errOut.String())
}

type screenFixture struct {
	name   string
	config string
	code   int
	why    string
}

func screenFixtures() []screenFixture {
	return []screenFixture{
		{name: "resolves", config: treeConfig, code: 0, why: "a configuration that resolves"},
		{name: "does not parse", config: brokenConfig, code: 2, why: "a syntax error: the checks run and code 2 follows"},
	}
}

func screenDir(t *testing.T, config string) string {
	t.Helper()

	return treeDir(t, map[string]string{".gitlab-ci.yml": config})
}

func streamEventNames(t *testing.T, stream string) []string {
	t.Helper()

	var names []string
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		names = append(names, ev.Event)
	}

	return names
}

func TestCheckTUIOffTerminalIsPlain(t *testing.T) {
	t.Parallel()

	for _, fx := range screenFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()

			dir := screenDir(t, fx.config)
			plain := runCLI(t, checkArgs(dir, "--output", "plain"))
			if plain.code != fx.code {
				t.Fatalf("control with --output plain: exit code = %d, want %d (%s)\nstderr: %s", plain.code, fx.code, fx.why, plain.stderr)
			}
			if plain.stdout == "" {
				t.Fatalf("control with --output plain printed nothing on stdout, so equal output proves nothing (%s)", fx.why)
			}

			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), false, refuseScreen(t))
			if got.code != plain.code {
				t.Errorf("why: ADR-0282 D2: off a terminal tui is plain (%s)\nexit code = %d, want %d\nstderr: %s", fx.why, got.code, plain.code, got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("why: ADR-0282 D2: byte for byte (%s)\nstdout (-plain +tui):\n%s", fx.why, diff)
			}
			if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
				t.Errorf("why: ADR-0282 D2: byte for byte (%s)\nstderr (-plain +tui):\n%s", fx.why, diff)
			}
		})
	}
}

func TestCheckTUIWithExplainOnTerminalIsPlain(t *testing.T) {
	t.Parallel()

	for _, fx := range screenFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()

			dir := screenDir(t, fx.config)
			plain := runCLIWithScreen(t, checkArgs(dir, "--output", "plain", "--explain"), true, refuseScreen(t))
			if plain.code != fx.code || plain.stdout == "" {
				t.Fatalf("control with --output plain on a terminal: exit code = %d, want %d, stdout %q (%s)", plain.code, fx.code, plain.stdout, fx.why)
			}

			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--explain"), true, refuseScreen(t))
			if got.code != plain.code {
				t.Errorf("why: ADR-0282 D9: --explain keeps plain (%s)\nexit code = %d, want %d\nstderr: %s", fx.why, got.code, plain.code, got.stderr)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("why: ADR-0282 D9 (%s)\nstdout (-plain +tui):\n%s", fx.why, diff)
			}
			if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
				t.Errorf("why: ADR-0282 D9 (%s)\nstderr (-plain +tui):\n%s", fx.why, diff)
			}
		})
	}
}

func TestCheckTUIOnTerminalFeedsTheScreen(t *testing.T) {
	t.Parallel()

	for _, fx := range screenFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()

			dir := screenDir(t, fx.config)
			stream := runCLI(t, checkArgs(dir, "--output", "json"))
			plain := runCLIOnTerminal(t, checkArgs(dir, "--output", "plain"))
			if stream.code != fx.code || plain.code != fx.code {
				t.Fatalf("control: json code %d, plain code %d, want %d (%s)", stream.code, plain.code, fx.code, fx.why)
			}

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("why: ADR-0282 D1: check with --output tui on a terminal draws the screen once\nthe runner was called %d times", rec.calls)
			}
			if got.code != plain.code {
				t.Errorf("why: ADR-0282 D3: the code is the run's, as in plain (%s)\nexit code = %d, want %d\nstderr: %s", fx.why, got.code, plain.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: ADR-0282 D7: nothing is repeated on stdout after the screen\nstdout = %q", got.stdout)
			}
			if rec.opts.Start != tui.ScreenChecks {
				t.Errorf("why: ADR-0282 D1: the Checks screen is the one drawn\nStart = %d, want %d", rec.opts.Start, tui.ScreenChecks)
			}
			if !rec.closed {
				t.Error("why: ADR-0282 D3: the channel closes when the run returns\nthe channel stayed open")
			}

			want := streamEventNames(t, stream.stdout)
			if len(want) < 4 {
				t.Fatalf("setup: the json stream has %d events, too few to compare: %v", len(want), want)
			}
			if i := slices.Index(want, "pipeline_resolved"); i >= 0 {
				want = slices.Insert(want, i+1, "")
			}
			names := make([]string, len(rec.got))
			for i, ev := range rec.got {
				names[i] = string(ev.Type)
				if _, details := ev.Data.(tui.JobDetails); details != (ev.Type == "") {
					t.Errorf("why: ADR-0472 D2: the only event without a type is tui.JobDetails\nevent %d: type %q, data %T", i, ev.Type, ev.Data)
				}
			}
			if diff := cmp.Diff(want, names); diff != "" {
				t.Errorf("why: ADR-0282 D3/D6: the channel carries every event of the stream, in its order; the screen drops pipeline_resolved itself\nevent types (-json +channel):\n%s", diff)
			}
			if fx.code == 0 && !strings.Contains(strings.Join(names, " "), "pipeline_resolved") {
				t.Errorf("why: ADR-0282 D6: the filter lives in the screen, not in the bridge\nchannel types = %v", names)
			}
		})
	}
}

func TestCheckTUIChannelCarriesTheSameChecks(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, brokenConfig)
	stream := runCLI(t, checkArgs(dir, "--output", "json"))
	var want []string
	for _, c := range streamedChecks(t, stream.stdout) {
		want = append(want, c.ID+" "+c.Group+" "+c.Severity+" "+c.verdict())
	}
	if len(want) < 5 {
		t.Fatalf("setup: the json stream has %d check_result events, too few to compare", len(want))
	}

	rec := &screenRecorder{drain: true}
	runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), true, rec.run)

	var got []string
	for _, ev := range rec.got {
		r, ok := ev.Data.(events.CheckResult)
		if !ok {
			continue
		}
		verdict := r.Status
		if r.Reason != "" {
			verdict += "/" + r.Reason
		}
		got = append(got, r.ID+" "+r.Group+" "+r.Severity+" "+verdict)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("why: ADR-0282 D3: the screen shows the checks the stream reports\ncheck_result (-json +channel):\n%s", diff)
	}
}

func TestCheckTUIGivesTheScreenTheStyleOfPretty(t *testing.T) {
	cases := []struct {
		name  string
		term  string
		color string
		no    string
		args  []string
		style report.Style
		depth report.ColorDepth
	}{
		{"256 colours", "xterm-256color", "", "", nil, report.Symbols, report.Color256},
		{"true colour", "xterm-256color", "truecolor", "", nil, report.Symbols, report.TrueColor},
		{"16 colours", "xterm", "", "", nil, report.Symbols, report.Color16},
		{"dumb terminal", "dumb", "", "", nil, report.Symbols, report.NoColor},
		{"NO_COLOR", "xterm-256color", "truecolor", "1", nil, report.Letters, report.NoColor},
		{"--no-color", "xterm-256color", "truecolor", "", []string{"--no-color"}, report.Letters, report.NoColor},
		{"--no-color=false outranks NO_COLOR", "xterm-256color", "truecolor", "1", []string{"--no-color=false"}, report.Symbols, report.TrueColor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setColorEnvironment(t, c.term, c.color, c.no)
			dir := screenDir(t, treeConfig)
			rec := &screenRecorder{drain: true}

			args := append(checkArgs(dir, "--output", "tui"), c.args...)
			if got := runCLIWithScreen(t, args, true, rec.run); got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			if rec.opts.Style != c.style || rec.opts.Depth != c.depth {
				t.Errorf("why: ADR-0282 D6: the screen is coloured as --output pretty is\nStyle, Depth = %d, %d; want %d, %d", rec.opts.Style, rec.opts.Depth, c.style, c.depth)
			}
		})
	}
}

func TestCheckTUIQuitBeforeTheEndCancelsTheRun(t *testing.T) {
	t.Parallel()

	for _, fx := range screenFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()

			dir := screenDir(t, fx.config)
			file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
			plain := runCLI(t, checkArgs(dir, "--output", "plain"))
			if plain.code != fx.code {
				t.Fatalf("control: --output plain exit code = %d, want %d (%s)", plain.code, fx.code, fx.why)
			}

			rec := &screenRecorder{}
			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--json", file), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("the runner was called %d times, want 1", rec.calls)
			}
			if got.code != 3 {
				t.Errorf("why: ADR-0377 D3 q before the end cancels the run and a cancelled command is code 3 (%s)\nexit code = %d, want 3\nstderr: %s", fx.why, got.code, got.stderr)
			}
			if !strings.Contains(got.stderr, "glci: canceling the run\n") {
				t.Errorf("why: ADR-0377 D4 the cancellation is announced on stderr\nstderr = %q", got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: ADR-0282 D7: stdout stays empty\nstdout = %q", got.stdout)
			}
			requireCanceledStreamEnd(t, readStream(t, file))
		})
	}
}

func TestCheckTUIJSONFileHoldsTheWholeStream(t *testing.T) {
	t.Parallel()

	for _, fx := range screenFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()

			dir := screenDir(t, fx.config)
			stream := runCLI(t, checkArgs(dir, "--output", "json"))
			file := filepath.Join(testfs.TempDir(t), "stream.ndjson")

			rec := &screenRecorder{drain: true}
			runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--json", file), true, rec.run)

			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("reading the --json file: %v", err)
			}
			if diff := cmp.Diff(withoutMachineFields(stream.stdout), withoutMachineFields(string(data))); diff != "" {
				t.Errorf("why: ADR-0282 D3: --json PATH keeps the full stream beside the screen (%s)\nstream (-json stdout +file):\n%s", fx.why, diff)
			}
		})
	}
}

func TestCheckTUIDrawFailureIsCode3(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, treeConfig)
	rec := &screenRecorder{drain: true, failure: errors.New("zzz boom")}
	got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), true, rec.run)

	if got.code != 3 {
		t.Errorf("why: ADR-0282: a failure of the screen is an output failure, code 3\nexit code = %d, want 3", got.code)
	}
	if want := "glci: cannot draw the terminal interface: zzz boom\n"; got.stderr != want {
		t.Errorf("why: ADR-0282: the message names the screen\nstderr = %q, want %q", got.stderr, want)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing", got.stdout)
	}
}

func TestCheckTUIDrawFailureBeforeAnyEventLeavesNoGoroutineBlocked(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, brokenConfig)
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	rec := &screenRecorder{failure: errors.New("zzz boom")}

	done := make(chan cliRun, 1)
	go func() {
		done <- runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--json", file), true, rec.run)
	}()
	select {
	case got := <-done:
		if got.code != 3 {
			t.Errorf("exit code = %d, want 3 (the screen failed; the run's own code 2 does not win)", got.code)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("why: ADR-0056: a screen that never reads must not hold the run\nthe command did not return in 30s")
	}
}

func TestEventQueueKeepsEveryEventAndPerSenderOrder(t *testing.T) {
	t.Parallel()

	const senders, each = 8, 500
	q := cli.StartTestQueue()

	var wg sync.WaitGroup
	for g := range senders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				q.Emit(events.Event{Type: events.TypeError, Data: events.Error{Code: "zzz.queue", Message: fmt.Sprintf("%d/%d", g, i)}})
			}
		}()
	}
	go func() {
		wg.Wait()
		q.Close()
	}()

	next := make([]int, senders)
	total := 0
	timeout := time.After(30 * time.Second)
	for done := false; !done; {
		select {
		case ev, ok := <-q.Out:
			if !ok {
				done = true

				break
			}
			var g, i int
			msg := ev.Data.(events.Error).Message
			if _, err := fmt.Sscanf(msg, "%d/%d", &g, &i); err != nil {
				t.Fatalf("message %q: %v", msg, err)
			}
			if i != next[g] {
				t.Errorf("why: Emit calls of one goroutine keep their order\nsender %d delivered event %d where %d was due", g, i, next[g])
			}
			next[g] = i + 1
			total++
		case <-timeout:
			t.Fatalf("the queue did not close within 30s; %d events delivered", total)
		}
	}
	if total != senders*each {
		t.Errorf("why: ADR-0282 D3: the bridge loses nothing\nevents delivered = %d, want %d", total, senders*each)
	}
}

func TestEventQueueEmitDoesNotWaitForAReader(t *testing.T) {
	t.Parallel()

	q := cli.StartTestQueue()
	emitted := make(chan struct{})
	go func() {
		for i := range 20000 {
			q.Emit(events.Event{Type: events.TypeError, Data: events.Error{Code: "zzz.queue", Message: fmt.Sprint(i)}})
		}
		close(emitted)
	}()
	select {
	case <-emitted:
	case <-time.After(30 * time.Second):
		t.Fatal("why: ADR-0056: output must not steer the run\n20000 Emit calls with no reader did not return in 30s")
	}

	q.Abandon()
	select {
	case _, ok := <-q.Out:
		for ok {
			_, ok = <-q.Out
		}
	case <-time.After(30 * time.Second):
		t.Fatal("why: a screen that left must not leave the pump holding events\nthe channel did not close after the queue was abandoned")
	}
	q.Emit(events.Event{Type: events.TypeError, Data: events.Error{Code: "zzz.queue"}})
	q.Close()
}

func TestCheckTUIPanicOfTheScreenIsCode5AfterTheRunEnds(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, treeConfig)
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	panicking := func(context.Context, io.Reader, io.Writer, tui.Options) error {
		panic("zzz screen broke")
	}

	var out terminalBuilder
	var errOut strings.Builder
	root := newTree(t)
	root.SetArgs(pinVersion(checkArgs(dir, "--output", "tui", "--json", file)))
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetContext(cli.WithTUIRunner(context.Background(), panicking))
	got := cliRun{code: cli.ExecuteRoot(root), stdout: out.String(), stderr: errOut.String()}

	if got.code != 5 {
		t.Errorf("why: a panic of the screen is an internal error, code 5\nexit code = %d, want 5\nstderr: %s", got.code, got.stderr)
	}
	if !strings.HasPrefix(got.stderr, "glci: internal error:") {
		t.Errorf("why: a panic of the screen is reported as an internal error\nstderr = %q", got.stderr)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("reading the --json file: %v", err)
	}
	names := streamEventNames(t, string(data))
	if last := names[len(names)-1]; last != "pipeline_finished" {
		t.Errorf("why: the run is awaited before the panic is raised again\nlast event in the file = %q, want pipeline_finished", last)
	}
}

func TestCheckTUITreeViewSetsTheStartingView(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		extra []string
		graph bool
		why   string
	}{
		{"graph", []string{"--tree-view", "graph"}, true, "ADR-0281, SPEC §8.2: the flag picks the view the Tree screen opens with"},
		{"stages", []string{"--tree-view", "stages"}, false, "ADR-0281: stages is the named default view"},
		{"unset", nil, false, "ADR-0281: without the flag the screen opens on stages"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			dir := screenDir(t, treeConfig)
			rec := &screenRecorder{drain: true}
			args := append(checkArgs(dir, "--output", "tui"), c.extra...)

			if got := runCLIWithScreen(t, args, true, rec.run); got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			if rec.calls != 1 {
				t.Fatalf("the runner was called %d times, want 1", rec.calls)
			}
			if rec.opts.TreeGraph != c.graph {
				t.Errorf("why: %s\nTreeGraph = %v, want %v", c.why, rec.opts.TreeGraph, c.graph)
			}
		})
	}
}

func TestCheckTUITreeViewRejectsUnknownValue(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, treeConfig)
	control := &screenRecorder{drain: true}
	if got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--tree-view", "graph"), true, control.run); got.code != 0 || control.calls != 1 {
		t.Fatalf("control: a valid value must start the screen: code %d, calls %d\nstderr: %s", got.code, control.calls, got.stderr)
	}

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--tree-view", "bogus"), true, rec.run)

	if got.code != 3 {
		t.Errorf("why: SPEC §4.3: a bad flag value is a usage error\nexit code = %d, want 3\nstderr: %s", got.code, got.stderr)
	}
	if rec.calls != 0 {
		t.Errorf("why: a rejected flag must not start the screen\nthe runner was called %d times", rec.calls)
	}
	if want := `invalid value "bogus" for --tree-view: one of stages, graph`; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr lacks %q:\n%s", want, got.stderr)
	}
}
