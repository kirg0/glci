package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
)

type panicLine struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func splitPanicLines(t *testing.T, name, text string) []panicLine {
	t.Helper()

	if text == "" {
		return nil
	}
	if !strings.HasSuffix(text, "\n") {
		t.Errorf("%s does not end with a line break: %q", name, text)
	}
	var out []panicLine
	for i, raw := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		var l panicLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatalf("%s line %d is not a JSON object: %v\n%s", name, i+1, err, raw)
		}
		out = append(out, l)
	}

	return out
}

func panicEventNames(lines []panicLine) []string {
	var names []string
	for _, l := range lines {
		names = append(names, l.Event)
	}

	return names
}

func runPanickingStream(t *testing.T, args []string, run func(em *events.Emitter, file *streamFile)) (code int, stdout, stderr string) {
	t.Helper()

	var out, errOut strings.Builder
	root := &cobra.Command{
		Use: "glci", SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink, file, err := eventSink(cmd, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			run(events.NewEmitter(sink, nil), file)

			return nil
		},
	}
	root.Flags().String("output", "", "")
	root.Flags().String("json", "", "")
	root.Flags().Bool("no-color", false, "")
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errOut)

	code = execute(root)

	return code, out.String(), errOut.String()
}

func emitStarted(em *events.Emitter) {
	em.Emit(events.TypeRunStarted, events.RunStarted{Version: "zzz", Command: "zzz", Profile: "default", ConfigHash: "zzz"})
}

func emitFinished(em *events.Emitter) {
	em.Emit(events.TypePipelineFinished, events.PipelineFinished{Status: "success", ExitCode: 0, Counters: map[string]int{}})
}

func TestExecuteClosesTheStreamOnAPanic(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		useFile bool
		plain   bool
		run     func(em *events.Emitter, file *streamFile)
		code    int
		events  []string
		tail    bool
	}{
		{
			name:    "control: no panic leaves the stream as emitted",
			why:     "the same seam without a panic must append nothing",
			useFile: true,
			run: func(em *events.Emitter, _ *streamFile) {
				emitStarted(em)
				emitFinished(em)
			},
			code:   0,
			events: []string{"run_started", "pipeline_finished"},
		},
		{
			name:    "a panic after run_started",
			why:     "SPEC §16.1: a started stream always ends with pipeline_finished",
			useFile: true,
			run:     func(em *events.Emitter, _ *streamFile) { emitStarted(em); panic("zzz broken invariant") },
			code:    5,
			events:  []string{"run_started", "error", "pipeline_finished"},
			tail:    true,
		},
		{
			name:    "a panic after other events",
			why:     "the closing pair goes after whatever the run had emitted",
			useFile: true,
			run: func(em *events.Emitter, _ *streamFile) {
				emitStarted(em)
				em.Emit(events.TypeError, events.Error{Code: "zzz.first", Message: "zzz first"})
				panic("zzz broken invariant")
			},
			code:   5,
			events: []string{"run_started", "error", "error", "pipeline_finished"},
			tail:   true,
		},
		{
			name:    "a panic before run_started",
			why:     "without run_started the profile and the hash are unknown: the stream stays empty",
			useFile: true,
			run:     func(*events.Emitter, *streamFile) { panic("zzz broken invariant") },
			code:    5,
			events:  nil,
		},
		{
			name:    "a panic after pipeline_finished",
			why:     "the stream is closed already: no second pipeline_finished",
			useFile: true,
			run: func(em *events.Emitter, _ *streamFile) {
				emitStarted(em)
				emitFinished(em)
				panic("zzz broken invariant")
			},
			code:   5,
			events: []string{"run_started", "pipeline_finished"},
		},
		{
			name:    "two complete runs",
			why:     "a repeat that ends gets no extra closing pair",
			useFile: true,
			run: func(em *events.Emitter, _ *streamFile) {
				emitStarted(em)
				emitFinished(em)
				emitStarted(em)
				emitFinished(em)
			},
			code:   0,
			events: []string{"run_started", "pipeline_finished", "run_started", "pipeline_finished"},
		},
		{
			name:    "a panic in a repeated run",
			why:     "ADR-0294 D7: the repeat has its own stream, which the panic closes",
			useFile: true,
			run: func(em *events.Emitter, _ *streamFile) {
				emitStarted(em)
				emitFinished(em)
				emitStarted(em)
				panic("zzz broken invariant")
			},
			code:   5,
			events: []string{"run_started", "pipeline_finished", "run_started", "error", "pipeline_finished"},
			tail:   true,
		},
		{
			name:    "a panic after run_started without --json",
			why:     "stdout alone is closed the same way",
			useFile: false,
			run:     func(em *events.Emitter, _ *streamFile) { emitStarted(em); panic("zzz broken invariant") },
			code:    5,
			events:  []string{"run_started", "error", "pipeline_finished"},
			tail:    true,
		},
		{
			name:    "a panic after run_started with --json and plain stdout",
			why:     "the file sink is watched without a stdout sink: the file is closed, stdout carries no NDJSON",
			useFile: true,
			plain:   true,
			run:     func(em *events.Emitter, _ *streamFile) { emitStarted(em); panic("zzz broken invariant") },
			code:    5,
			events:  []string{"run_started", "error", "pipeline_finished"},
			tail:    true,
		},
		{
			name:    "a panic before run_started without --json",
			why:     "stdout alone stays empty",
			useFile: false,
			run:     func(*events.Emitter, *streamFile) { panic("zzz broken invariant") },
			code:    5,
			events:  nil,
		},
		{
			name:    "a panic after pipeline_finished without --json",
			why:     "stdout alone gets no second pipeline_finished",
			useFile: false,
			run: func(em *events.Emitter, _ *streamFile) {
				emitStarted(em)
				emitFinished(em)
				panic("zzz broken invariant")
			},
			code:   5,
			events: []string{"run_started", "pipeline_finished"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := []string{"--output", "json"}
			if tt.plain {
				args = nil
			}
			var path string
			if tt.useFile {
				path = filepath.Join(testfs.TempDir(t), "stream.ndjson")
				args = append(args, "--json", path)
			}

			code, stdout, stderr := runPanickingStream(t, args, tt.run)
			wantStderr := "glci: internal error: zzz broken invariant\n"
			if tt.code == 0 {
				wantStderr = ""
			}
			if code != tt.code {
				t.Errorf("why: %s\nexit code = %d, want %d", tt.why, code, tt.code)
			}
			if stderr != wantStderr {
				t.Errorf("why: %s\nstderr = %q, want %q", tt.why, stderr, wantStderr)
			}

			streams := map[string]string{"stdout": stdout}
			if tt.plain {
				delete(streams, "stdout")
				for i, line := range strings.Split(stdout, "\n") {
					if strings.HasPrefix(strings.TrimSpace(line), "{") {
						t.Errorf("why: %s\nstdout line %d looks like NDJSON: %s", tt.why, i+1, line)
					}
				}
			}
			if tt.useFile {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("reading the --json file: %v", err)
				}
				streams["file"] = string(raw)
			}
			for name, text := range streams {
				lines := splitPanicLines(t, name, text)
				if diff := cmp.Diff(tt.events, panicEventNames(lines)); diff != "" {
					t.Errorf("why: %s\n%s events (-want +got):\n%s", tt.why, name, diff)
				}
				if tt.tail && len(lines) >= 2 {
					checkPanicTail(t, name, lines[len(lines)-2], lines[len(lines)-1])
				}
			}
			if tt.useFile && !tt.plain && streams["file"] != streams["stdout"] {
				t.Errorf("why: %s\nthe file and stdout differ:\nfile   %q\nstdout %q", tt.why, streams["file"], streams["stdout"])
			}
		})
	}
}

type slowSink struct{ got []events.Event }

func (s *slowSink) Emit(ev events.Event) {
	time.Sleep(2 * time.Millisecond)
	s.got = append(s.got, ev)
}

func TestInternalErrorHasOneTimeInEveryStream(t *testing.T) {
	t.Parallel()

	first, second := &slowSink{}, &slowSink{}
	open := &openStreams{watched: []*watchedStream{{sink: first}, {sink: second}}}
	started := events.Event{Type: events.TypeRunStarted, TS: time.Now()}
	for _, w := range open.watched {
		w.Emit(started)
	}
	first.got, second.got = nil, nil
	open.internalError("zzz broken invariant")

	if len(first.got) != 2 {
		t.Fatalf("the first stream got %d events, want error and pipeline_finished", len(first.got))
	}
	if diff := cmp.Diff(first.got, second.got); diff != "" {
		t.Errorf("the streams differ (-first +second):\n%s", diff)
	}
}

func TestInternalErrorMeasuresTheLastRun(t *testing.T) {
	t.Parallel()

	now := time.Now()
	sink := &slowSink{}
	w := &watchedStream{sink: sink}
	w.Emit(events.Event{Type: events.TypeRunStarted, TS: now.Add(-time.Hour)})
	w.Emit(events.Event{Type: events.TypePipelineFinished, TS: now.Add(-time.Minute)})
	w.Emit(events.Event{Type: events.TypeRunStarted, TS: now.Add(-time.Second)})
	w.internalError("zzz broken invariant", now)

	fin, ok := sink.got[len(sink.got)-1].Data.(events.PipelineFinished)
	if !ok || fin.DurationMS != 1000 {
		t.Errorf("the closing event is %+v, want pipeline_finished with duration_ms 1000", sink.got[len(sink.got)-1])
	}
}

func checkPanicTail(t *testing.T, name string, errLine, last panicLine) {
	t.Helper()

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(errLine.Data, &fields); err != nil {
		t.Fatalf("%s: error data: %v", name, err)
	}
	var keys []string
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if diff := cmp.Diff([]string{"code", "message"}, keys); diff != "" {
		t.Errorf("%s: keys of the closing error (-want +got):\n%s\nno pos: the panic has no file", name, diff)
	}
	if got := string(fields["code"]); got != `""` {
		t.Errorf("%s: code = %s, want an empty string", name, got)
	}
	if got := string(fields["message"]); got != `"internal error: zzz broken invariant"` {
		t.Errorf("%s: message = %s", name, got)
	}

	var fin map[string]json.RawMessage
	if err := json.Unmarshal(last.Data, &fin); err != nil {
		t.Fatalf("%s: pipeline_finished data: %v", name, err)
	}
	if got := string(fin["status"]); got != `"failed"` {
		t.Errorf("%s: status = %s, want \"failed\"", name, got)
	}
	if got := string(fin["exit_code"]); got != "5" {
		t.Errorf("%s: exit_code = %s, want 5", name, got)
	}
	if got := string(fin["counters"]); got != "{}" {
		t.Errorf("%s: counters = %s, want {}", name, got)
	}
}

func TestExecuteKeepsCode5WhenTheStreamFileFailsOnAPanic(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	code, _, stderr := runPanickingStream(t, []string{"--output", "json", "--json", path}, func(em *events.Emitter, file *streamFile) {
		emitStarted(em)
		if err := file.f.Close(); err != nil {
			t.Fatalf("closing the file under the stream: %v", err)
		}
		panic("zzz broken invariant")
	})

	if code != 5 {
		t.Errorf("exit code = %d, want 5: a failed stream file must not overwrite the internal error", code)
	}
	if !strings.Contains(stderr, "glci: internal error: zzz broken invariant\n") {
		t.Errorf("stderr = %q, want the internal error line", stderr)
	}
	if !strings.Contains(stderr, "cannot write the event stream to ") {
		t.Errorf("stderr = %q, want the failure of the stream file reported too", stderr)
	}
}

func TestExecuteReportsAStreamFileFailureWithoutAPanic(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	code, _, stderr := runPanickingStream(t, []string{"--output", "json", "--json", path}, func(em *events.Emitter, file *streamFile) {
		emitStarted(em)
		if err := file.f.Close(); err != nil {
			t.Fatalf("closing the file under the stream: %v", err)
		}
		emitFinished(em)
	})

	if code == 0 || code == 5 {
		t.Errorf("exit code = %d, want the code of an output error, neither 0 nor 5 (control of the test above)", code)
	}
	if !strings.Contains(stderr, "cannot write the event stream to ") {
		t.Errorf("stderr = %q, want the failure of the stream file", stderr)
	}
}
