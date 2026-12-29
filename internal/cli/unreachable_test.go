package cli_test

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const unrID = "cfg.unreachable"

const unrWorkflow = `workflow:
  rules:
    - if: $CI_PIPELINE_SOURCE == "push"
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
    - if: $CI_PIPELINE_SOURCE == "schedule"

`

type unrEvent struct {
	Event string
	Data  struct {
		Profile  *string `json:"profile"`
		ID       string  `json:"id"`
		Status   string  `json:"status"`
		Reason   string  `json:"reason"`
		Severity string  `json:"severity"`
		Detail   string  `json:"detail"`
	}
}

func unrParse(t *testing.T, stream string) []unrEvent {
	t.Helper()

	if stream == "" {
		t.Fatal("the stream is empty")
	}
	var out []unrEvent
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not a JSON object: %v\n%s", i+1, err, line)
		}
		ev := unrEvent{Event: env.Event}
		if err := json.Unmarshal(env.Data, &ev.Data); err != nil {
			t.Fatalf("line %d: data: %v\n%s", i+1, err, line)
		}
		out = append(out, ev)
	}

	return out
}

func unrRun(t *testing.T, files map[string]string, args ...string) (cliRun, []unrEvent) {
	t.Helper()

	files = maps.Clone(files)
	if ci := files[".gitlab-ci.yml"]; !strings.Contains(ci, "workflow:") {
		files[".gitlab-ci.yml"] = unrWorkflow + ci
	}
	dir := testfs.TempDir(t)
	writeTree(t, dir, files)
	got := runCLI(t, append(args, "-C", dir, "--no-git", "--output", "json"))

	return got, unrParse(t, got.stdout)
}

func unrResults(evs []unrEvent) []unrEvent {
	var out []unrEvent
	for _, ev := range evs {
		if ev.Event == "check_result" && ev.Data.ID == unrID {
			out = append(out, ev)
		}
	}

	return out
}

func unrOne(t *testing.T, why string, evs []unrEvent) unrEvent {
	t.Helper()

	rs := unrResults(evs)
	if len(rs) != 1 {
		t.Fatalf("why: %s\n%s is reported %d times, want once", why, unrID, len(rs))
	}

	return rs[0]
}

var unrDetail = regexp.MustCompile(`^(\d+) jobs? unreachable under every profile: (.+)$`)

func unrNames(t *testing.T, why, detail string) []string {
	t.Helper()

	m := unrDetail.FindStringSubmatch(detail)
	if m == nil {
		t.Fatalf("why: %s\ndetail = %q, want \"N jobs unreachable under every profile: a, b\"", why, detail)
	}
	names := strings.Split(m[2], ", ")
	if n, _ := strconv.Atoi(m[1]); n != len(names) {
		t.Errorf("why: %s\ndetail %q counts %s jobs and lists %d", why, detail, m[1], len(names))
	}
	slices.Sort(names)

	return names
}

const unrProfilesPush = `profiles:
  push:
    source: push
    ref: main
`

const unrProfilesPushMR = `profiles:
  push:
    source: push
    ref: main
  mr:
    source: merge_request_event
    ref: feature/x
`

const unrProfileSchedule = `  nightly:
    source: schedule
    ref: main
`

func TestUnreachableOnMatrix(t *testing.T) {
	t.Parallel()

	scheduleOnly := `build:
  script: [make]

nightly_job:
  script: [make soak]
  rules:
    - if: $CI_PIPELINE_SOURCE == "schedule"
`
	matrixCut := `test:
  script: [make test]
  parallel:
    matrix:
      - OS: [linux, windows]
  rules:
    - if: $OS == "windows"
      when: never
    - when: on_success
`
	workflowPushOnly := `workflow:
  rules:
    - if: $CI_PIPELINE_SOURCE == "push"

build:
  script: [make]

sched_job:
  script: [make soak]
  rules:
    - if: $CI_PIPELINE_SOURCE == "schedule"
`
	onlyPre := `build:
  script: [make]
  rules:
    - if: $CI_PIPELINE_SOURCE == "push"

prepare:
  stage: .pre
  script: [make prepare]
  rules:
    - if: $CI_PIPELINE_SOURCE == "schedule"
`
	onlyPreAndSoak := onlyPre + `
soak:
  script: [make soak]
  rules:
    - if: $CI_PIPELINE_SOURCE == "schedule"
`
	prePushNightly := unrProfilesPush + unrProfileSchedule
	hidden := `build:
  script: [make]

.template:
  script: [make]
  rules:
    - if: $CI_PIPELINE_SOURCE == "schedule"

visible:
  script: [make]
  rules:
    - if: $CI_PIPELINE_SOURCE == "schedule"
`
	allReachable := `build:
  script: [make]

lint:
  script: [make lint]
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
`

	tests := []struct {
		name string
		why  string
		ci   string
		cfg  string
		args []string
		want []string
	}{
		{
			name: "schedule job under push and merge request",
			why:  "D1: a job whose rules need schedule is included by neither profile of the set",
			ci:   scheduleOnly,
			cfg:  unrProfilesPushMR,
			args: []string{"push", "mr"},
			want: []string{"nightly_job"},
		},
		{
			name: "matrix instance cut by a matrix variable",
			why:  "D1: the unit is the instance after phase 10, only the combination the rules cut is unreachable",
			ci:   matrixCut,
			cfg:  unrProfilesPushMR,
			args: []string{"push", "mr"},
			want: []string{"test: [windows]"},
		},
		{
			name: "profile without a pipeline does not reach",
			why:  "D1: sched_job is included under nightly, but workflow:rules create no pipeline there",
			ci:   workflowPushOnly,
			cfg:  "profiles:\n  push:\n    source: push\n    ref: main\n" + unrProfileSchedule,
			args: []string{"push", "nightly"},
			want: []string{"sched_job"},
		},
		{
			name: "only .pre survives where the job is included",
			why:  "D1: nightly keeps nothing but prepare in .pre, so no pipeline is created there and prepare is unreachable",
			ci:   onlyPre,
			cfg:  prePushNightly,
			args: []string{"push", "nightly"},
			want: []string{"prepare"},
		},
		{
			name: "hidden jobs are not reported",
			why:  "D1: .template is not an instance; visible with the same rules is",
			ci:   hidden,
			cfg:  unrProfilesPushMR,
			args: []string{"push", "mr"},
			want: []string{"visible"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": tc.ci, ".glci/config.yml": tc.cfg}
			got, evs := unrRun(t, files, append([]string{"matrix"}, tc.args...)...)
			r := unrOne(t, tc.why, evs)
			if r.Data.Status != "fail" || r.Data.Severity != "warn" {
				t.Errorf("why: %s\nstatus = %q, severity = %q, want fail and warn\nstderr:\n%s", tc.why, r.Data.Status, r.Data.Severity, got.stderr)
			}
			if diff := cmp.Diff(tc.want, unrNames(t, tc.why, r.Data.Detail)); diff != "" {
				t.Errorf("why: %s\nunreachable jobs (-want +got):\n%s", tc.why, diff)
			}
			if strings.Contains(r.Data.Detail, ".template") {
				t.Errorf("why: %s\ndetail %q names a hidden job", tc.why, r.Data.Detail)
			}
		})
	}

	controls := []struct {
		name string
		why  string
		ci   string
		cfg  string
		args []string
	}{
		{
			name: "schedule job gains a schedule profile",
			why:  "control of case 1: adding the schedule profile makes nightly_job reachable",
			ci:   scheduleOnly,
			cfg:  unrProfilesPushMR + unrProfileSchedule,
			args: []string{"push", "mr", "nightly"},
		},
		{
			name: "a second job keeps the pipeline alive",
			why:  "control of case 4: soak survives beside prepare in nightly, the pipeline is created and prepare reaches",
			ci:   onlyPreAndSoak,
			cfg:  prePushNightly,
			args: []string{"push", "nightly"},
		},
		{
			name: "every job reachable",
			why:  "D1: each instance is included under some profile that creates a pipeline",
			ci:   allReachable,
			cfg:  unrProfilesPushMR,
			args: []string{"push", "mr"},
		},
	}
	for _, tc := range controls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": tc.ci, ".glci/config.yml": tc.cfg}
			got, evs := unrRun(t, files, append([]string{"matrix"}, tc.args...)...)
			r := unrOne(t, tc.why, evs)
			if r.Data.Status != "pass" {
				t.Errorf("why: %s\nstatus = %q (%s), want pass\nstderr:\n%s", tc.why, r.Data.Status, r.Data.Detail, got.stderr)
			}
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0\nstderr:\n%s", tc.why, got.code, got.stderr)
			}
		})
	}
}

func TestUnreachableSkips(t *testing.T) {
	t.Parallel()

	ci := `include:
  - local: $WHICH.yml
build:
  script: [make]
nightly_job:
  script: [make soak]
  rules:
    - if: $CI_PIPELINE_SOURCE == "schedule"
`
	good := "profiles:\n  push:\n    source: push\n    ref: main\n    variables:\n      WHICH: a\n  mr:\n    source: merge_request_event\n    ref: feature/x\n    variables:\n      WHICH: a\n"
	brokenCfg := good + "  broken:\n    source: push\n    ref: main\n    variables:\n      WHICH: missing\n"
	files := map[string]string{".gitlab-ci.yml": ci, "a.yml": "x_job:\n  script: [make]\n", ".glci/config.yml": brokenCfg}
	plain := map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\nnightly_job:\n  script: [make]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n",
		".glci/config.yml": unrProfilesPushMR,
	}

	tests := []struct {
		name   string
		why    string
		files  map[string]string
		args   []string
		status string
		reason string
	}{
		{
			name:   "one profile in the matrix",
			why:    "D2: a set of one has no profiles to be unreachable under",
			files:  plain,
			args:   []string{"matrix", "push"},
			status: "skip",
			reason: "not_applicable",
		},
		{
			name:   "a profile that fails to resolve",
			why:    "D2: with a profile unresolved the set is unknown, nothing is claimed unreachable",
			files:  files,
			args:   []string{"matrix", "push", "mr", "broken"},
			status: "skip",
			reason: "depends_failed",
		},
		{
			name: "no profile creates a pipeline",
			why:  "D2: only a .pre job survives everywhere, so nothing is reached and nothing is dead code",
			files: map[string]string{
				".gitlab-ci.yml":   "prepare:\n  stage: .pre\n  script: [make]\n",
				".glci/config.yml": unrProfilesPushMR,
			},
			args:   []string{"matrix", "push", "mr"},
			status: "skip",
			reason: "not_applicable",
		},
		{
			name:   "skipped by the user",
			why:    "D2: --skip-checks wins; the control row without it reports a warn",
			files:  plain,
			args:   []string{"matrix", "push", "mr", "--skip-checks", unrID},
			status: "skip",
			reason: "user_skipped",
		},
		{
			name:   "check command",
			why:    "D2: the set exists only for glci matrix",
			files:  plain,
			args:   []string{"check", "--source", "push", "--ref", "main"},
			status: "skip",
			reason: "not_applicable",
		},
		{
			name:   "tree command",
			why:    "D2: the set exists only for glci matrix",
			files:  plain,
			args:   []string{"tree", "--source", "push", "--ref", "main"},
			status: "skip",
			reason: "not_applicable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, evs := unrRun(t, tc.files, tc.args...)
			r := unrOne(t, tc.why, evs)
			if r.Data.Status != tc.status || r.Data.Reason != tc.reason {
				t.Errorf("why: %s\nstatus = %q reason = %q, want %q %q (detail %q)\nstderr:\n%s",
					tc.why, r.Data.Status, r.Data.Reason, tc.status, tc.reason, r.Data.Detail, got.stderr)
			}
		})
	}

	_, evs := unrRun(t, plain, "matrix", "push", "mr")
	if r := unrOne(t, "control of the user_skipped row", evs); r.Data.Status != "fail" {
		t.Errorf("control run: status = %q, want fail; the skip row proves nothing without it", r.Data.Status)
	}
}

func TestUnreachableExitCodes(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\nnightly_job:\n  script: [make]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n",
		".glci/config.yml": unrProfilesPushMR,
	}
	reachable := map[string]string{
		".gitlab-ci.yml":   files[".gitlab-ci.yml"],
		".glci/config.yml": unrProfilesPushMR + unrProfileSchedule,
	}

	tests := []struct {
		name  string
		why   string
		files map[string]string
		args  []string
		code  int
		warn  bool
	}{
		{
			name:  "warn under the default threshold",
			why:   "D4: a warn of the set ends with 0 unless --fail-on warn",
			files: files,
			args:  []string{"matrix", "push", "mr"},
			code:  0,
			warn:  true,
		},
		{
			name:  "warn under fail-on warn",
			why:   "D4 and ADR-0253 D5: --fail-on warn counts the warn of the set",
			files: files,
			args:  []string{"matrix", "push", "mr", "--fail-on", "warn"},
			code:  4,
			warn:  true,
		},
		{
			name:  "pass under fail-on warn",
			why:   "control: no warn, so --fail-on warn keeps 0",
			files: reachable,
			args:  []string{"matrix", "push", "mr", "nightly", "--fail-on", "warn"},
			code:  0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, evs := unrRun(t, tc.files, tc.args...)
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr:\n%s", tc.why, got.code, tc.code, got.stderr)
			}
			r := unrOne(t, tc.why, evs)
			if (r.Data.Status == "fail") != tc.warn {
				t.Errorf("why: %s\nstatus = %q, want fail: %v", tc.why, r.Data.Status, tc.warn)
			}
		})
	}
}

func TestUnreachableStreamPlacement(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\nnightly_job:\n  script: [make]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n",
		".glci/config.yml": unrProfilesPushMR,
	}
	why := "D4: the set section follows the last profile section and precedes pipeline_finished, without profile"
	_, evs := unrRun(t, files, "matrix", "push", "mr")

	n := len(evs)
	if n < 6 {
		t.Fatalf("why: %s\nthe stream holds %d events", why, n)
	}
	if evs[n-1].Event != "pipeline_finished" {
		t.Fatalf("why: %s\nlast event = %s", why, evs[n-1].Event)
	}

	var shape []string
	for _, ev := range evs[n-5 : n-1] {
		shape = append(shape, ev.Event)
		if ev.Data.Profile != nil {
			t.Errorf("why: %s\n%s carries profile %q, the set section has none", why, ev.Event, *ev.Data.Profile)
		}
	}
	if diff := cmp.Diff([]string{"checks_planned", "check_started", "check_result", "checks_finished"}, shape); diff != "" {
		t.Errorf("why: %s\nthe four events before pipeline_finished (-want +got):\n%s", why, diff)
	}
	if r := evs[n-3]; r.Data.ID != unrID {
		t.Errorf("why: %s\nthe set section holds %q, want %s", why, r.Data.ID, unrID)
	}

	lastProfile := -1
	for i, ev := range evs[:n-5] {
		if ev.Data.Profile != nil && *ev.Data.Profile != "" {
			lastProfile = i
		}
		if ev.Data.ID == unrID {
			t.Errorf("why: %s\nevent %d (%s) is %s inside a profile section", why, i, ev.Event, unrID)
		}
	}
	if lastProfile != n-6 {
		t.Errorf("why: %s\nthe last profile event is at %d, want %d, right before the set section", why, lastProfile, n-6)
	}
	if got := len(unrResults(evs)); got != 1 {
		t.Errorf("why: %s\n%s reported %d times, want once", why, unrID, got)
	}
}
