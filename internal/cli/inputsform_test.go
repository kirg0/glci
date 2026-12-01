package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

const askedTemplate = "spec:\n  inputs:\n    count:\n      type: number\n      description: How many runners\n" +
	"    stage:\n      options: [build, test]\n---\njob:\n  script: [ok]\n"

func askedArgs(dir string, extra ...string) []string {
	return checkArgs(dir, append([]string{"-f", "tmpl.yml", "--as-template", "--fail-on", "warn"}, extra...)...)
}

func inputFixes() []events.Fix {
	return []events.Fix{
		{Kind: "prompt_value", Field: "inputs.count", Label: "How many runners", Hint: "type: number", Store: "session"},
		{Kind: "prompt_value", Field: "inputs.stage", Label: "stage", Hint: `type: string, options: "build", "test"`, Store: "session"},
	}
}

func answerOf(field, value string) tui.Answer {
	return tui.Answer{Store: "session", Field: field, Value: value}
}

func TestCheckTUIAsksTheInputsOfATemplateAndRechecksWithTheAnswers(t *testing.T) {
	t.Parallel()
	dir := treeDir(t, map[string]string{"tmpl.yml": askedTemplate})

	right := []tui.Answer{answerOf("inputs.count", "5"), answerOf("inputs.stage", "build")}
	table := []struct {
		name    string
		answers [][]tui.Answer
		code    int
		want    []string
		fixes   [][]events.Fix
		why     string
	}{
		{
			name: "no answers", answers: nil, code: 2,
			want: []string{"needs_input"}, fixes: [][]events.Fix{inputFixes()},
			why: "ADR-0297 D1: both required inputs are asked; unanswered, the finding counts by its severity",
		},
		{
			name: "both answered", answers: [][]tui.Answer{right}, code: 0,
			want: []string{"needs_input", "pass"}, fixes: [][]events.Fix{inputFixes(), {}},
			why: "ADR-0297 D3: the answers reach phase 3b of the next run",
		},
		{
			name: "one refused, then both right", answers: [][]tui.Answer{{answerOf("inputs.count", "five"), answerOf("inputs.stage", "build")}, right}, code: 0,
			want:  []string{"needs_input", "needs_input", "pass"},
			fixes: [][]events.Fix{inputFixes(), inputFixes()[:1], {}},
			why:   "ADR-0297 D1: a refused answer is asked again, and the accepted one is not",
		},
		{
			name: "a variable answer beside an input answer", answers: [][]tui.Answer{{answerOf("ZZZ_NOPE", "v"), answerOf("inputs.count", "5"), answerOf("inputs.stage", "test")}}, code: 0,
			want: []string{"needs_input", "pass"}, fixes: [][]events.Fix{inputFixes(), {}},
			why: "ADR-0297 D2: an input answer is no variable and a variable answer is no input",
		},
	}
	for _, c := range table {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			rec := &sessionRecorder{answers: c.answers}
			got := runCLIWithScreen(t, askedArgs(dir, "--output", "tui"), true, rec.run)

			if rec.opts.Recheck == nil {
				t.Fatalf("why: ADR-0294 D4: the screen gets a Recheck\nstderr: %s", got.stderr)
			}
			if got.code != c.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", c.why, got.code, c.code, got.stderr)
			}
			if len(rec.runs) != len(c.want) {
				t.Fatalf("runs = %d, want %d\nstderr: %s", len(rec.runs), len(c.want), got.stderr)
			}
			var statuses []string
			var fixes [][]events.Fix
			for _, run := range rec.runs {
				statuses = append(statuses, checkStatusOf(run, "inc.inputs"))
				fixes = append(fixes, formCheckResult(t, run, "inc.inputs").Fixes)
			}
			if diff := cmp.Diff(c.want, statuses); diff != "" {
				t.Errorf("why: %s\ninc.inputs per run (-want +got):\n%s", c.why, diff)
			}
			if diff := cmp.Diff(c.fixes, fixes); diff != "" {
				t.Errorf("why: %s\nfixes per run (-want +got):\n%s", c.why, diff)
			}
		})
	}
}

func TestCheckTUINonInteractiveFailsTheTemplateInputsWithFixes(t *testing.T) {
	t.Parallel()
	dir := treeDir(t, map[string]string{"tmpl.yml": askedTemplate})

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, askedArgs(dir, "--output", "tui", "--non-interactive"), true, rec.run)

	if rec.opts.Recheck != nil {
		t.Error("why: ADR-0294 D5: --non-interactive has no form, so no Recheck")
	}
	res := formCheckResult(t, rec.got, "inc.inputs")
	if res.Status != "fail" {
		t.Errorf("why: ADR-0297 D1: NeedsInput only when a prompt is possible\ninc.inputs = %s", res.Status)
	}
	if diff := cmp.Diff(inputFixes(), res.Fixes); diff != "" {
		t.Errorf("why: ADR-0297 D1: Fixes are filled when the run cannot ask\nfixes (-want +got):\n%s", diff)
	}
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
}

func TestCheckPlainFailsTheTemplateInputsWithFixes(t *testing.T) {
	t.Parallel()
	dir := treeDir(t, map[string]string{"tmpl.yml": askedTemplate})

	got := runCLI(t, askedArgs(dir, "--output", "json"))

	var found []events.CheckResult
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
		var one events.CheckResult
		if err := json.Unmarshal(env.Data, &one); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if one.ID == "inc.inputs" {
			found = append(found, one)
		}
	}
	if len(found) != 1 {
		t.Fatalf("inc.inputs appears %d times in the stream, want 1", len(found))
	}
	if found[0].Status != "fail" {
		t.Errorf("why: ADR-0297 D1: plain and json keep the finding as fail\nstatus = %s", found[0].Status)
	}
	if diff := cmp.Diff(inputFixes(), found[0].Fixes); diff != "" {
		t.Errorf("why: ADR-0297 D1: Fixes are filled in both modes\nfixes (-want +got):\n%s", diff)
	}
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
}

func TestCheckTUIAsksNoInputOfAConsumerOfATemplate(t *testing.T) {
	t.Parallel()
	dir := treeDir(t, map[string]string{"tmpl.yml": askedTemplate, "ci.yml": "include:\n  - local: tmpl.yml\n"})

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, checkArgs(dir, "-f", "ci.yml", "--fail-on", "warn", "--output", "tui"), true, rec.run)

	res := formCheckResult(t, rec.got, "inc.inputs")
	if res.Status != "fail" || len(res.Fixes) != 0 {
		t.Errorf("why: ADR-0297 D1: the value of a consumer belongs to its committed YAML\ninc.inputs = %s with fixes %+v, want fail with none", res.Status, res.Fixes)
	}
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
}
