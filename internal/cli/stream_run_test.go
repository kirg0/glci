package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	runStreamName   = "run_two_stages"
	runStreamSecret = "zzz-run-secret-5521"
	runStreamConfig = "stages: [one, two]\n" +
		"default:\n  image: alpine:3\n" +
		"first:\n  stage: one\n  script:\n" +
		"    - echo \"out $ZZZ_RUN_TOKEN\"\n" +
		"    - sleep 1 && echo \"err $ZZZ_RUN_TOKEN\" >&2\n" +
		"second:\n  stage: two\n  script:\n    - echo second-ok\n"
	runStreamLocalConfig = "secrets:\n  - name: ZZZ_RUN_TOKEN\n    masked: true\n"
)

var runStreamGoldens = []string{runStreamName}

var (
	runStreamKept    = []string{"run_started", "pipeline_resolved", "jobs_selected", "job_started", "job_log", "job_finished", "pipeline_finished"}
	runStreamDropped = []string{"checks_planned", "check_started", "check_result", "checks_finished"}
)

func projectRunStream(t *testing.T, stream string) string {
	t.Helper()

	var kept []string
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		switch {
		case slices.Contains(runStreamKept, ev.Event):
			kept = append(kept, line)
		case !slices.Contains(runStreamDropped, ev.Event):
			t.Errorf("line %d: event %s is neither kept nor a check event of the gate", i+1, ev.Event)
		}
	}

	return strings.Join(kept, "\n") + "\n"
}

const echoOpen = ` output "\x1b[32;1m$ `

func isCommandEcho(line string) bool { return strings.Contains(line, echoOpen) }

func withoutCommandEchoes(digest []string) []string {
	return slices.DeleteFunc(slices.Clone(digest), isCommandEcho)
}

func commandEchoes(digest []string) []string {
	return slices.DeleteFunc(slices.Clone(digest), func(line string) bool { return !isCommandEcho(line) })
}

func jobEventDigest(t *testing.T, stream string) []string {
	t.Helper()

	var out []string
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		var d struct {
			Name     string  `json:"name"`
			Instance *int    `json:"instance"`
			Image    *string `json:"image"`
			Stream   string  `json:"stream"`
			Text     *string `json:"text"`
			Status   string  `json:"status"`
			ExitCode *int    `json:"exit_code"`
		}
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			t.Fatalf("line %d: data: %v", i+1, err)
		}
		switch ev.Event {
		case "job_started":
			if d.Instance == nil || d.Image == nil {
				t.Fatalf("line %d: job_started lacks instance or image: %s", i+1, ev.Data)
			}
			out = append(out, "job_started "+d.Name+" instance="+strconv.Itoa(*d.Instance)+" image="+*d.Image)
		case "job_log":
			if d.Text == nil {
				t.Fatalf("line %d: job_log lacks text: %s", i+1, ev.Data)
			}
			out = append(out, "job_log "+d.Name+" "+d.Stream+" "+strconv.Quote(*d.Text))
		case "job_finished":
			if d.ExitCode == nil {
				t.Fatalf("line %d: job_finished lacks exit_code: %s", i+1, ev.Data)
			}
			out = append(out, "job_finished "+d.Name+" "+d.Status+" exit_code="+strconv.Itoa(*d.ExitCode))
		}
	}

	return out
}

func checkRunStream(t *testing.T, stream string) {
	t.Helper()

	lines := checkStreamLines(t, stream, specStreamTable(t))
	if first, last := lines[0].Event, lines[len(lines)-1].Event; first != "run_started" || last != "pipeline_finished" {
		t.Errorf("stream opens with %s and closes with %s, want run_started and pipeline_finished", first, last)
	}
	if strings.Contains(stream, runStreamSecret) {
		t.Errorf("the stream holds the masked value %q (SPEC §6.5: masking is before serialisation)", runStreamSecret)
	}

	want := []string{
		"job_started first instance=0 image=alpine:3",
		`job_log first output "out [MASKED]"`,
		`job_log first output "err [MASKED]"`,
		"job_finished first success exit_code=0",
		"job_started second instance=0 image=alpine:3",
		`job_log second output "second-ok"`,
		"job_finished second success exit_code=0",
	}
	digest := jobEventDigest(t, stream)
	wantEchoes := []string{
		`job_log first output "\x1b[32;1m$ echo \"out $ZZZ_RUN_TOKEN\"\x1b[0;m"`,
		`job_log first output "\x1b[32;1m$ sleep 1 && echo \"err $ZZZ_RUN_TOKEN\" >&2\x1b[0;m"`,
		`job_log second output "\x1b[32;1m$ echo second-ok\x1b[0;m"`,
	}
	if diff := cmp.Diff(wantEchoes, commandEchoes(digest)); diff != "" {
		t.Errorf("command echoes of the runner (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, withoutCommandEchoes(digest)); diff != "" {
		t.Errorf("job events (-want +got) (ADR-0323 D2-D6, --concurrency 1 runs the stages in order):\n%s", diff)
	}
}

func TestRunStreamGoldenHoldsTheJobEventContract(t *testing.T) {
	t.Parallel()

	golden, err := os.ReadFile(filepath.Join(streamGoldenDir, runStreamName+".ndjson"))
	if err != nil {
		t.Fatalf("reading the golden: %v; it is written by `go test -tags docker ./internal/cli -run TestRunStreamMatchesTheGolden -update`", err)
	}
	checkRunStream(t, string(golden))
	if projectRunStream(t, string(golden)) != string(golden) {
		t.Errorf("the golden is not a fixed point of the projection: it holds events the projection drops")
	}
	for i, line := range strings.Split(strings.TrimSuffix(string(golden), "\n"), "\n") {
		if !strings.Contains(line, `"ts":"`+fixedTS+`"`) {
			t.Errorf("line %d: ts is not the fixed %s: the golden is normalised (ADR-0222)", i+1, fixedTS)
		}
	}
}
