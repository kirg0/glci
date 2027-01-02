package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

// Trigger jobs run without a container runtime, so the session is the same with and without the docker tag
const repeatConfig = "stages: [build, test]\n" +
	"zzz-a:\n  stage: build\n  trigger: zzz/child\n" +
	"zzz-b:\n  stage: test\n  needs: [zzz-a]\n  trigger: zzz/child\n" +
	"zzz-m:\n  stage: test\n  needs: []\n  when: manual\n  trigger: zzz/child\n"

const brokenRepeatConfig = "zzz-a: [\n"

type repeatStep struct {
	job    string
	before func(t *testing.T)
}

type repeatSession struct {
	t     *testing.T
	steps []repeatStep
	runs  [][]events.Event
}

func (r *repeatSession) run(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
	first, err := drainRunChannel(opts.Events)
	if err != nil {
		return err
	}
	r.runs = append(r.runs, first)
	if opts.Rerun == nil {
		r.t.Error("Options.Rerun is nil")

		return nil
	}
	for _, step := range r.steps {
		if step.before != nil {
			step.before(r.t)
		}
		ch := opts.Rerun(step.job)
		if ch == nil {
			r.t.Errorf("Rerun(%q) returned no channel", step.job)

			return nil
		}
		evs, err := drainRunChannel(ch)
		if err != nil {
			return err
		}
		r.runs = append(r.runs, evs)
	}

	return nil
}

type pickedJob struct {
	Name   string
	Manual bool
}

func pickedOf(evs []events.Event) []pickedJob {
	var out []pickedJob
	for _, ev := range evs {
		if s, ok := ev.Data.(events.JobsSelected); ok {
			for _, j := range s.Jobs {
				out = append(out, pickedJob{j.Name, j.AwaitsManual})
			}
		}
	}

	return out
}

func verdictOf(evs []events.Event) (events.PipelineFinished, bool) {
	for _, ev := range evs {
		if f, ok := ev.Data.(events.PipelineFinished); ok {
			return f, true
		}
	}

	return events.PipelineFinished{}, false
}

func rewrite(dir, config string) func(t *testing.T) {
	return func(t *testing.T) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".gitlab-ci.yml"), []byte(config), 0o600); err != nil {
			t.Fatalf("rewriting the configuration: %v", err)
		}
	}
}

func TestRunTUIRepeatSelectsByTheKey(t *testing.T) {
	t.Parallel()
	a, b := pickedJob{Name: "zzz-a"}, pickedJob{Name: "zzz-b"}
	m, played := pickedJob{Name: "zzz-m", Manual: true}, pickedJob{Name: "zzz-m"}
	tests := []struct {
		name string
		args []string
		jobs []string
		want [][]pickedJob
		why  string
	}{
		{"r repeats the whole command line", nil, []string{""}, [][]pickedJob{{a, b, m}, {a, b, m}}, "no names, every job"},
		{"r repeats the names", []string{"zzz-b"}, []string{""}, [][]pickedJob{{a, b}, {a, b}}, "D5: the same names"},
		{"R runs the job with its ancestors", nil, []string{"zzz-b"}, [][]pickedJob{{a, b, m}, {a, b}}, "D6: as glci run <name>"},
		{"R keeps --no-needs", []string{"--no-needs"}, []string{"zzz-b"}, [][]pickedJob{{a, b, m}, {b}}, "D6: the ban on other jobs stays"},
		{"R keeps --stage", []string{"--stage", "test", "--no-needs"}, []string{"zzz-b"}, [][]pickedJob{{b, m}, {b}}, "D6: the flags of the command line stay"},
		{"R plays a manual job, r returns to the names", []string{"zzz-b"}, []string{"zzz-m", ""}, [][]pickedJob{{a, b}, {played}, {a, b}}, "D5, D7: R is play, r is the command line"},
		{"r after R forgets that R played", nil, []string{"zzz-m", ""}, [][]pickedJob{{a, b, m}, {played}, {a, b, m}}, "D7: the name is not added to --manual"},
		{"R keeps --manual", []string{"--manual", "zzz-m"}, []string{"zzz-b", ""}, [][]pickedJob{{a, b, played}, {a, b}, {a, b, played}}, "D5: --manual holds across the repeats"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := screenDir(t, repeatConfig)
			rec := &repeatSession{t: t}
			for _, job := range tt.jobs {
				rec.steps = append(rec.steps, repeatStep{job: job})
			}
			got := runCLIWithScreen(t, runArgs(dir, tt.args...), true, rec.run)
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			var selected [][]pickedJob
			for _, run := range rec.runs {
				selected = append(selected, pickedOf(run))
			}
			if diff := cmp.Diff(tt.want, selected); diff != "" {
				t.Errorf("why: %s\njobs_selected per run (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestRunTUIExitCodeIsOfTheLastRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		first, second string
		want          int
		why           string
	}{
		{"green after red", brokenRepeatConfig, repeatConfig, 0, "D10: a fixed pipeline ends in 0"},
		{"red after green", repeatConfig, brokenRepeatConfig, 2, "D10: the code is not the best one either"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := screenDir(t, tt.first)
			rec := &repeatSession{t: t, steps: []repeatStep{{before: rewrite(dir, tt.second)}}}
			got := runCLIWithScreen(t, runArgs(dir), true, rec.run)
			if got.code != tt.want {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tt.why, got.code, tt.want, got.stderr)
			}
			if len(rec.runs) != 2 {
				t.Fatalf("runs = %d, want 2", len(rec.runs))
			}
			first, ok1 := verdictOf(rec.runs[0])
			second, ok2 := verdictOf(rec.runs[1])
			if !ok1 || !ok2 || first.ExitCode == second.ExitCode || second.ExitCode != tt.want {
				t.Errorf("why: every run ends in its own pipeline_finished, and the YAML is read again\nverdicts = %+v, %+v", first, second)
			}
		})
	}
}

func TestRunTUIQuitDuringARepeatIsCode3(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, repeatConfig)
	quit := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
		if _, err := drainRunChannel(opts.Events); err != nil {
			return err
		}
		rewrite(dir, delayedConfig)(t)
		for ev := range opts.Rerun("") {
			if ev.Type == events.TypeChecksFinished {
				return nil
			}
		}
		t.Error("the repeat ended before the quit: the test proves nothing")

		return nil
	}
	done := make(chan cliRun, 1)
	go func() { done <- runCLIWithScreen(t, runArgs(dir), true, quit) }()
	select {
	case got := <-done:
		if got.code != 3 {
			t.Errorf("why: D10, a repeat cut short is 3\nexit code = %d, want 3\nstderr: %s", got.code, got.stderr)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("q during a repeat does not cancel it")
	}
}

func TestRunTUIRepeatWritesEveryStreamAndTheLastReport(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, brokenRepeatConfig)
	out := testfs.TempDir(t)
	stream, junit := filepath.Join(out, "stream.ndjson"), filepath.Join(out, "junit.xml")
	var firstReport string
	rec := &repeatSession{t: t, steps: []repeatStep{{before: func(t *testing.T) {
		firstReport = readText(t, junit)
		rewrite(dir, repeatConfig)(t)
	}}}}
	got := runCLIWithScreen(t, runArgs(dir, "--json", stream, "--junit", junit), true, rec.run)
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	count := map[string]int{}
	for _, k := range streamEventNames(t, readText(t, stream)) {
		count[k]++
	}
	if count["run_started"] != 2 || count["pipeline_finished"] != 2 {
		t.Errorf("why: D10, --json takes the streams one after another\nrun_started = %d, pipeline_finished = %d", count["run_started"], count["pipeline_finished"])
	}
	if !strings.Contains(firstReport, "<failure") && !strings.Contains(firstReport, "<error ") {
		t.Fatalf("control: the report of the broken run names no failure:\n%s", firstReport)
	}
	last := readText(t, junit)
	if strings.Contains(last, "<failure") || strings.Contains(last, "<error ") || strings.Count(last, "<testsuites") != 1 {
		t.Errorf("why: D10, --junit holds the last run only\nreport:\n%s", last)
	}
}

func TestRunTUIRepeatAfterAReportThatCannotBeOpened(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, repeatConfig)
	reports := filepath.Join(testfs.TempDir(t), "reports")
	path := filepath.Join(reports, "junit.xml")
	unblock := func(t *testing.T) {
		t.Helper()
		if err := os.RemoveAll(reports); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(reports, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	block := func(t *testing.T) {
		t.Helper()
		if err := os.RemoveAll(reports); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(reports, []byte("zzz"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	unblock(t)
	rec := &repeatSession{t: t, steps: []repeatStep{{before: block}, {before: unblock}}}
	got := runCLIWithScreen(t, runArgs(dir, "--junit", path), true, rec.run)
	if got.code != 0 {
		t.Errorf("why: the code is of the last run\nexit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if len(rec.runs) != 3 {
		t.Fatalf("runs = %d, want 3", len(rec.runs))
	}
	if len(rec.runs[1]) != 0 {
		t.Errorf("why: the failed repeat closes its channel without a run\nevents = %v", runTypes(rec.runs[1]))
	}
	if _, ok := verdictOf(rec.runs[2]); !ok {
		t.Errorf("why: the next repeat runs\nevents = %v", runTypes(rec.runs[2]))
	}

	unblock(t)
	last := &repeatSession{t: t, steps: []repeatStep{{before: block}}}
	got = runCLIWithScreen(t, runArgs(dir, "--junit", path), true, last.run)
	if got.code == 0 || got.stderr == "" {
		t.Errorf("why: a last run that did not start is not a success and says why\nexit code = %d, stderr = %q", got.code, got.stderr)
	}
}

func TestRunTUIRepeatIsOfferedUnderNonInteractive(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, repeatConfig)
	rec := &screenRecorder{drain: true}
	if got := runCLIWithScreen(t, runArgs(dir, "--non-interactive"), true, rec.run); got.code != 0 {
		t.Fatalf("exit code = %d\nstderr: %s", got.code, got.stderr)
	}
	if rec.opts.Rerun == nil || rec.opts.Recheck != nil {
		t.Errorf("why: D5, r and R ask nothing\nRerun set = %v, Recheck set = %v", rec.opts.Rerun != nil, rec.opts.Recheck != nil)
	}
	check := &screenRecorder{drain: true}
	runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), true, check.run)
	if check.calls != 1 || check.opts.Rerun != nil {
		t.Errorf("why: D5, only glci run repeats\ncalls = %d, Rerun set = %v", check.calls, check.opts.Rerun != nil)
	}
}
