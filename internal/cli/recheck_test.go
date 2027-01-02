package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

const undefinedConfig = "build:\n  script: echo $ZZZ_NOPE\n"

var shadowAnswer = tui.Answer{Store: "session", Field: "CI_COMMIT_REF_NAME", Value: "zzz"}

func drainRunChannel(ch <-chan events.Event) ([]events.Event, error) {
	var out []events.Event
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out, nil
			}
			out = append(out, ev)
		case <-timeout:
			return out, errors.New("a run channel was not closed within 10s")
		}
	}
}

type sessionRecorder struct {
	answers [][]tui.Answer
	runs    [][]events.Event
	opts    tui.Options
}

func (r *sessionRecorder) run(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
	r.opts = opts
	first, err := drainRunChannel(opts.Events)
	if err != nil {
		return err
	}
	r.runs = append(r.runs, first)
	chans := make([]<-chan events.Event, 0, len(r.answers))
	for _, a := range r.answers {
		chans = append(chans, opts.Recheck(a))
	}
	for _, ch := range chans {
		evs, err := drainRunChannel(ch)
		if err != nil {
			return err
		}
		r.runs = append(r.runs, evs)
	}

	return nil
}

func checkStatusOf(evs []events.Event, id string) string {
	for _, ev := range evs {
		if r, ok := ev.Data.(events.CheckResult); ok && r.ID == id {
			return r.Status
		}
	}

	return "absent"
}

func runTypes(evs []events.Event) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = string(ev.Type)
	}

	return out
}

func TestCheckTUIRechecksRunInOrderAndTheCodeIsTheLastRuns(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, undefinedConfig)
	base := []string{"--output", "tui", "--fail-on", "warn"}

	control := runCLI(t, checkArgs(dir, "--output", "json", "--fail-on", "warn", "--var", "ZZZ_NOPE=zzz"))
	shadowed := runCLI(t, checkArgs(dir, "--output", "json", "--fail-on", "warn", "--var", "ZZZ_NOPE=zzz", "--var", "CI_COMMIT_REF_NAME=zzz"))
	if control.code != 0 || shadowed.code != 4 {
		t.Fatalf("control: code %d without and %d with the shadowing variable, want 0 and 4: the fixture must tell the runs apart by code", control.code, shadowed.code)
	}

	defines := tui.Answer{Store: "session", Field: "ZZZ_NOPE", Value: "zzz"}
	table := []struct {
		name      string
		answers   [][]tui.Answer
		code      int
		undefined []string
		shadow    []string
		why       string
	}{
		{"no answers", nil, 4, []string{"needs_input"}, []string{"pass"}, "ADR-0294 D9: an unanswered needs_input of the last run counts by its severity, warn under --fail-on warn"},
		{"answer makes the last run fail", [][]tui.Answer{{shadowAnswer}}, 4, []string{"needs_input", "needs_input"}, []string{"pass", "fail"}, "ADR-0294 D4: the code is of the last run, 4 although the first ended in 0"},
		{"answered last run after a failing one", [][]tui.Answer{{shadowAnswer}, {defines}}, 0, []string{"needs_input", "needs_input", "pass"}, []string{"pass", "fail", "pass"}, "ADR-0294 D4: the code is of the last run, 0 although the one before ended in 4"},
		{"answer defines the variable", [][]tui.Answer{{defines}}, 0, []string{"needs_input", "pass"}, []string{"pass", "pass"}, "ADR-0294 D2: a session value reaches the next run as --var"},
		{"answers queued back to back", [][]tui.Answer{{defines}, {shadowAnswer, defines}}, 4, []string{"needs_input", "pass", "pass"}, []string{"pass", "pass", "fail"}, "ADR-0294 D4: runs go one after another in the order asked, each with its own answers"},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			rec := &sessionRecorder{answers: c.answers}
			got := runCLIWithScreen(t, checkArgs(dir, base...), true, rec.run)

			if rec.opts.Recheck == nil {
				t.Fatalf("why: ADR-0294 D4: the screen gets a Recheck by default\nOptions.Recheck is nil; stderr: %s", got.stderr)
			}
			if got.code != c.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", c.why, got.code, c.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: ADR-0282 D7: stdout stays empty\nstdout = %q", got.stdout)
			}
			if len(rec.runs) != len(c.answers)+1 {
				t.Fatalf("why: one run for the start and one per answer set\nruns = %d, want %d", len(rec.runs), len(c.answers)+1)
			}
			var undefined, shadow []string
			for i, run := range rec.runs {
				undefined = append(undefined, checkStatusOf(run, "var.undefined"))
				shadow = append(shadow, checkStatusOf(run, "var.shadow"))
				names := runTypes(run)
				if len(names) < 4 || names[0] != "run_started" || names[len(names)-1] != "pipeline_finished" {
					t.Errorf("why: ADR-0294 D7: every run is bounded by its own start and pipeline_finished\nrun %d types = %v", i+1, names)
				}
			}
			if diff := cmp.Diff(c.undefined, undefined); diff != "" {
				t.Errorf("why: %s\nvar.undefined per run (-want +got):\n%s", c.why, diff)
			}
			if diff := cmp.Diff(c.shadow, shadow); diff != "" {
				t.Errorf("why: %s\nvar.shadow per run (-want +got):\n%s", c.why, diff)
			}
		})
	}
}

func TestCheckTUIRecheckFeedsTheFilesPerADR0294D7(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, undefinedConfig)
	run := func(t *testing.T, answers [][]tui.Answer) (*sessionRecorder, string, string) {
		t.Helper()
		out := testfs.TempDir(t)
		jsonFile := filepath.Join(out, "stream.ndjson")
		junitFile := filepath.Join(out, "report.xml")
		rec := &sessionRecorder{answers: answers}
		got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--fail-on", "warn", "--json", jsonFile, "--junit", junitFile), true, rec.run)
		if got.code != 0 && got.code != 4 {
			t.Fatalf("exit code = %d\nstderr: %s", got.code, got.stderr)
		}
		stream, err := os.ReadFile(jsonFile)
		if err != nil {
			t.Fatalf("reading the --json file: %v", err)
		}
		report, err := os.ReadFile(junitFile)
		if err != nil {
			t.Fatalf("reading the --junit file: %v", err)
		}

		return rec, string(stream), string(report)
	}

	rec, stream, junit := run(t, [][]tui.Answer{{shadowAnswer}, {{Store: "session", Field: "ZZZ_NOPE", Value: "zzz"}}})
	if len(rec.runs) != 3 {
		t.Fatalf("setup: %d runs, want 3", len(rec.runs))
	}
	var want []string
	for _, r := range rec.runs {
		types := runTypes(r)
		details := slices.Index(types, "")
		if details < 1 || types[details-1] != "pipeline_resolved" {
			t.Fatalf("why: ADR-0472 D2: every run hands the screen the job details right after pipeline_resolved\nchannel types = %q", types)
		}
		want = append(want, slices.Delete(types, details, details+1)...)
	}
	got := streamEventNames(t, stream)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("why: ADR-0294 D7: the --json file holds every run, one after another\nevent types (-channels +file):\n%s", diff)
	}
	starts := 0
	for i, name := range got {
		if name == "run_started" {
			starts++
			if i > 0 && got[i-1] != "pipeline_finished" {
				t.Errorf("why: ADR-0294 D7: a run starts right after the previous pipeline_finished\nevent %d is preceded by %q", i, got[i-1])
			}
		}
	}
	if starts != 3 {
		t.Errorf("run_started appears %d times in the file, want 3", starts)
	}

	_, _, junitAfterShadow := run(t, [][]tui.Answer{{shadowAnswer}})
	if !strings.Contains(junitAfterShadow, "var.shadow") || !strings.Contains(junitAfterShadow, "<failure") {
		t.Fatalf("control: the JUnit of a session ending on the shadowing run has no var.shadow failure:\n%s", junitAfterShadow)
	}
	if strings.Contains(junit, "<failure") {
		t.Errorf("why: ADR-0294 D7: JUnit holds the last run only; the last run is answered and clean\n%s", junit)
	}

	_, _, junitUnanswered := run(t, nil)
	if !strings.Contains(junitUnanswered, "var.undefined") || !strings.Contains(junitUnanswered, "<failure") {
		t.Errorf("why: ADR-0294 D9: an unanswered needs_input in the last TUI run is a failure in JUnit, as the code 4 counts it\n%s", junitUnanswered)
	}
}

func TestCheckTUINonInteractiveHasNoRecheckAndFailsTheFinding(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, undefinedConfig)

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--fail-on", "warn", "--non-interactive"), true, rec.run)

	if rec.calls != 1 {
		t.Fatalf("the runner was called %d times, want 1", rec.calls)
	}
	if rec.opts.Recheck != nil {
		t.Error("why: ADR-0294 D5: --non-interactive has no form, so no Recheck\nOptions.Recheck is set")
	}
	if status := checkStatusOf(rec.got, "var.undefined"); status != "fail" {
		t.Errorf("why: ADR-0294 D5/D9: needs_input collapses to fail\nvar.undefined = %s", status)
	}
	if got.code != 4 {
		t.Errorf("why: ADR-0294 D9: the finding counts at its severity under --fail-on warn\nexit code = %d, want 4\nstderr: %s", got.code, got.stderr)
	}
	prompted := &screenRecorder{drain: true}
	runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--fail-on", "warn"), true, prompted.run)
	if prompted.opts.Recheck == nil || checkStatusOf(prompted.got, "var.undefined") != "needs_input" {
		t.Errorf("control: without --non-interactive the screen gets Recheck and the finding asks\nRecheck nil = %v, var.undefined = %s", prompted.opts.Recheck == nil, checkStatusOf(prompted.got, "var.undefined"))
	}
}

type streamedFix struct {
	Kind  string `json:"kind"`
	Field string `json:"field"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
	Store string `json:"store"`
}

func TestCheckPlainKeepsTheFindingFailedWithFixes(t *testing.T) {
	t.Parallel()
	dir := screenDir(t, undefinedConfig)
	got := runCLI(t, checkArgs(dir, "--output", "json", "--fail-on", "warn"))

	type found struct {
		ID     string        `json:"id"`
		Status string        `json:"status"`
		Fixes  []streamedFix `json:"fixes"`
	}
	var undefined []found
	for i, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		if env.Event != "check_result" {
			continue
		}
		var one found
		if err := json.Unmarshal(env.Data, &one); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if one.ID == "var.undefined" {
			undefined = append(undefined, one)
		}
	}
	if len(undefined) != 1 {
		t.Fatalf("var.undefined appears %d times in the stream, want 1", len(undefined))
	}
	if undefined[0].Status != "fail" {
		t.Errorf("why: ADR-0294 D9: plain and json keep the finding as fail\nstatus = %s", undefined[0].Status)
	}
	if len(undefined[0].Fixes) != 1 {
		t.Fatalf("why: ADR-0294 D9: Fixes are filled in both modes\nfixes = %+v", undefined[0].Fixes)
	}
	f := undefined[0].Fixes[0]
	if f.Kind != "prompt_value" || f.Field != "ZZZ_NOPE" || f.Label != "ZZZ_NOPE" || f.Store != "session" || !strings.Contains(f.Hint, "jobs:build:script") {
		t.Errorf("why: ADR-0294 D9: the fix asks for the missing name into the session\nfix = %+v", f)
	}
	if got.code != 4 {
		t.Errorf("exit code = %d, want 4", got.code)
	}
}
