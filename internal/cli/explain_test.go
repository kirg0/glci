package cli_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const explainConfig = "" +
	"default:\n" +
	"  image: \"alpine:3.20\"\n" +
	"variables:\n" +
	"  ALPHA: \"1\"\n" +
	".base:\n" +
	"  script:\n" +
	"    - echo base\n" +
	"build:\n" +
	"  extends: .base\n"

const explainedConfig = "build:\n  script:\n    - echo build\n"

const emptyTrace = "nothing to explain: every value stands where it was written\n"

func TestLintKeepsTheTraceOffTheStream(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, explainConfig)

	got := runCLI(t, []string{"lint", "-f", path, "--explain", "--output", "json"})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	for i, line := range nonEmptyLines(got.stdout) {
		var into map[string]any
		if err := json.Unmarshal([]byte(line), &into); err != nil {
			t.Fatalf("stdout line %d does not parse as JSON: %v\nline: %s\nthe trace belongs on stderr; a line of it here makes the NDJSON unreadable", i+1, err, line)
		}
	}
	if strings.Contains(got.stdout, arrow) {
		t.Errorf("stdout holds a row of the trace:\n%s", got.stdout)
	}
	if !strings.Contains(got.stderr, arrow) {
		t.Errorf("stderr holds no trace, and --explain was asked for:\n%s", got.stderr)
	}
}

func TestLintPrintsTheSameTraceWhateverTheOutputForm(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, explainConfig)

	plain := runCLI(t, []string{"lint", "-f", path, "--explain"})
	asJSON := runCLI(t, []string{"lint", "-f", path, "--explain", "--output", "json"})
	without := runCLI(t, []string{"lint", "-f", path})

	if plain.code != 0 || asJSON.code != 0 || without.code != 0 {
		t.Fatalf("exit codes = %d, %d, %d, want 0 each", plain.code, asJSON.code, without.code)
	}
	if plain.stderr != asJSON.stderr {
		t.Errorf("the trace differs by output form:\n--- plain ---\n%s\n--- json ---\n%s", plain.stderr, asJSON.stderr)
	}
	if plain.stdout != without.stdout {
		t.Errorf("--explain changed stdout:\n--- with ---\n%s\n--- without ---\n%s", plain.stdout, without.stdout)
	}
	if without.stderr != "" {
		t.Errorf("a run without --explain wrote %q to stderr, want nothing", without.stderr)
	}
}

func TestDumpLeavesTheDocumentAloneUnderExplain(t *testing.T) {
	t.Parallel()

	for _, form := range []string{"merged", "typed"} {
		t.Run(form, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, explainConfig)

			with := runCLI(t, []string{"dump", "-f", path, "--form", form, "--explain"})
			without := runCLI(t, []string{"dump", "-f", path, "--form", form})

			if with.code != 0 || without.code != 0 {
				t.Fatalf("exit codes = %d (with), %d (without), want 0 (stderr: %q)", with.code, without.code, with.stderr)
			}
			if with.stdout != without.stdout {
				t.Errorf("--explain changed the document on stdout:\n--- with ---\n%s\n--- without ---\n%s", with.stdout, without.stdout)
			}
			if strings.Contains(with.stdout, arrow) {
				t.Errorf("stdout holds a row of the trace:\n%s", with.stdout)
			}
			if !strings.Contains(with.stderr, arrow) {
				t.Errorf("stderr holds no trace, and --explain was asked for:\n%s", with.stderr)
			}
			if !strings.Contains(without.stderr, "glci: success") {
				t.Errorf("stderr of the run without the flag = %q, want the summary of the event stream", without.stderr)
			}
		})
	}
}

func TestDumpKeepsTheTraceOffStdoutUnderJSON(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, explainConfig)

	with := runCLI(t, []string{"dump", "-f", path, "--form", "merged", "--explain", "--output", "json"})
	without := runCLI(t, []string{"dump", "-f", path, "--form", "merged"})

	if with.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", with.code, with.stderr)
	}
	if with.stdout != without.stdout {
		t.Errorf("stdout differs from a plain run:\n--- with ---\n%s\n--- without ---\n%s", with.stdout, without.stdout)
	}
	if !strings.Contains(with.stderr, arrow) {
		t.Errorf("stderr holds no trace:\n%s", with.stderr)
	}
	if !strings.Contains(with.stderr, `"event":"pipeline_finished"`) {
		t.Errorf("stderr holds no event stream:\n%s", with.stderr)
	}
}

func TestExplainSaysSoWhenThereIsNothingToExplain(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, explainedConfig)

	got := runCLI(t, []string{"lint", "-f", path, "--explain"})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if got.stderr != emptyTrace {
		t.Errorf("stderr = %q, want %q", got.stderr, emptyTrace)
	}
}

const showExplainPipeline = "" +
	"variables:\n" +
	"  GREETING: hello\n" +
	"default:\n" +
	"  image: alpine:3.20\n" +
	".tpl:\n" +
	"  script:\n" +
	"    - echo tpl\n" +
	"build:\n" +
	"  extends: .tpl\n" +
	"test:\n" +
	"  script:\n" +
	"    - echo test\n"

const showExplainFullTrace = "" +
	"build\n" +
	"  script[0]           echo tpl     ← extends  CI:7\n" +
	"  image               alpine:3.20  ← default  CI:4\n" +
	"  variables.GREETING  hello        ← global   CI:2\n" +
	"test\n" +
	"  image               alpine:3.20  ← default  CI:4\n" +
	"  variables.GREETING  hello        ← global   CI:2\n"

const showExplainMatrix = "" +
	"default:\n" +
	"  image: alpine:3.20\n" +
	"build:\n" +
	"  script:\n" +
	"    - make\n" +
	"  parallel:\n" +
	"    matrix:\n" +
	"      - OS: [linux, mac]\n" +
	"test:\n" +
	"  script:\n" +
	"    - echo test\n"

const showExplainNoPipeline = "" +
	"workflow:\n" +
	"  rules:\n" +
	"    - when: never\n" +
	"default:\n" +
	"  image: alpine:3.20\n" +
	"build:\n" +
	"  script:\n" +
	"    - make\n" +
	"test:\n" +
	"  script:\n" +
	"    - echo test\n"

const showExplainSelfContained = "" +
	"default:\n" +
	"  image: alpine:3.20\n" +
	"other:\n" +
	"  script:\n" +
	"    - echo other\n" +
	"lone:\n" +
	"  image: busybox:1.36\n" +
	"  script:\n" +
	"    - echo lone\n"

func explainRun(t *testing.T, src string, args ...string) cliRun {
	t.Helper()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, src)
	got := runCLI(t, append(args, "-f", path))
	got.stderr = strings.ReplaceAll(got.stderr, path, "CI")

	return got
}

const workflowExplainPipeline = "" +
	"workflow:\n" +
	"  rules:\n" +
	"    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n" +
	"      when: never\n" +
	"    - variables:\n" +
	"        STAGE: prod\n" +
	"        EXTRA: e\n" +
	"variables:\n" +
	"  STAGE: dev\n" +
	"  PLAIN: p\n" +
	"build:\n" +
	"  script:\n" +
	"    - make\n" +
	"own:\n" +
	"  variables:\n" +
	"    STAGE: mine\n" +
	"  script:\n" +
	"    - make\n"

const workflowBuildTrace = "" +
	"build\n" +
	"  variables.STAGE  prod  ← workflow:rules:variables  CI:6\n" +
	"  variables.PLAIN  p     ← global                    CI:10\n" +
	"  variables.EXTRA  e     ← workflow:rules:variables  CI:7\n"

const workflowOwnTrace = "" +
	"own\n" +
	"  variables.PLAIN  p  ← global                    CI:10\n" +
	"  variables.EXTRA  e  ← workflow:rules:variables  CI:7\n"

const workflowRootTrace = "" +
	"variables\n" +
	"  STAGE  prod  ← workflow:rules:variables  CI:6\n" +
	"  EXTRA  e     ← workflow:rules:variables  CI:7\n"

const workflowUntouchedTrace = "" +
	"build\n" +
	"  variables.STAGE  dev  ← global  CI:9\n" +
	"  variables.PLAIN  p    ← global  CI:10\n" +
	"own\n" +
	"  variables.PLAIN  p  ← global  CI:10\n"

func TestExplainShowsTheVariablesOfTheMatchedWorkflowRule(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want string
		why  string
	}{
		{"list", []string{"list"}, workflowRootTrace + workflowBuildTrace + workflowOwnTrace, "a command past phase 9 names the rule, not the global block it covers"},
		{"vars", []string{"vars"}, workflowRootTrace + workflowBuildTrace + workflowOwnTrace, "vars runs phase 9"},
		{"show", []string{"show", "own"}, workflowOwnTrace, "show keeps to its job, whose own value stays above the rule"},
		{"lint", []string{"lint"}, workflowUntouchedTrace, "lint stops before phase 9"},
		{"no pipeline", []string{"list", "--source", "schedule"}, workflowUntouchedTrace, "a rule that creates no pipeline gives it no variables"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := explainRun(t, workflowExplainPipeline, append(tt.args, "--explain", "--no-git")...)
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
			}
			if !strings.HasSuffix(got.stderr, tt.want) || strings.Count(got.stderr, arrow) != strings.Count(tt.want, arrow) {
				t.Errorf("stderr:\n%s\nwant the trace:\n%s\nthe row is for: %s", got.stderr, tt.want, tt.why)
			}
		})
	}
}

const setExplainConfig = "" +
	"profiles:\n" +
	"  default: {source: push, ref: main}\n" +
	"  again: {source: push, ref: main}\n" +
	"  dev: {source: push, ref: dev}\n"

func setExplainPipeline(rules string) string {
	return "" +
		"workflow:\n" +
		"  rules:\n" +
		rules +
		"build:\n" +
		"  image: alpine\n" +
		"  script: [make]\n" +
		"default:\n" +
		"  tags: [x]\n"
}

func TestSetCommandsPrintEachTraceOnce(t *testing.T) {
	t.Parallel()

	perBranch := setExplainPipeline("" +
		"    - if: $CI_COMMIT_BRANCH == \"main\"\n" +
		"      variables: {STAGE: prod}\n" +
		"    - variables: {STAGE: dev}\n")
	trace := func(stage string, line int) string {
		row := fmt.Sprintf("← workflow:rules:variables  .gitlab-ci.yml:%d\n", line)

		return "" +
			"build\n" +
			"  tags[0]" + strings.Repeat(" ", len("variables.STAGE")-len("tags[0]")) + "  x" + strings.Repeat(" ", len(stage)-1) +
			"  ← default                   .gitlab-ci.yml:10\n" +
			"  variables.STAGE  " + stage + "  " + row +
			"variables\n" +
			"  STAGE  " + stage + "  " + row
	}
	plain := "build\n  tags[0]  x  ← default  .gitlab-ci.yml:8\n"

	tests := []struct {
		name string
		src  string
		args []string
		want string
		why  string
	}{
		{
			name: "matrix with two traces", src: perBranch, args: []string{"matrix", "default", "again", "dev"},
			want: "profile \"default\", profile \"again\":\n" + trace("prod", 4) + "\nprofile \"dev\":\n" + trace("dev", 5),
			why:  "profiles of one trace share it, and the names tell whose it is",
		},
		{
			name: "diff with two traces", src: perBranch, args: []string{"diff", "again", "dev"},
			want: "profile \"again\":\n" + trace("prod", 4) + "\nprofile \"dev\":\n" + trace("dev", 5),
			why:  "the forked side has a trace of its own",
		},
		{
			name: "baseline write with two traces", src: perBranch, args: []string{"baseline", "write", "--to", "baseline.json"},
			want: "profile \"default\", profile \"again\":\n" + trace("prod", 4) + "\nprofile \"dev\":\n" + trace("dev", 5),
			why:  "baseline runs the declared set",
		},
		{
			name: "matrix with one trace", src: setExplainPipeline("    - when: always\n"), args: []string{"matrix"},
			want: plain,
			why:  "one trace for the whole set carries no label",
		},
		{
			name: "profiles suggest", src: perBranch, args: []string{"profiles", "suggest"},
			want: "",
			why:  "suggest prints no trace",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tt.src, ".glci/config.yml": setExplainConfig})

			args := slices.Concat(tt.args, []string{"-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion})
			without := runCLI(t, args)
			got := runCLI(t, append(args, "--explain"))
			if got.code != 0 || without.code != 0 {
				t.Fatalf("exit codes = %d, %d, want 0 (stderr: %q)", got.code, without.code, got.stderr)
			}
			if diff := cmp.Diff(without.stderr+tt.want, got.stderr); diff != "" {
				t.Errorf("stderr (-want +got):\n%s\nthe row is for: %s", diff, tt.why)
			}
		})
	}
}

func TestBaselineLabelsTheTraceWithItsFixture(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{
		"ci/a.yml": "default: {image: a}\nbuild:\n  script: [make]\n",
		"ci/b.yml": "default: {image: b}\nbuild:\n  script: [make]\n",
	})

	got := runCLI(t, []string{"baseline", "write", "--to", "baseline.json", "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion,
		"--file", "ci/a.yml", "--file", "ci/b.yml", "--explain"})
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	want := "" +
		"fixture \"ci/a.yml\" profile \"default\":\n" +
		"build\n" +
		"  image  a  ← default  ci/a.yml:1\n" +
		"\n" +
		"fixture \"ci/b.yml\" profile \"default\":\n" +
		"build\n" +
		"  image  b  ← default  ci/b.yml:1\n"
	if !strings.HasSuffix(got.stderr, want) {
		t.Errorf("stderr:\n%s\nwant it to end with:\n%s", got.stderr, want)
	}
}

func TestShowOriginsNameTheMatchedWorkflowRule(t *testing.T) {
	t.Parallel()

	got := explainRun(t, workflowExplainPipeline, "show", "build", "--no-git", "--output", "json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	type origin struct {
		Path, Kind string
		Line       int
	}
	kinds := map[string]string{}
	for _, line := range nonEmptyLines(got.stdout) {
		var ev struct {
			Data struct {
				Origins []origin `json:"origins"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("stdout line does not parse: %v\n%s", err, line)
		}
		for _, o := range ev.Data.Origins {
			kinds[o.Path] = o.Kind
			if o.Line == 0 {
				t.Errorf("origin %s stands at no line of config, and the typed job holds the variable", o.Path)
			}
		}
	}
	want := map[string]string{
		"variables.STAGE": "workflow:rules:variables",
		"variables.PLAIN": "global",
		"variables.EXTRA": "workflow:rules:variables",
	}
	if diff := cmp.Diff(want, kinds); diff != "" {
		t.Errorf("origins of build (-want +got):\n%s", diff)
	}
}

func TestShowExplainNarrowsTheTraceToTheJob(t *testing.T) {
	t.Parallel()

	got := explainRun(t, showExplainPipeline, "show", "build", "--explain")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	want := "" +
		"build\n" +
		"  script[0]           echo tpl     ← extends  CI:7\n" +
		"  image               alpine:3.20  ← default  CI:4\n" +
		"  variables.GREETING  hello        ← global   CI:2\n"
	if got.stderr != want {
		t.Errorf("stderr:\n%s\nwant:\n%s\nshow <job> --explain traces that job alone: no group of test, of the hidden .tpl, of variables or of default", got.stderr, want)
	}
}

func TestShowExplainPrintsAMatrixJobOnce(t *testing.T) {
	t.Parallel()

	got := explainRun(t, showExplainMatrix, "show", "build", "--explain")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if n := strings.Count(got.stdout, "job: build: ["); n != 2 {
		t.Fatalf("stdout shows %d instances of build, want 2; the fixture no longer expands:\n%s", n, got.stdout)
	}
	want := "" +
		"build\n" +
		"  image  alpine:3.20  ← default  CI:2\n"
	if got.stderr != want {
		t.Errorf("stderr:\n%s\nwant:\n%s\ntwo instances of one job are one group of the trace", got.stderr, want)
	}
}

func TestShowExplainKeepsTheWholeTraceWithoutAJobToNarrowTo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		src      string
		job      string
		code     int
		header   string
		wantFull string
		why      string
	}{
		{
			name:     "job not in the pipeline",
			src:      showExplainPipeline,
			job:      "missing",
			code:     3,
			header:   "glci: job \"missing\" is not in the pipeline\n",
			wantFull: showExplainFullTrace,
			why:      "no job carries the name, so there is nothing to narrow to; code 3 as in testdata/show/cases.yaml job_not_in_pipeline (ADR-0227 D2)",
		},
		{
			name:   "no pipeline created",
			src:    showExplainNoPipeline,
			job:    "build",
			code:   0,
			header: "",
			wantFull: "" +
				"build\n" +
				"  image  alpine:3.20  ← default  CI:5\n" +
				"test\n" +
				"  image  alpine:3.20  ← default  CI:5\n",
			why: "workflow:rules create no pipeline, the name is not looked for (ADR-0227 D4), so the trace stays whole",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := explainRun(t, tt.src, "show", tt.job, "--explain")

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d\nstderr: %s\nthe row is for: %s", got.code, tt.code, got.stderr, tt.why)
			}
			want := tt.header + tt.wantFull
			if got.stderr != want {
				t.Errorf("stderr:\n%s\nwant:\n%s\nthe row is for: %s", got.stderr, want, tt.why)
			}
		})
	}
}

func TestShowExplainSaysSoWhenTheJobHasNothingToExplain(t *testing.T) {
	t.Parallel()

	control := explainRun(t, showExplainSelfContained, "lint", "--explain")
	got := explainRun(t, showExplainSelfContained, "show", "lone", "--explain")

	if control.code != 0 || got.code != 0 {
		t.Fatalf("exit codes = %d (lint), %d (show), want 0 each (stderr: %q, %q)", control.code, got.code, control.stderr, got.stderr)
	}
	wantControl := "" +
		"other\n" +
		"  image  alpine:3.20  ← default  CI:2\n"
	if control.stderr != wantControl {
		t.Fatalf("lint --explain stderr:\n%s\nwant:\n%s\nthe control run must show a trace the job under test lacks", control.stderr, wantControl)
	}
	if got.stderr != emptyTrace {
		t.Errorf("stderr = %q, want %q; every value of lone is written in lone, so its trace is empty though another job has one", got.stderr, emptyTrace)
	}
}

func TestShowExplainLeavesStdoutAlone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		job  string
	}{
		{name: "one job", src: showExplainPipeline, job: "build"},
		{name: "matrix", src: showExplainMatrix, job: "build"},
		{name: "missing job", src: showExplainPipeline, job: "missing"},
		{name: "no pipeline", src: showExplainNoPipeline, job: "build"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			with := explainRun(t, tt.src, "show", tt.job, "--explain")
			without := explainRun(t, tt.src, "show", tt.job)

			if with.code != without.code {
				t.Errorf("exit codes = %d (with), %d (without), want them equal", with.code, without.code)
			}
			if with.stdout != without.stdout {
				t.Errorf("--explain changed stdout:\n--- with ---\n%s\n--- without ---\n%s", with.stdout, without.stdout)
			}
			if strings.Contains(with.stdout, arrow) {
				t.Errorf("stdout holds a row of the trace:\n%s", with.stdout)
			}
		})
	}
}

func TestLintExplainStillTracesEveryJob(t *testing.T) {
	t.Parallel()

	got := explainRun(t, showExplainPipeline, "lint", "--explain")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if got.stderr != showExplainFullTrace {
		t.Errorf("stderr:\n%s\nwant:\n%s\nlint has no job to narrow to: narrowing belongs to show alone", got.stderr, showExplainFullTrace)
	}
}

const arrow = "←"

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line != "" {
			out = append(out, line)
		}
	}

	return out
}
