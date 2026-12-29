package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
)

const baselineFile = "baseline.json"

func baselineArgs(sub, dir string, extra ...string) []string {
	args := append([]string{"baseline", sub, "-C", dir, "--gitlab-version=" + pinnedVersion}, listProfile...)

	return append(args, extra...)
}

func recordBaseline(t *testing.T, dir string, extra ...string) {
	t.Helper()

	got := runCLI(t, baselineArgs("write", dir, append([]string{"--to", baselineFile}, extra...)...))
	if got.code != 0 {
		t.Fatalf("the fixture does not hold its premise: baseline write exits %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}
}

func readFileText(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	return string(data)
}

func assertNoFile(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists after the run (Lstat: %v); a refused run writes nothing", path, err)
	}
}

type diffEvent struct {
	Baseline string       `json:"baseline"`
	Fixture  *string      `json:"fixture"`
	Profile  string       `json:"profile"`
	Pair     string       `json:"pair"`
	Added    []diffItem   `json:"added"`
	Removed  []diffItem   `json:"removed"`
	Changed  []diffChange `json:"changed"`
}

type diffItem struct {
	Job   string `json:"job,omitempty"`
	Field string `json:"field"`
	Value string `json:"value,omitempty"`
}

type diffChange struct {
	Job   string `json:"job,omitempty"`
	Field string `json:"field"`
	Need  string `json:"need,omitempty"`
	From  string `json:"from"`
	To    string `json:"to"`
}

type streamSummary struct {
	diffs    []diffEvent
	messages []string
	exitCode int
	counters map[string]int64
}

func summarise(t *testing.T, stream string) streamSummary {
	t.Helper()

	out := streamSummary{diffs: []diffEvent{}, messages: []string{}, exitCode: -1}
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		switch env.Event {
		case "baseline_diff":
			dec := json.NewDecoder(bytes.NewReader(env.Data))
			dec.DisallowUnknownFields()
			var ev diffEvent
			if err := dec.Decode(&ev); err != nil {
				t.Fatalf("line %d: baseline_diff does not decode into its known fields: %v\n%s", i+1, err, line)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(env.Data, &keys); err == nil && string(keys["fixture"]) == "null" {
				t.Errorf("line %d: baseline_diff carries fixture null; outside --fixtures the key is absent (SPEC §16.1)\n%s", i+1, line)
			}
			out.diffs = append(out.diffs, ev)
		case "error":
			var ev struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("line %d: %v", i+1, err)
			}
			out.messages = append(out.messages, ev.Message)
		case "pipeline_finished":
			var ev struct {
				ExitCode int              `json:"exit_code"`
				Counters map[string]int64 `json:"counters"`
			}
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("line %d: %v", i+1, err)
			}
			out.exitCode, out.counters = ev.ExitCode, ev.Counters
		}
	}

	return out
}

func fixturePath(p string) *string { return &p }

const pushProfile = "src=push,ref=main"

func bothPair(added, removed []diffItem, changed []diffChange) diffEvent {
	ev := diffEvent{Baseline: baselineFile, Profile: pushProfile, Pair: "both", Added: added, Removed: removed, Changed: changed}
	if ev.Added == nil {
		ev.Added = []diffItem{}
	}
	if ev.Removed == nil {
		ev.Removed = []diffItem{}
	}
	if ev.Changed == nil {
		ev.Changed = []diffChange{}
	}

	return ev
}

func diffLines(stdout string) []string {
	out := []string{}
	for line := range strings.SplitSeq(stdout, "\n") {
		if strings.HasPrefix(line, "  + ") || strings.HasPrefix(line, "  - ") || strings.HasPrefix(line, "  ~ ") {
			out = append(out, line)
		}
	}

	return out
}

func baselineHeads(stdout string) []string {
	out := []string{}
	for line := range strings.SplitSeq(stdout, "\n") {
		if strings.HasPrefix(line, "Baseline ") {
			out = append(out, line)
		}
	}

	return out
}

const matrixAxesConfig = "unit:\n  script: [make]\n  parallel:\n    matrix:\n      - OS: [linux, mac]\n        ARCH: [amd64, arm64]\n"

const needsConfig = "stages: [build, deploy]\n" +
	"build:\n  stage: build\n  script: [make]\n" +
	"deploy:\n  stage: deploy\n  script: [make deploy]\n  needs:\n    - job: build\n      optional: true\n"

func TestBaselineCheckAfterWriteIsClean(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		files map[string]string
		extra []string
	}{
		{name: "two stages", why: "SPEC §4.5: a baseline written from a run matches the same run", files: map[string]string{".gitlab-ci.yml": okConfig}},
		{name: "needs and a matrix", why: "SPEC §4.5: needs objects and matrix instances read back as written", files: map[string]string{".gitlab-ci.yml": needsConfig, "fx/matrix.yml": matrixAxesConfig}, extra: []string{"--fixtures", "fx/*.yml"}},
		{name: "a pipeline that is not created", why: "SPEC §4.5: stages [] and jobs [] are a composition like any other", files: map[string]string{".gitlab-ci.yml": notCreatedConfig}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tc.files)
			recordBaseline(t, dir, tc.extra...)
			first := readFileText(t, filepath.Join(dir, baselineFile))
			recordBaseline(t, dir, tc.extra...)
			if diff := cmp.Diff(first, readFileText(t, filepath.Join(dir, baselineFile))); diff != "" {
				t.Errorf("why: %s\ntwo writes of the same run differ (-first +second):\n%s", tc.why, diff)
			}

			got := runCLI(t, baselineArgs("check", dir, append(slices.Clone(tc.extra), "--from", baselineFile, "--output", "json")...))
			if got.code != 0 {
				t.Errorf("why: %s\nbaseline check: exit code = %d, want 0\nstderr: %s", tc.why, got.code, got.stderr)
			}
			if s := summarise(t, got.stdout); len(s.diffs) != 0 || s.exitCode != 0 {
				t.Errorf("why: %s\nbaseline check: baseline_diff %v, exit_code %d; want none and 0", tc.why, s.diffs, s.exitCode)
			}

			if tc.files[".gitlab-ci.yml"] == notCreatedConfig {
				return
			}
			checked := runCLI(t, checkArgs(dir, append(slices.Clone(tc.extra), "--check-baseline", baselineFile, "--output", "json")...))
			if checked.code != 0 {
				t.Errorf("why: %s\ncheck --check-baseline: exit code = %d, want 0\nstderr: %s", tc.why, checked.code, checked.stderr)
			}
			if s := summarise(t, checked.stdout); len(s.diffs) != 0 {
				t.Errorf("why: %s\ncheck --check-baseline: baseline_diff %v, want none", tc.why, s.diffs)
			}
		})
	}
}

func TestBaselineDriftEndsWithCode6(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		recorded string
		changed  string
		event    diffEvent
		lines    []string
	}{
		{
			name:     "a job renamed",
			why:      "ADR-0015: a renamed job is valid, and the regression the baseline exists for",
			recorded: okConfig,
			changed:  strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1),
			event:    bothPair([]diffItem{{Job: "compile", Field: "job"}}, []diffItem{{Job: "build", Field: "job"}}, nil),
			lines:    []string{`  + job "compile"`, `  - job "build"`},
		},
		{
			name:     "optional of a need dropped",
			why:      `SPEC §4.5: ~ needs "a" of "b": optional true -> false`,
			recorded: needsConfig,
			changed:  strings.Replace(needsConfig, "      optional: true\n", "", 1),
			event:    bothPair(nil, nil, []diffChange{{Job: "deploy", Field: "needs.optional", Need: "build", From: "true", To: "false"}}),
			lines:    []string{`  ~ needs "build" of "deploy": optional true -> false`},
		},
		{
			name:     "artifacts of a need turned off",
			why:      "SPEC §4.5: a need is an object with artifacts, so the flag alone is a change",
			recorded: needsConfig,
			changed:  needsConfig + "      artifacts: false\n",
			event:    bothPair(nil, nil, []diffChange{{Job: "deploy", Field: "needs.artifacts", Need: "build", From: "true", To: "false"}}),
			lines:    []string{`  ~ needs "build" of "deploy": artifacts true -> false`},
		},
		{
			name:     "a need removed",
			why:      "ADR-0015: a lost needs edge is valid and still a regression",
			recorded: needsConfig,
			changed:  strings.Replace(needsConfig, "  needs:\n    - job: build\n      optional: true\n", "", 1),
			event: bothPair(nil, []diffItem{{Job: "deploy", Field: "needs", Value: "build"}},
				[]diffChange{{Job: "deploy", Field: "scheduling_type", From: "dag", To: "stage"}}),
			lines: []string{`  - needs "build" of "deploy"`, `  ~ job "deploy": scheduling_type dag -> stage`},
		},
		{
			name:     "when changed",
			why:      "SPEC §4.5: when is part of the contract",
			recorded: strings.Replace(okConfig, "test:\n  stage: test\n", "test:\n  stage: test\n  when: manual\n  allow_failure: false\n", 1),
			changed:  okConfig,
			event:    bothPair(nil, nil, []diffChange{{Job: "test", Field: "when", From: "manual", To: "on_success"}}),
			lines:    []string{`  ~ job "test": when manual -> on_success`},
		},
		{
			name:     "an empty needs against no needs",
			why:      "scheduling_type tells stage order from needs, the list of needs stays empty",
			recorded: okConfig,
			changed:  strings.Replace(okConfig, "test:\n  stage: test\n", "test:\n  stage: test\n  needs: []\n", 1),
			event:    bothPair(nil, nil, []diffChange{{Job: "test", Field: "scheduling_type", From: "stage", To: "dag"}}),
			lines:    []string{`  ~ job "test": scheduling_type stage -> dag`},
		},
		{
			name:     "matrix axes permuted",
			why:      "SPEC §4.5: matrix instances are recorded in the order of the expansion, which follows the order of the axes",
			recorded: matrixAxesConfig,
			changed:  "unit:\n  script: [make]\n  parallel:\n    matrix:\n      - ARCH: [amd64, arm64]\n        OS: [linux, mac]\n",
			event: bothPair(nil, nil, []diffChange{{Job: "unit", Field: "parallel",
				From: "matrix [linux, amd64]; [linux, arm64]; [mac, amd64]; [mac, arm64]",
				To:   "matrix [amd64, linux]; [amd64, mac]; [arm64, linux]; [arm64, mac]"}}),
			lines: []string{`  ~ job "unit": parallel matrix [linux, amd64]; [linux, arm64]; [mac, amd64]; [mac, arm64] -> matrix [amd64, linux]; [amd64, mac]; [arm64, linux]; [arm64, mac]`},
		},
		{
			name:     "a job moved to a new stage",
			why:      "SPEC §4.5: stages holds only the stages with jobs, so the list follows the move",
			recorded: okConfig,
			changed:  strings.NewReplacer("  - test\n", "  - verify\n", "  stage: test\n", "  stage: verify\n").Replace(okConfig),
			event: bothPair([]diffItem{{Field: "stages", Value: "verify"}}, []diffItem{{Field: "stages", Value: "test"}},
				[]diffChange{{Job: "test", Field: "stage", From: "test", To: "verify"}}),
			lines: []string{`  + stage "verify"`, `  - stage "test"`, `  ~ job "test": stage test -> verify`},
		},
		{
			name:     "stages reordered",
			why:      "SPEC §4.5: stages go in pipeline order",
			recorded: "stages: [lint, unit]\nlint-job:\n  stage: lint\n  script: [make]\nunit-job:\n  stage: unit\n  script: [make]\n",
			changed:  "stages: [unit, lint]\nlint-job:\n  stage: lint\n  script: [make]\nunit-job:\n  stage: unit\n  script: [make]\n",
			event:    bothPair(nil, nil, []diffChange{{Field: "stages", From: "lint, unit", To: "unit, lint"}}),
			lines:    []string{`  ~ stages: lint, unit -> unit, lint`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "baseline check", 6)
			checkAllowed(t, "check", 6)
			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.recorded})
			recordBaseline(t, dir)
			writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), tc.changed)

			runs := map[string][]string{
				"baseline check":         baselineArgs("check", dir, "--from", baselineFile),
				"check --check-baseline": checkArgs(dir, "--check-baseline", baselineFile),
			}
			for name, args := range runs {
				got := runCLI(t, append(slices.Clone(args), "--output", "json"))
				if got.code != 6 {
					t.Errorf("why: %s\n%s: exit code = %d, want 6\nstderr: %s", tc.why, name, got.code, got.stderr)
				}
				s := summarise(t, got.stdout)
				if diff := cmp.Diff([]diffEvent{tc.event}, s.diffs); diff != "" {
					t.Errorf("why: %s\n%s: baseline_diff (-want +got):\n%s", tc.why, name, diff)
				}
				if s.exitCode != 6 {
					t.Errorf("why: %s\n%s: pipeline_finished exit_code = %d, want 6", tc.why, name, s.exitCode)
				}
			}

			first := runCLI(t, baselineArgs("check", dir, "--from", baselineFile))
			if first.code != 6 {
				t.Errorf("why: %s\nplain: exit code = %d, want 6\nstderr: %s", tc.why, first.code, first.stderr)
			}
			if diff := cmp.Diff([]string{"Baseline baseline.json: (no fixture) (profile src=push,ref=main) differs"}, baselineHeads(first.stdout)); diff != "" {
				t.Errorf("why: %s\nplain: heads of the pairs (-want +got):\n%s\n%s", tc.why, diff, first.stdout)
			}
			if diff := cmp.Diff(tc.lines, diffLines(first.stdout)); diff != "" {
				t.Errorf("why: %s\nplain: lines of the difference (-want +got):\n%s\n%s", tc.why, diff, first.stdout)
			}
			if !strings.HasSuffix(first.stdout, "\nglci: failed, baseline_diffs 1, entries 1\n") {
				t.Errorf("why: %s\nplain: stdout does not end with the verdict line, want %q:\n%s", tc.why, "glci: failed, baseline_diffs 1, entries 1", first.stdout)
			}
			second := runCLI(t, baselineArgs("check", dir, "--from", baselineFile))
			if diff := cmp.Diff(first.stdout, second.stdout); diff != "" {
				t.Errorf("why: %s\nplain: two runs differ (-first +second):\n%s", tc.why, diff)
			}
		})
	}
}

func TestBaselineDriftYieldsToHigherCodes(t *testing.T) {
	t.Parallel()

	t.Run("4 over 6", func(t *testing.T) {
		t.Parallel()

		checkAllowed(t, "check", 4)
		dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
		recordBaseline(t, dir)
		writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), notCreatedConfig)
		removed := bothPair(nil, []diffItem{{Field: "stages", Value: "build"}, {Field: "stages", Value: "test"}, {Job: "build", Field: "job"}, {Job: "test", Field: "job"}}, nil)

		control := runCLI(t, baselineArgs("check", dir, "--from", baselineFile, "--output", "json"))
		if control.code != 6 {
			t.Fatalf("control: baseline check runs no checks and exits %d, want 6; the drift the row stands on is not there\nstderr: %s", control.code, control.stderr)
		}
		if diff := cmp.Diff([]diffEvent{removed}, summarise(t, control.stdout).diffs); diff != "" {
			t.Errorf("control: baseline_diff (-want +got):\n%s", diff)
		}

		got := runCLI(t, checkArgs(dir, "--check-baseline", baselineFile, "--output", "json"))
		if status, _ := checkResultOf(t, got.stdout, "pipe.empty"); status != "fail" {
			t.Fatalf("the fixture does not hold its premise: pipe.empty = %s, want fail", status)
		}
		if got.code != 4 {
			t.Errorf("SPEC §4.3: 4 comes before 6; exit code = %d, want 4\nstderr: %s", got.code, got.stderr)
		}
		if diff := cmp.Diff([]diffEvent{removed}, summarise(t, got.stdout).diffs); diff != "" {
			t.Errorf("the drift is still reported under the higher code; baseline_diff (-want +got):\n%s", diff)
		}
	})

	t.Run("2 over 6", func(t *testing.T) {
		t.Parallel()

		checkAllowed(t, "check", 2)
		checkAllowed(t, "baseline check", 2)
		dir := treeDir(t, map[string]string{"fx/a.yml": okConfig, "fx/b.yml": okConfig})
		recordBaseline(t, dir, "--fixtures", "fx/*.yml")
		writeFile(t, filepath.Join(dir, "fx", "a.yml"), strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1))
		writeFile(t, filepath.Join(dir, "fx", "b.yml"), brokenConfig)
		drifted := bothPair([]diffItem{{Job: "compile", Field: "job"}}, []diffItem{{Job: "build", Field: "job"}}, nil)
		drifted.Fixture = fixturePath("fx/a.yml")
		gone := diffEvent{Baseline: baselineFile, Fixture: fixturePath("fx/b.yml"), Profile: pushProfile, Pair: "baseline_only", Added: []diffItem{}, Removed: []diffItem{}, Changed: []diffChange{}}

		for name, args := range map[string][]string{
			"baseline check": baselineArgs("check", dir, "--fixtures", "fx/*.yml", "--from", baselineFile, "--output", "json"),
			"check":          checkArgs(dir, "--fixtures", "fx/*.yml", "--check-baseline", baselineFile, "--output", "json"),
		} {
			got := runCLI(t, args)
			if got.code != 2 {
				t.Errorf("%s: SPEC §4.3: 2 comes before 6; exit code = %d, want 2\nstderr: %s", name, got.code, got.stderr)
			}
			if diff := cmp.Diff([]diffEvent{drifted, gone}, summarise(t, got.stdout).diffs); diff != "" {
				t.Errorf("%s: the sections that resolved are still compared; baseline_diff (-want +got):\n%s", name, diff)
			}
		}
	})
}

type refusal struct {
	name       string
	why        string
	command    string
	files      map[string]string
	record     bool
	baseline   func(recorded string) string
	args       func(dir string) []string
	code       int
	stderr     string
	messages   []string
	messageHas string
	absent     []string
}

func TestBaselineRefusals(t *testing.T) {
	t.Parallel()

	ci := map[string]string{".gitlab-ci.yml": okConfig}
	write := func(extra ...string) func(string) []string {
		return func(dir string) []string { return baselineArgs("write", dir, extra...) }
	}
	check := func(extra ...string) func(string) []string {
		return func(dir string) []string { return baselineArgs("check", dir, extra...) }
	}
	checked := func(extra ...string) func(string) []string {
		return func(dir string) []string { return checkArgs(dir, extra...) }
	}
	replace := func(old, repl string) func(string) string {
		return func(recorded string) string { return strings.Replace(recorded, old, repl, 1) }
	}

	tests := []refusal{
		{
			name: "write without --to or template.baseline", why: "the baseline has no place to go: a command line error",
			command: "baseline write", files: ci, args: write(), code: 3,
			stderr: "glci: --to is required: .glci/config.yml sets no template.baseline\n", absent: []string{baselineFile},
		},
		{
			name: "check without --from or template.baseline", why: "there is nothing to compare against: a command line error",
			command: "baseline check", files: ci, args: check(), code: 3,
			stderr: "glci: --from is required: .glci/config.yml sets no template.baseline\n",
		},
		{
			name: "an empty --to", why: "an empty path names no file", command: "baseline write", files: ci,
			args: write("--to", ""), code: 3, stderr: "glci: --to needs a path\n",
		},
		{
			name: "an empty --from", why: "an empty path names no file", command: "baseline check", files: ci,
			args: check("--from", ""), code: 3, stderr: "glci: --from needs a path\n",
		},
		{
			name: "an empty --check-baseline", why: "an empty path names no file", command: "check", files: ci,
			args: checked("--check-baseline", ""), code: 3, stderr: "glci: --check-baseline needs a path\n",
		},
		{
			name: "write over a set with a section that does not resolve", why: "a baseline of part of the sections would silently drop the pairs that failed",
			command: "baseline write", files: map[string]string{"fx/a.yml": okConfig, "fx/b.yml": brokenConfig},
			args: write("--fixtures", "fx/*.yml", "--to", baselineFile, "--output", "json"), code: 2,
			messages: []string{"YAML syntax error"}, messageHas: "YAML syntax error", absent: []string{baselineFile},
		},
		{
			name: "write into a directory that is not there", why: "SPEC §4.3: a file that cannot be written is an environment error",
			command: "baseline write", files: ci, args: write("--to", "zzz-missing/"+baselineFile, "--output", "json"), code: 3,
			messages: []string{"cannot write the baseline: no such file"}, absent: []string{"zzz-missing"},
		},
		{
			name: "check a baseline that is not there", why: "SPEC §4.3: a file that is not found is an environment error",
			command: "baseline check", files: ci, args: check("--from", "zzz-missing.json", "--output", "json"), code: 3,
			messages: []string{"cannot read the baseline: no such file"},
		},
		{
			name: "check --check-baseline that is not there", why: "SPEC §4.3: a file that is not found is an environment error",
			command: "check", files: ci, args: checked("--check-baseline", "zzz-missing.json", "--output", "json"), code: 3,
			messages: []string{"cannot read the baseline: no such file"},
		},
		{
			name: "a baseline that is not JSON", why: "a baseline that does not decode is a broken input, code 2",
			command: "baseline check", files: ci, record: true, baseline: func(recorded string) string { return recorded[:len(recorded)/2] },
			args: check("--from", baselineFile, "--output", "json"), code: 2,
			messages: []string{"not a glci baseline: not JSON: "}, messageHas: "not a glci baseline: not JSON: ",
		},
		{
			name: "check --check-baseline over a baseline that is not JSON", why: "a baseline that does not decode is a broken input, code 2",
			command: "check", files: ci, record: true, baseline: func(recorded string) string { return recorded[:len(recorded)/2] },
			args: checked("--check-baseline", baselineFile, "--output", "json"), code: 2,
			messages: []string{"not a glci baseline: not JSON: "}, messageHas: "not a glci baseline: not JSON: ",
		},
		{
			name: "another schema and another kind", why: "SPEC §4.5: schema glci.v1, kind baseline; every problem is an error event",
			command: "baseline check", files: ci, record: true,
			baseline: func(recorded string) string {
				return strings.NewReplacer(`"schema": "glci.v1"`, `"schema": "glci.v2"`, `"kind": "baseline"`, `"kind": "zzz-report"`).Replace(recorded)
			},
			args: check("--from", baselineFile, "--output", "json"), code: 2,
			messages: []string{
				`not a glci baseline: schema is "glci.v2", want "glci.v1"`,
				`not a glci baseline: kind is "zzz-report", want "baseline"`,
			},
		},
		{
			name: "a pair recorded twice", why: "SPEC §4.5: one entry per pair of fixture and profile",
			command: "baseline check", files: ci, record: true, baseline: duplicateEntries,
			args: check("--from", baselineFile, "--output", "json"), code: 2,
			messages: []string{`not a glci baseline: entries[1]: fixture null and profile "src=push,ref=main" are recorded twice`},
		},
		{
			name: "a job without a name", why: "SPEC §4.5: jobs are compared by name",
			command: "baseline check", files: ci, record: true, baseline: replace(`"name": "build"`, `"name": ""`),
			args: check("--from", baselineFile, "--output", "json"), code: 2,
			messages: []string{"not a glci baseline: entries[0].jobs[0]: name is empty"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runRefusal(t, tc)
		})
	}
}

func duplicateEntries(recorded string) string {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(recorded), &doc); err != nil {
		return "zzz: " + err.Error()
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(doc["entries"], &entries); err != nil {
		return "zzz: " + err.Error()
	}
	doubled, err := json.Marshal(append(entries, entries...))
	if err != nil {
		return "zzz: " + err.Error()
	}
	doc["entries"] = doubled
	out, err := json.Marshal(doc)
	if err != nil {
		return "zzz: " + err.Error()
	}

	return string(out)
}

func runRefusal(t *testing.T, tc refusal) {
	t.Helper()

	checkAllowed(t, tc.command, tc.code)
	dir := treeDir(t, tc.files)
	if tc.record {
		recordBaseline(t, dir)
		path := filepath.Join(dir, baselineFile)
		recorded := readFileText(t, path)
		broken := tc.baseline(recorded)
		if broken == recorded || strings.HasPrefix(broken, "zzz: ") {
			t.Fatalf("why: %s\nthe fixture does not hold its premise: the recorded baseline was not altered (%.80s)", tc.why, broken)
		}
		writeFile(t, path, broken)
	}

	got := runCLI(t, tc.args(dir))
	if got.code != tc.code {
		t.Errorf("why: %s\nexit code = %d, want %d\nstdout: %s\nstderr: %s", tc.why, got.code, tc.code, got.stdout, got.stderr)
	}
	if tc.messages == nil {
		if got.stderr != tc.stderr || got.stdout != "" {
			t.Errorf("why: %s\nstderr = %q, want %q; stdout = %q, want nothing", tc.why, got.stderr, tc.stderr, got.stdout)
		}
	} else {
		s := summarise(t, got.stdout)
		messages := slices.Clone(s.messages)
		if tc.messageHas != "" {
			for i, m := range messages {
				if strings.Contains(m, tc.messageHas) {
					messages[i] = tc.messageHas
				}
			}
		}
		if diff := cmp.Diff(tc.messages, messages); diff != "" {
			t.Errorf("why: %s\nmessages of the error events (-want +got):\n%s", tc.why, diff)
		}
		if s.exitCode != tc.code {
			t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, s.exitCode, tc.code)
		}
		if len(s.diffs) != 0 {
			t.Errorf("why: %s\nbaseline_diff %v next to a refused baseline, want none", tc.why, s.diffs)
		}
	}
	for _, rel := range tc.absent {
		assertNoFile(t, filepath.Join(dir, rel))
	}
}

func TestBaselineWriteKeepsTheOldFileWhenItFails(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"fx/a.yml": okConfig, "fx/b.yml": okConfig})
	recordBaseline(t, dir, "--fixtures", "fx/*.yml")
	old := readFileText(t, filepath.Join(dir, baselineFile))
	writeFile(t, filepath.Join(dir, "fx", "b.yml"), brokenConfig)

	got := runCLI(t, baselineArgs("write", dir, "--fixtures", "fx/*.yml", "--to", baselineFile))
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if diff := cmp.Diff(old, readFileText(t, filepath.Join(dir, baselineFile))); diff != "" {
		t.Errorf("SPEC §4.5: the baseline is updated only by a write that succeeds; the old file changed (-old +now):\n%s", diff)
	}

	writeFile(t, filepath.Join(dir, "fx", "b.yml"), okConfig)
	target := filepath.Join(dir, "zzz-target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	refused := runCLI(t, baselineArgs("write", dir, "--fixtures", "fx/*.yml", "--to", "zzz-target"))
	const refusal = "zzz-target: cannot write the baseline: is a directory"
	if refused.code != 3 || !strings.Contains(refused.stderr, refusal) {
		t.Errorf("--to naming a directory: exit code %d, stderr %q; want 3 and %q", refused.code, refused.stderr, refusal)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Errorf("the target after the refusal: %v, %v; want the directory kept", info, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "state-") && strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("a failed write left %s behind", e.Name())
		}
	}
}

func TestOnlyCheckTakesCheckBaseline(t *testing.T) {
	t.Parallel()

	seen := 0
	for _, spec := range cli.Commands() {
		if !spec.Implemented || spec.Name == "check" {
			continue
		}
		seen++
		t.Run(spec.Name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, spec.Name, 3)
			dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, baselineFile: "{}"})
			args := append(strings.Fields(spec.Name), "-C", dir, "--no-git", "--check-baseline", baselineFile)
			for range spec.ExactArgs {
				args = append(args, "build")
			}
			got := runCLI(t, args)
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3", got.code)
			}
			if want := "glci: flag --check-baseline is not implemented in this release\n"; got.stderr != want || got.stdout != "" {
				t.Errorf("stderr = %q, want %q; stdout = %q, want nothing", got.stderr, want, got.stdout)
			}
		})
	}
	if seen == 0 {
		t.Fatal("cli.Commands() holds no implemented command besides check; the gate checked nothing")
	}
}

type baselineFileShape struct {
	Schema  string `json:"schema"`
	Kind    string `json:"kind"`
	Entries []struct {
		Fixture *string `json:"fixture"`
		Profile string  `json:"profile"`
		Jobs    []struct {
			Name string `json:"name"`
		} `json:"jobs"`
	} `json:"entries"`
}

type recordedKey struct {
	Fixture *string
	Profile string
}

func recordedKeys(t *testing.T, path string) []recordedKey {
	t.Helper()

	var f baselineFileShape
	if err := json.Unmarshal([]byte(readFileText(t, path)), &f); err != nil {
		t.Fatalf("the baseline is not JSON: %v", err)
	}
	out := []recordedKey{}
	for _, e := range f.Entries {
		out = append(out, recordedKey{e.Fixture, e.Profile})
	}

	return out
}

func onlyPair(fixture *string, profile, pair string) diffEvent {
	return diffEvent{Baseline: baselineFile, Fixture: fixture, Profile: profile, Pair: pair, Added: []diffItem{}, Removed: []diffItem{}, Changed: []diffChange{}}
}

func TestBaselineKeysAPairPerFixture(t *testing.T) {
	t.Parallel()

	files := map[string]string{"fx/a.yml": okConfig, "fx/b.yml": needsConfig, "zzz/c.yml": okConfig}
	renamed := strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1)
	drifted := bothPair([]diffItem{{Job: "compile", Field: "job"}}, []diffItem{{Job: "build", Field: "job"}}, nil)
	drifted.Fixture = fixturePath("fx/a.yml")

	tests := []struct {
		name     string
		why      string
		fixtures []string
		changeA  bool
		code     int
		diffs    []diffEvent
	}{
		{
			name: "the same set", why: "SPEC §4.5: every pair compared, none differs",
			fixtures: []string{"fx/*.yml"}, code: 0, diffs: []diffEvent{},
		},
		{
			name: "part of the set", why: "SPEC §4.5: a pair of the baseline the run did not reach is reported and does not drift",
			fixtures: []string{"fx/a.yml"}, code: 0,
			diffs: []diffEvent{onlyPair(fixturePath("fx/b.yml"), pushProfile, "baseline_only")},
		},
		{
			name: "a fixture the baseline lacks", why: "SPEC §4.5: a pair the baseline lacks is reported and does not drift",
			fixtures: []string{"fx/*.yml", "zzz/c.yml"}, code: 0,
			diffs: []diffEvent{onlyPair(fixturePath("zzz/c.yml"), pushProfile, "run_only")},
		},
		{
			name: "no fixture in common", why: "a run that compares nothing would pass in CI unseen",
			fixtures: []string{"zzz/c.yml"}, code: 6,
			diffs: []diffEvent{
				onlyPair(fixturePath("fx/a.yml"), pushProfile, "baseline_only"),
				onlyPair(fixturePath("fx/b.yml"), pushProfile, "baseline_only"),
				onlyPair(fixturePath("zzz/c.yml"), pushProfile, "run_only"),
			},
		},
		{
			name: "one fixture drifted", why: "SPEC §4.5: the pair that differs is the one reported, by its fixture",
			fixtures: []string{"fx/*.yml"}, changeA: true, code: 6, diffs: []diffEvent{drifted},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, files)
			recordBaseline(t, dir, "--fixtures", "fx/*.yml")
			want := []recordedKey{{fixturePath("fx/a.yml"), pushProfile}, {fixturePath("fx/b.yml"), pushProfile}}
			if diff := cmp.Diff(want, recordedKeys(t, filepath.Join(dir, baselineFile))); diff != "" {
				t.Fatalf("SPEC §4.5: a key per fixture; entries of the baseline (-want +got):\n%s", diff)
			}
			if tc.changeA {
				writeFile(t, filepath.Join(dir, "fx", "a.yml"), renamed)
			}
			var extra []string
			for _, f := range tc.fixtures {
				extra = append(extra, "--fixtures", f)
			}

			for name, args := range map[string][]string{
				"baseline check": baselineArgs("check", dir, append(slices.Clone(extra), "--from", baselineFile, "--output", "json")...),
				"check":          checkArgs(dir, append(slices.Clone(extra), "--check-baseline", baselineFile, "--output", "json")...),
			} {
				got := runCLI(t, args)
				if got.code != tc.code {
					t.Errorf("why: %s\n%s: exit code = %d, want %d\nstderr: %s", tc.why, name, got.code, tc.code, got.stderr)
				}
				if diff := cmp.Diff(tc.diffs, summarise(t, got.stdout).diffs); diff != "" {
					t.Errorf("why: %s\n%s: baseline_diff (-want +got):\n%s", tc.why, name, diff)
				}
			}
		})
	}
}

func TestBaselineKeysTheProfile(t *testing.T) {
	t.Parallel()

	const anySource = "build:\n  script: [make]\n"
	write := func(dir string, profile ...string) {
		t.Helper()
		args := append([]string{"baseline", "write", "-C", dir, "--no-git", "--to", baselineFile}, profile...)
		if got := runCLI(t, args); got.code != 0 {
			t.Fatalf("the fixture does not hold its premise: %v exits %d\nstderr: %s", args, got.code, got.stderr)
		}
	}
	checkUnder := func(dir string, profile ...string) cliRun {
		return runCLI(t, append([]string{"baseline", "check", "-C", dir, "--no-git", "--from", baselineFile, "--output", "json"}, profile...))
	}

	t.Run("no profile flag", func(t *testing.T) {
		t.Parallel()

		dir := treeDir(t, map[string]string{".gitlab-ci.yml": anySource})
		write(dir)
		t.Log("expectation from SPEC §16.1, fixture_started: without --source and --ref the profile is default")
		if diff := cmp.Diff([]recordedKey{{nil, "default"}}, recordedKeys(t, filepath.Join(dir, baselineFile))); diff != "" {
			t.Errorf("entries of the baseline (-want +got):\n%s", diff)
		}
	})

	t.Run("tag and protected", func(t *testing.T) {
		t.Parallel()

		dir := treeDir(t, map[string]string{".gitlab-ci.yml": anySource, ".glci/config.yml": "template:\n  fixtures:\n    - path: fx/a.yml\n      ref: v1.2.3\n      tag: true\n      protected: true\n", "fx/a.yml": anySource})
		write(dir, "--source", "push")
		t.Log("expectation from SPEC §16.1, fixture_started: src=<source>,ref=<ref>[,tag][,prot]")
		if diff := cmp.Diff([]recordedKey{{fixturePath("fx/a.yml"), "src=push,ref=v1.2.3,tag,prot"}}, recordedKeys(t, filepath.Join(dir, baselineFile))); diff != "" {
			t.Errorf("entries of the baseline (-want +got):\n%s", diff)
		}
	})

	t.Run("two sources are two pairs", func(t *testing.T) {
		t.Parallel()

		dir := treeDir(t, map[string]string{".gitlab-ci.yml": anySource})
		push := []string{"--source", "push", "--ref", "main"}
		write(dir, push...)
		if diff := cmp.Diff([]recordedKey{{nil, pushProfile}}, recordedKeys(t, filepath.Join(dir, baselineFile))); diff != "" {
			t.Errorf("entries of the baseline (-want +got):\n%s", diff)
		}

		if same := checkUnder(dir, push...); same.code != 0 {
			t.Errorf("control: the same source exits %d, want 0\nstderr: %s", same.code, same.stderr)
		}
		got := checkUnder(dir, "--source", "merge_request_event", "--ref", "main")
		if got.code != 6 {
			t.Errorf("another source shares no pair with the baseline: exit code = %d, want 6\nstderr: %s", got.code, got.stderr)
		}
		want := []diffEvent{
			onlyPair(nil, "src=merge_request_event,ref=main", "run_only"),
			onlyPair(nil, pushProfile, "baseline_only"),
		}
		if diff := cmp.Diff(want, summarise(t, got.stdout).diffs); diff != "" {
			t.Errorf("baseline_diff (-want +got):\n%s", diff)
		}
	})
}

func TestBaselineDiffEventCarriesTheKeysOfSpec161(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": needsConfig})
	recordBaseline(t, dir)
	writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), strings.Replace(needsConfig, "      optional: true\n", "", 1))
	got := runCLI(t, baselineArgs("check", dir, "--from", baselineFile, "--output", "json"))

	keys := specStreamTable(t)["baseline_diff"]
	if len(keys) == 0 {
		t.Fatal("SPEC §16.1 lists no key of baseline_diff; the table moved or changed shape")
	}
	found := 0
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var env struct {
			Event string                     `json:"event"`
			Data  map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if env.Event != "baseline_diff" {
			continue
		}
		found++
		for _, k := range keys {
			if _, ok := env.Data[k]; !ok && !optionalSpecKey("baseline_diff", k) {
				t.Errorf("baseline_diff carries no %q, which SPEC §16.1 lists for it: %s", k, line)
			}
		}
		for _, k := range []string{"added", "removed", "changed"} {
			if raw := env.Data[k]; !bytes.HasPrefix(raw, []byte("[")) {
				t.Errorf("baseline_diff: %s = %s, want a list, [] when empty (SPEC §16.1)", k, raw)
			}
		}
		var changed []map[string]json.RawMessage
		if err := json.Unmarshal(env.Data["changed"], &changed); err != nil || len(changed) != 1 {
			t.Fatalf("changed = %s, want one change", env.Data["changed"])
		}
		for _, k := range []string{"job", "field", "from", "to"} {
			if _, ok := changed[0][k]; !ok {
				t.Errorf("a change of baseline_diff carries no %q, which SPEC §16.1 lists for it: %s", k, env.Data["changed"])
			}
		}
	}
	if found != 1 {
		t.Fatalf("the stream holds %d baseline_diff events, want 1:\n%s", found, got.stdout)
	}
}
