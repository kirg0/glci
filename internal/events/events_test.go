package events_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/events"
)

var specFile = filepath.Join("..", "..", "SPEC.md")

var stamp = time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)

type recorder struct {
	got []events.Event
}

func (r *recorder) Emit(ev events.Event) { r.got = append(r.got, ev) }

func TestTypesMatchTheSpecification(t *testing.T) {
	t.Parallel()

	want := specEventNames(t)
	got := make(map[string]bool, len(events.Types()))
	for _, typ := range events.Types() {
		if got[string(typ)] {
			t.Errorf("event %q is declared twice", typ)
		}
		got[string(typ)] = true
	}

	for _, name := range want {
		if !got[name] {
			t.Errorf("SPEC §16.1 names the event %q and internal/events does not declare it", name)
		}
	}
	for name := range got {
		if !contains(want, name) {
			t.Errorf("internal/events declares the event %q, which SPEC §16.1 does not name", name)
		}
	}
}

func TestEmitterStampsEveryEvent(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	em := events.NewEmitter(rec, func() time.Time { return stamp })
	em.Emit(events.TypeRunStarted, events.RunStarted{Command: "lint"})

	if len(rec.got) != 1 {
		t.Fatalf("emitted %d events, want 1", len(rec.got))
	}
	ev := rec.got[0]
	if ev.Schema != events.Schema {
		t.Errorf("schema = %q, want %q", ev.Schema, events.Schema)
	}
	if !ev.TS.Equal(stamp) {
		t.Errorf("ts = %v, want %v", ev.TS, stamp)
	}
	if ev.Type != events.TypeRunStarted {
		t.Errorf("event = %q, want %q", ev.Type, events.TypeRunStarted)
	}
}

func TestEmitterWithoutSinkIsSilent(t *testing.T) {
	t.Parallel()

	var nilEmitter *events.Emitter
	nilEmitter.Emit(events.TypeError, events.Error{Code: "cfg.yaml"})
	events.NewEmitter(nil, nil).Emit(events.TypeError, events.Error{Code: "cfg.yaml"})
}

func TestNDJSONWritesTheEnvelope(t *testing.T) {
	t.Parallel()

	var buf strings.Builder
	sink := events.NewNDJSON(&buf)
	em := events.NewEmitter(sink, func() time.Time { return stamp })

	em.Emit(events.TypeRunStarted, events.RunStarted{
		Version: "dev", Command: "lint", Profile: "default", ConfigHash: "abc",
	})
	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status: "success", ExitCode: 0, DurationMS: 3, Counters: map[string]int{"jobs": 2},
	})

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("wrote %d lines, want 2: %q", len(lines), buf.String())
	}

	want := []string{
		`{"schema":"glci.v1","event":"run_started","ts":"2026-07-27T10:00:00Z","data":{"version":"dev","command":"lint","profile":"default","config_hash":"abc"}}`,
		`{"schema":"glci.v1","event":"pipeline_finished","ts":"2026-07-27T10:00:00Z","data":{"status":"success","exit_code":0,"duration_ms":3,"counters":{"jobs":2}}}`,
	}
	for i, line := range lines {
		if line != want[i] {
			t.Errorf("line %d =\n%s\nwant\n%s", i+1, line, want[i])
		}
		var into map[string]any
		if err := json.Unmarshal([]byte(line), &into); err != nil {
			t.Errorf("line %d does not parse as JSON: %v", i+1, err)
		}
	}
}

func TestNDJSONKeepsDataAnObject(t *testing.T) {
	t.Parallel()

	var buf strings.Builder
	events.NewEmitter(events.NewNDJSON(&buf), func() time.Time { return stamp }).
		Emit(events.TypeChecksFinished, nil)

	if !strings.Contains(buf.String(), `"data":{}`) {
		t.Errorf("line = %q, want it to carry an empty data object", buf.String())
	}
}

func TestNDJSONDropsWhatItCannotMarshal(t *testing.T) {
	t.Parallel()

	var buf strings.Builder
	em := events.NewEmitter(events.NewNDJSON(&buf), func() time.Time { return stamp })
	em.Emit(events.TypeError, make(chan int))
	em.Emit(events.TypeError, events.Error{Code: "cfg.yaml", Message: "broken"})

	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Errorf("wrote %d lines, want 1: %q", n, buf.String())
	}
}

func specEventNames(t *testing.T) []string {
	t.Helper()

	src, err := os.ReadFile(specFile)
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", specFile)
	}
	if err != nil {
		t.Fatalf("read %s: %v", specFile, err)
	}

	heading := regexp.MustCompile(`^#{2,6}\s+([0-9]+(?:\.[0-9]+)*)`)
	cell := regexp.MustCompile(`^\|\s*` + "`" + `([a-z_]+)` + "`" + `\s*\|`)

	var names []string
	inside, body := false, false
	for _, line := range strings.Split(string(src), "\n") {
		if m := heading.FindStringSubmatch(line); m != nil {
			inside = m[1] == "16.1"
			body = false

			continue
		}
		if !inside {
			continue
		}
		if strings.HasPrefix(line, "|---") {
			body = true

			continue
		}
		if !body {
			continue
		}
		if !strings.HasPrefix(line, "|") {
			break
		}
		if m := cell.FindStringSubmatch(line); m != nil {
			names = append(names, m[1])
		}
	}
	if len(names) == 0 {
		t.Fatalf("no event names found in §16.1 of %s; the table moved or changed shape", specFile)
	}

	return names
}

func contains(list []string, want string) bool {
	for _, got := range list {
		if got == want {
			return true
		}
	}

	return false
}
