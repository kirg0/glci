package app

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
)

type eventRecorder struct {
	mu    sync.Mutex
	got   []events.Event
	onGot func(events.Event)
}

func (r *eventRecorder) Emit(ev events.Event) {
	r.mu.Lock()
	r.got = append(r.got, ev)
	hook := r.onGot
	r.mu.Unlock()
	if hook != nil {
		hook(ev)
	}
}

func (r *eventRecorder) events() []events.Event {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]events.Event(nil), r.got...)
}

var durationMS = regexp.MustCompile(`"duration_ms":([0-9]+)`)

func (r *eventRecorder) lines(t *testing.T) []string {
	t.Helper()

	var out []string
	for i, ev := range r.events() {
		if ev.Schema != "glci.v1" {
			t.Errorf("event %d: schema = %q, want glci.v1", i, ev.Schema)
		}
		b, err := json.Marshal(ev.Data)
		if err != nil {
			t.Fatalf("event %d: marshal: %v", i, err)
		}
		text := string(b)
		for _, m := range durationMS.FindAllStringSubmatch(text, -1) {
			if _, err := strconv.ParseInt(m[1], 10, 64); err != nil {
				t.Errorf("event %d: duration_ms %q is not a non-negative integer", i, m[1])
			}
		}
		out = append(out, string(ev.Type)+" "+durationMS.ReplaceAllString(text, `"duration_ms":0`))
	}

	return out
}

func (r *eventRecorder) joined(t *testing.T) string {
	t.Helper()

	var all strings.Builder
	for _, ev := range r.events() {
		b, err := json.Marshal(ev.Data)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		all.Write(b)
		all.WriteByte(0)
	}

	return all.String()
}

func newRecorder() (*eventRecorder, *events.Emitter) {
	rec := &eventRecorder{}
	stamp := time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)

	return rec, events.NewEmitter(rec, func() time.Time { return stamp })
}

func withEvents(em *events.Emitter) func(*jobRunContext) {
	return func(rc *jobRunContext) { rc.events = em }
}

func TestRunJobEmitsTheTripleOfAnAttempt(t *testing.T) {
	t.Parallel()

	rec, em := newRecorder()
	r := newLoggedRun(t, func(rj *model.ResolvedJob) { rj.Instance = 2 }, func(rc *jobRunContext) {
		withEvents(em)(rc)
		maskedZZZ(rc)
	})
	if err := r.run(t, 0, zzzChunk{text: "out line\n"}, zzzChunk{stderr: true, text: "err line\n"}); err != nil {
		t.Fatalf("runJob: %v", err)
	}

	want := []string{
		`job_started {"name":"build","instance":2,"image":"zzz/img:1"}`,
		`job_log {"name":"build","stream":"output","text":"out line"}`,
		`job_log {"name":"build","stream":"output","text":"err line"}`,
		`job_finished {"name":"build","status":"success","exit_code":0,"duration_ms":0,"log":".glci/logs/4/build.log"}`,
	}
	if diff := cmp.Diff(want, rec.lines(t)); diff != "" {
		t.Errorf("events (-want +got) (ADR-0323 D2, D4, D6):\n%s", diff)
	}
	if got, wantConsole := r.console.String(), "[build] out line\n[build] err line\n"; got != wantConsole {
		t.Errorf("console = %q, want %q: the events leave the console alone (ADR-0323 D7)", got, wantConsole)
	}
}

func TestRunJobEventsCarryMaskedText(t *testing.T) {
	t.Parallel()

	out := func(s string) zzzChunk { return zzzChunk{text: s} }
	errc := func(s string) zzzChunk { return zzzChunk{stderr: true, text: s} }
	tests := []struct {
		name   string
		chunks []zzzChunk
		marker string
		want   []string
		why    string
	}{
		{
			"secret torn inside stdout",
			[]zzzChunk{out("token=zzz-secret-"), out("marker-7731 done\n")},
			"zzz-secret-marker-7731",
			[]string{`{"name":"build","stream":"output","text":"token=[MASKED] done"}`},
			"ADR-0318 D9: a value split between two Write calls is still masked",
		},
		{
			"secret torn inside stderr",
			[]zzzChunk{errc("token=zzz-secret-"), errc("marker-7731 done\n")},
			"zzz-secret-marker-7731",
			[]string{`{"name":"build","stream":"output","text":"token=[MASKED] done"}`},
			"ADR-0322 D1: stderr goes through the same writer as stdout",
		},
		{
			"secret torn between stdout and stderr",
			[]zzzChunk{out("token=zzz-secret-"), errc("marker-7731 done\n")},
			"zzz-secret-marker-7731",
			[]string{`{"name":"build","stream":"output","text":"token=[MASKED] done"}`},
			"ADR-0322 D1: one masking writer for both streams, so a value torn between them is masked",
		},
		{
			"secret whole",
			[]zzzChunk{out("a zzz-secret-marker-7731 b\n")},
			"zzz-secret-marker-7731",
			[]string{`{"name":"build","stream":"output","text":"a [MASKED] b"}`},
			"SPEC §6.5: the value of a masked variable becomes [MASKED]",
		},
		{
			"glpat token torn",
			[]zzzChunk{out("pat=glp"), out("at-zzzPatMarker9 end\n")},
			"zzzPatMarker9",
			[]string{`{"name":"build","stream":"output","text":"pat=glpat-[MASKED] end"}`},
			"ADR-0322 D7: glpat- is always masked; text from sanitize_test.go",
		},
		{
			"url parameter torn",
			[]zzzChunk{out("GET /x?private_"), out("token=zzzUrlMarker1 ok\n")},
			"zzzUrlMarker1",
			[]string{`{"name":"build","stream":"output","text":"GET /x?private_token=[MASKED] ok"}`},
			"ADR-0268: private_token is masked in URLs",
		},
		{
			"secret in the tail without a newline",
			[]zzzChunk{out("a\n"), out("token=zzz-secret-marker-7731")},
			"zzz-secret-marker-7731",
			[]string{
				`{"name":"build","stream":"output","text":"a"}`,
				`{"name":"build","stream":"output","text":"token=[MASKED]"}`,
			},
			"ADR-0323 D5: the incomplete line is flushed at close, masked",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var fixture strings.Builder
			for _, c := range tc.chunks {
				fixture.WriteString(c.text)
			}
			if !strings.Contains(fixture.String(), tc.marker) {
				t.Fatalf("fixture does not hold the marker %q", tc.marker)
			}

			rec, em := newRecorder()
			r := newLoggedRun(t, nil, func(rc *jobRunContext) {
				withEvents(em)(rc)
				maskedZZZ(rc)
			})
			if err := r.run(t, 0, tc.chunks...); err != nil {
				t.Fatalf("runJob: %v", err)
			}

			var got []string
			for _, line := range rec.lines(t) {
				if kind, data, _ := strings.Cut(line, " "); kind == "job_log" {
					got = append(got, data)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("job_log events (-want +got) (%s):\n%s", tc.why, diff)
			}
			if strings.Contains(rec.joined(t), tc.marker) {
				t.Errorf("the marker %q reached the stream: %q", tc.marker, rec.joined(t))
			}
		})
	}
}

func TestRunJobEventsSplitLinesLikeTheConsole(t *testing.T) {
	t.Parallel()

	out := func(s string) zzzChunk { return zzzChunk{text: s} }
	tests := []struct {
		name   string
		chunks []zzzChunk
		want   []string
		why    string
	}{
		{
			"several lines in one write",
			[]zzzChunk{out("one\ntwo\n")},
			[]string{"one", "two"},
			"ADR-0323 D5: an event per line, the line break is not in text",
		},
		{
			"a line over several writes",
			[]zzzChunk{out("on"), out("e\n")},
			[]string{"one"},
			"ADR-0323 D5: one line is one event whatever the writes",
		},
		{
			"empty line",
			[]zzzChunk{out("a\n\nb\n")},
			[]string{"a", "", "b"},
			"ADR-0322 D3: an empty line is a line",
		},
		{
			"carriage return stays",
			[]zzzChunk{out("a\r\nb\n")},
			[]string{"a\r", "b"},
			"ADR-0323 D5: the separator is \\n only, \\r is not touched",
		},
		{
			"tail without a line break",
			[]zzzChunk{out("a\n"), out("tail")},
			[]string{"a", "tail"},
			"ADR-0323 D5: the incomplete line is flushed at close",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec, em := newRecorder()
			r := newLoggedRun(t, nil, withEvents(em))
			if err := r.run(t, 0, tc.chunks...); err != nil {
				t.Fatalf("runJob: %v", err)
			}
			var want []string
			for _, text := range tc.want {
				b, err := json.Marshal(text)
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				want = append(want, `job_log {"name":"build","stream":"output","text":`+string(b)+`}`)
			}
			var got []string
			for _, line := range rec.lines(t) {
				if strings.HasPrefix(line, "job_log ") {
					got = append(got, line)
				}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("job_log events (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobEventsCutAnOverlongLineIntoChunks(t *testing.T) {
	t.Parallel()

	const limit = 64 * 1024
	long := strings.Repeat("x", limit+limit/2)

	rec, em := newRecorder()
	r := newLoggedRun(t, nil, withEvents(em))
	if err := r.run(t, 0, zzzChunk{text: long}, zzzChunk{text: "\nnext\n"}); err != nil {
		t.Fatalf("runJob: %v", err)
	}

	var texts []string
	for _, ev := range rec.events() {
		if ev.Type != events.TypeJobLog {
			continue
		}
		b, err := json.Marshal(ev.Data)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var data struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(b, &data); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		texts = append(texts, data.Text)
	}
	if len(texts) < 3 {
		t.Fatalf("job_log events = %d, want at least 3: a line over 64 KiB in pieces, then \"next\" (ADR-0323 D5)", len(texts))
	}
	last := len(texts) - 1
	if texts[last] != "next" {
		t.Errorf("last job_log text = %q, want %q", texts[last], "next")
	}
	for i, text := range texts[:last] {
		if len(text) > limit {
			t.Errorf("job_log %d holds %d bytes, want at most %d (ADR-0323 D5)", i, len(text), limit)
		}
		if strings.Contains(text, "\n") {
			t.Errorf("job_log %d holds a line break", i)
		}
	}
	if got := strings.Join(texts[:last], ""); got != long {
		t.Errorf("the pieces join into %d bytes, want the %d bytes of the line", len(got), len(long))
	}
}

func eventLinesOf(t *testing.T, s jobSetup) ([]string, jobRun) {
	t.Helper()

	rec, em := newRecorder()
	prev := s.rc
	s.rc = func(rc *jobRunContext) {
		if prev != nil {
			prev(rc)
		}
		rc.events = em
	}
	got := runFake(t, s)

	return rec.lines(t), got
}

func TestRunJobEventsFollowTheVerdict(t *testing.T) {
	t.Parallel()

	block := func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} }
	started := `job_started {"name":"build","instance":0,"image":"zzz/img:1"}`
	tests := []struct {
		name  string
		setup jobSetup
		want  []string
		why   string
	}{
		{
			name:  "script exits 0",
			setup: jobSetup{},
			want:  []string{started, `job_finished {"name":"build","status":"success","exit_code":0,"duration_ms":0,"log":""}`},
			why:   "control: a clean script",
		},
		{
			name:  "script exits 3",
			setup: jobSetup{session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 3} }},
			want:  []string{started, `job_finished {"name":"build","status":"failed","exit_code":3,"duration_ms":0,"log":""}`},
			why:   "ADR-0323 D4: exit_code is the script's code",
		},
		{
			name: "after_script fails and is ignored",
			setup: jobSetup{
				rj:      func(rj *model.ResolvedJob) { rj.AfterScript = []string{"zzz-after"} },
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseAfter: 2} },
			},
			want: []string{started, `job_finished {"name":"build","status":"success","exit_code":0,"duration_ms":0,"log":""}`},
			why:  "ADR-0318 D7: after_script errors are ignored by default, the job is a success",
		},
		{
			name: "own deadline",
			setup: jobSetup{
				rj:      func(rj *model.ResolvedJob) { rj.Timeout = 40 * time.Millisecond },
				session: block,
			},
			want: []string{started, `job_finished {"name":"build","status":"failed","exit_code":0,"duration_ms":0,"log":""}`},
			why:  "ADR-0323 D4: a timeout has no exit code, 0",
		},
		{
			name: "run is cancelled",
			setup: jobSetup{
				session: block,
				ctx: func(t *testing.T) (context.Context, context.CancelFunc) {
					ctx, cancel := context.WithCancel(t.Context())
					time.AfterFunc(40*time.Millisecond, cancel)

					return ctx, cancel
				},
			},
			want: []string{started, `job_finished {"name":"build","status":"canceled","exit_code":0,"duration_ms":0,"log":""}`},
			why:  "ADR-0323 D4: the run's context cancelled at exit is canceled",
		},
		{
			name:  "container is not created",
			setup: jobSetup{jobs: func(f *fakeJobs) { f.createErr = errors.New("zzz cannot create") }},
			want:  []string{started, `job_finished {"name":"build","status":"failed","exit_code":0,"duration_ms":0,"log":""}`},
			why:   "ADR-0323 D4: an environment error is failed, no exit code",
		},
		{
			name:  "workspace is not prepared",
			setup: jobSetup{rc: func(rc *jobRunContext) { rc.repo = rc.buildsRoot + "/zzz-missing" }},
			want:  []string{started, `job_finished {"name":"build","status":"failed","exit_code":0,"duration_ms":0,"log":""}`},
			why:   "ADR-0323 D2: job_started comes before the workspace is prepared",
		},
		{
			name:  "no image",
			setup: jobSetup{rj: func(rj *model.ResolvedJob) { rj.Image = nil }},
			want: []string{
				`job_started {"name":"build","instance":0,"image":""}`,
				`job_finished {"name":"build","status":"failed","exit_code":0,"duration_ms":0,"log":""}`,
			},
			why: "ADR-0323 D2: a plan error is job_started with an empty image, then job_finished",
		},
		{
			name:  "image empty after expanding",
			setup: jobSetup{rj: func(rj *model.ResolvedJob) { rj.Image.Name = "$ZZZ_UNSET_IMAGE" }},
			want: []string{
				`job_started {"name":"build","instance":0,"image":""}`,
				`job_finished {"name":"build","status":"failed","exit_code":0,"duration_ms":0,"log":""}`,
			},
			why: "ADR-0323 D2: the image is the expanded one, not the raw $VAR",
		},
		{
			name: "image expands",
			setup: jobSetup{rj: func(rj *model.ResolvedJob) {
				rj.Image.Name = "$ZZZ_REG/img:1"
				rj.Env = zzzVars("ZZZ_REG", "zzz.example")
			}},
			want: []string{
				`job_started {"name":"build","instance":0,"image":"zzz.example/img:1"}`,
				`job_finished {"name":"build","status":"success","exit_code":0,"duration_ms":0,"log":""}`,
			},
			why: "ADR-0323 D2: image is the one after variable expansion",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, _ := eventLinesOf(t, tc.setup)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("events (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobEmitsNothingWhenTheRuntimeDoesNotOpen(t *testing.T) {
	t.Parallel()

	control, _ := eventLinesOf(t, jobSetup{})
	if len(control) == 0 {
		t.Fatal("control: the same job with an opening runtime emits no events")
	}

	got, run := eventLinesOf(t, jobSetup{jobs: func(f *fakeJobs) { f.openErr = errors.New("zzz cannot open") }})
	if run.err == nil {
		t.Fatal("err = nil, want the environment's error")
	}
	if len(got) != 0 {
		t.Errorf("events = %q, want none: a runtime that does not open is the run's environment error (ADR-0323 D2)", got)
	}
}

func TestRunJobEmitsATripleForEveryAttempt(t *testing.T) {
	t.Parallel()

	rec, em := newRecorder()
	r := newLoggedRun(t, nil, withEvents(em))
	for _, a := range []struct {
		code int
		text string
	}{{1, "first\n"}, {0, "second\n"}} {
		err := r.run(t, a.code, zzzChunk{text: a.text})
		if (err != nil) != (a.code != 0) {
			t.Fatalf("attempt with code %d: err = %v", a.code, err)
		}
	}

	want := []string{
		`job_started {"name":"build","instance":0,"image":"zzz/img:1"}`,
		`job_log {"name":"build","stream":"output","text":"first"}`,
		`job_finished {"name":"build","status":"failed","exit_code":1,"duration_ms":0,"log":".glci/logs/4/build.log"}`,
		`job_started {"name":"build","instance":0,"image":"zzz/img:1"}`,
		`job_log {"name":"build","stream":"output","text":"second"}`,
		`job_finished {"name":"build","status":"success","exit_code":0,"duration_ms":0,"log":".glci/logs/4/build.log"}`,
	}
	if diff := cmp.Diff(want, rec.lines(t)); diff != "" {
		t.Errorf("events (-want +got) (ADR-0323 D3: a retry is a new attempt with its own triple):\n%s", diff)
	}
}

func TestRunJobFinishesAfterTheLastLogAndTheContainerRemoval(t *testing.T) {
	t.Parallel()

	rec, em := newRecorder()
	var jobs *fakeJobs
	closesAt := -1
	rec.onGot = func(ev events.Event) {
		if ev.Type != events.TypeJobFinished {
			return
		}
		jobs.session.mu.Lock()
		defer jobs.session.mu.Unlock()
		closesAt = len(jobs.session.closes)
	}
	got := runFake(t, jobSetup{
		rc: withEvents(em),
		jobs: func(f *fakeJobs) {
			jobs = f
			f.session.emit = []string{"zzz-line"}
		},
	})
	if got.err != nil {
		t.Fatalf("runJob: %v", got.err)
	}
	if closesAt != 1 {
		t.Errorf("containers removed when job_finished was sent = %d, want 1 (ADR-0323 D4)", closesAt)
	}

	var kinds []string
	for _, ev := range rec.events() {
		kinds = append(kinds, string(ev.Type))
	}
	want := []string{"job_started", "job_log", "job_log", "job_finished"}
	if diff := cmp.Diff(want, kinds); diff != "" {
		t.Errorf("kinds (-want +got): the fake session writes one line to each stream:\n%s", diff)
	}
}

func TestRunJobMasksATornSecretInTheEventsTheConsoleAndTheFileAlike(t *testing.T) {
	t.Parallel()

	rec, em := newRecorder()
	r := newLoggedRun(t, nil, func(rc *jobRunContext) {
		withEvents(em)(rc)
		maskedZZZ(rc)
	})
	chunks := []zzzChunk{{text: "token=zzz-secret-"}, {stderr: true, text: "marker-7731 done\n"}}
	if !strings.Contains(chunks[0].text+chunks[1].text, zzzSecret) {
		t.Fatalf("fixture does not hold the secret %q", zzzSecret)
	}
	if err := r.run(t, 0, chunks...); err != nil {
		t.Fatalf("runJob: %v", err)
	}
	file, err := r.logFile(t)
	if err != nil {
		t.Fatalf("reading the log file: %v", err)
	}

	if diff := cmp.Diff([]string{
		`job_started {"name":"build","instance":0,"image":"zzz/img:1"}`,
		`job_log {"name":"build","stream":"output","text":"token=[MASKED] done"}`,
		`job_finished {"name":"build","status":"success","exit_code":0,"duration_ms":0,"log":".glci/logs/4/build.log"}`,
	}, rec.lines(t)); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
	if got, want := r.console.String(), "[build] token=[MASKED] done\n"; got != want {
		t.Errorf("console = %q, want %q", got, want)
	}
	if want := "token=[MASKED] done\n"; file != want {
		t.Errorf("file = %q, want %q", file, want)
	}
	for name, text := range map[string]string{"events": rec.joined(t), "console": r.console.String(), "file": file} {
		if strings.Contains(text, "zzz-secret-marker-7731") || strings.Contains(text, "marker-7731") {
			t.Errorf("%s holds a piece of the secret: %q", name, text)
		}
	}
}
