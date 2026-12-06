package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
)

func TestExecuteClosesTheBriefStreamOnAPanic(t *testing.T) {
	t.Parallel()

	run := func(em *events.Emitter, _ *streamFile) {
		emitStarted(em)
		em.Emit(events.TypePipelineResolved, events.PipelineResolved{Created: true, Stages: []string{"zzz"}, Jobs: []events.ResolvedJob{}})
		em.Emit(events.TypeCheckResult, events.CheckResult{ID: "zzz.pass", Status: "pass"})
		em.Emit(events.TypeCheckResult, events.CheckResult{ID: "zzz.fail", Status: "fail"})
		panic("zzz broken invariant")
	}
	tests := []struct {
		form   string
		stdout []string
	}{
		{form: "json", stdout: []string{"run_started", "pipeline_resolved", "check_result", "check_result", "error", "pipeline_finished"}},
		{form: "json-brief", stdout: []string{"run_started", "check_result", "error", "pipeline_finished"}},
	}
	for _, tc := range tests {
		t.Run(tc.form, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "stream.ndjson")
			code, stdout, stderr := runPanickingStream(t, []string{"--output", tc.form, "--json", path}, run)

			if code != 5 {
				t.Errorf("exit code = %d, want 5", code)
			}
			if want := "glci: internal error: zzz broken invariant\n"; stderr != want {
				t.Errorf("stderr = %q, want %q", stderr, want)
			}
			lines := splitPanicLines(t, "stdout", stdout)
			if diff := cmp.Diff(tc.stdout, panicEventNames(lines)); diff != "" {
				t.Errorf("stdout events (-want +got):\n%s", diff)
			}
			checkPanicTail(t, "stdout", lines[len(lines)-2], lines[len(lines)-1])

			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("reading the --json file: %v", err)
			}
			wantFile := []string{"run_started", "pipeline_resolved", "check_result", "check_result", "error", "pipeline_finished"}
			if diff := cmp.Diff(wantFile, panicEventNames(splitPanicLines(t, "file", string(raw)))); diff != "" {
				t.Errorf("file events (-want +got): the file keeps the full stream under either form\n%s", diff)
			}
		})
	}
}
