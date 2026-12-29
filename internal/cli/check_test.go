package cli_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/testfs"
)

// env.disk measures the volume the test's temp dir is on: under 5 GiB free it fails at Warn and moves every --fail-on warn code
func checkArgs(dir string, extra ...string) []string {
	args := append([]string{"check", "-C", dir, "--skip-checks", string(check.EnvDisk)}, listProfile...)

	return append(args, extra...)
}

type streamedCheck struct {
	ID       string `json:"id"`
	Group    string `json:"group"`
	Severity string `json:"severity"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail"`
}

func (c streamedCheck) verdict() string {
	if c.Reason == "" {
		return c.Status
	}

	return c.Status + "/" + c.Reason
}

func streamedChecks(t *testing.T, stream string) []streamedCheck {
	t.Helper()

	var out []streamedCheck
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		if ev.Event != "check_result" {
			continue
		}
		var c streamedCheck
		if err := json.Unmarshal(ev.Data, &c); err != nil {
			t.Fatalf("line %d: check_result: %v", i+1, err)
		}
		out = append(out, c)
	}

	return out
}

func checksByID(t *testing.T, checks []streamedCheck) map[string]streamedCheck {
	t.Helper()

	out := make(map[string]streamedCheck, len(checks))
	for _, c := range checks {
		if _, dup := out[c.ID]; dup {
			t.Errorf("check_result for %s appears twice", c.ID)
		}
		out[c.ID] = c
	}

	return out
}

// A run of error or check_result events reads as one entry
func eventKinds(t *testing.T, stream string) []string {
	t.Helper()

	var kinds []string
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		if n := len(kinds); ev.Event == "check_started" || n > 0 && kinds[n-1] == ev.Event && (ev.Event == "error" || ev.Event == "check_result") {
			continue
		}
		kinds = append(kinds, ev.Event)
	}

	return kinds
}

var (
	machineFields = regexp.MustCompile(`"(ts|duration_ms)":("[^"]*"|[0-9]+)`)
	freeSpace     = regexp.MustCompile(`[0-9]+(\.[0-9]+)? GiB`)
)

func withoutMachineFields(stream string) string {
	return withoutFreeSpace(machineFields.ReplaceAllString(stream, `"$1":X`))
}

func withoutFreeSpace(out string) string {
	return freeSpace.ReplaceAllString(out, "X GiB")
}

func catalogIDs() []string {
	out := make([]string, 0, len(check.IDs()))
	for _, id := range check.IDs() {
		out = append(out, string(id))
	}
	slices.Sort(out)

	return out
}

func dependantsInRegistry(t *testing.T, roots []string) []string {
	t.Helper()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	users := map[string][]string{}
	for _, c := range reg.Checks() {
		for _, dep := range c.DependsOn {
			users[string(dep)] = append(users[string(dep)], string(c.ID))
		}
	}
	seen := map[string]bool{}
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, u := range users[id] {
			if !seen[u] {
				seen[u] = true
				queue = append(queue, u)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	slices.Sort(out)

	return out
}

func TestCheckStreamsItsEventsInOrder(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	tests := []struct {
		name  string
		why   string
		files map[string]string
		args  func(dir string) []string
		code  int
		kinds []string
	}{
		{
			name:  "a configuration that resolves",
			why:   "ADR-0239 D2: pipeline_resolved before the checks, the checks before pipeline_finished",
			files: map[string]string{".gitlab-ci.yml": treeConfig},
			args:  func(dir string) []string { return checkArgs(dir, "--output", "json") },
			code:  0,
			kinds: []string{"run_started", "pipeline_resolved", "checks_planned", "check_result", "checks_finished", "pipeline_finished"},
		},
		{
			name:  "a configuration that does not parse",
			why:   "ADR-0239 D2: an error of the resolve leaves no pipeline_resolved and the checks still run",
			files: map[string]string{".gitlab-ci.yml": brokenConfig},
			args:  func(dir string) []string { return checkArgs(dir, "--output", "json") },
			code:  2,
			kinds: []string{"run_started", "error", "checks_planned", "check_result", "checks_finished", "pipeline_finished"},
		},
		{
			name:  "a .glci/config.yml that does not validate",
			why:   "ADR-0239 D2: an environment error is code 3 and runs no check",
			files: map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": "zzz_unknown: kept\n"},
			args:  func(dir string) []string { return checkArgs(dir, "--output", "json") },
			code:  3,
			kinds: []string{"run_started", "error", "pipeline_finished"},
		},
		{
			name:  "a file that is not there",
			why:   "ADR-0239 D2: an environment error is code 3 and runs no check",
			files: map[string]string{},
			args: func(dir string) []string {
				return checkArgs(dir, "-f", filepath.Join(dir, "zzz-missing.yml"), "--output", "json")
			},
			code:  3,
			kinds: []string{"run_started", "error", "pipeline_finished"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tc.files)
			got := runCLI(t, tc.args(dir))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			checkStreamLines(t, got.stdout, spec)
			if diff := cmp.Diff(tc.kinds, eventKinds(t, got.stdout)); diff != "" {
				t.Errorf("why: %s\norder of the kinds of events (-want +got):\n%s", tc.why, diff)
			}
			if _, exit := lintStream(t, got.stdout); exit != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, exit, tc.code)
			}

			again := runCLI(t, tc.args(dir))
			if diff := cmp.Diff(withoutMachineFields(got.stdout), withoutMachineFields(again.stdout)); diff != "" {
				t.Errorf("two runs over the same input differ (-first +second):\n%s", diff)
			}
		})
	}
}

func TestCheckRunsExactlyTheGroupsOfItsRow(t *testing.T) {
	t.Parallel()

	want := specCheckGroups(t)["check"]
	if diff := cmp.Diff([]string{"A", "B", "C", "D", "E"}, want); diff != "" {
		t.Fatalf("the row of check in SPEC §4.6 reads differently (-expected +SPEC):\n%s", diff)
	}

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, checkArgs(dir, "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	var groups []string
	for _, c := range streamedChecks(t, got.stdout) {
		if !slices.Contains(groups, c.Group) {
			groups = append(groups, c.Group)
		}
	}
	slices.Sort(groups)
	if diff := cmp.Diff(want, groups); diff != "" {
		t.Errorf("groups of check_result (-SPEC §4.6 +stream):\n%s", diff)
	}
}

func TestCheckStreamsEveryCheckOnABrokenConfiguration(t *testing.T) {
	t.Parallel()

	catalog := catalogIDs()
	tests := []struct {
		name    string
		why     string
		withGit bool
	}{
		{
			name: "--no-git",
			why:  "ROADMAP M3 acceptance through glci check: git is not asked, group A answers not_applicable",
		},
		{
			name:    "a repository",
			why:     "ROADMAP M3 acceptance through glci check: group A asks the real git next to the broken configuration",
			withGit: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": brokenConfig})
			args := checkArgs(dir, "--output", "json")
			if tc.withGit {
				if _, err := exec.LookPath("git"); err != nil {
					t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
				}
				gitInit(t, dir)
				gitRun(t, dir, "add", "--", ".gitlab-ci.yml")
				gitRun(t, dir, "-c", "commit.gpgsign=false", "commit", "-m", "the configuration")
				args = []string{"check", "-C", dir, "--source", "push", "--ref", "main", "--output", "json"}
			}

			got := runCLI(t, args)
			if got.code != 2 {
				t.Errorf("why: %s\nexit code = %d, want 2\nstderr: %s", tc.why, got.code, got.stderr)
			}
			checks := streamedChecks(t, got.stdout)
			byID := checksByID(t, checks)

			ids := make([]string, 0, len(checks))
			for _, c := range checks {
				ids = append(ids, c.ID)
			}
			slices.Sort(ids)
			if diff := cmp.Diff(catalog, ids); diff != "" {
				t.Fatalf("why: %s\ncheck_result IDs against the catalog (-want +got):\n%s", tc.why, diff)
			}

			var blockFails, gated []string
			for _, c := range checks {
				if c.Status == "fail" && c.Severity == "block" {
					blockFails = append(blockFails, c.ID)
				}
				if c.verdict() == "skip/depends_failed" {
					gated = append(gated, c.ID)
				}
			}
			slices.Sort(blockFails)
			slices.Sort(gated)
			if diff := cmp.Diff([]string{"cfg.yaml"}, blockFails); diff != "" {
				t.Errorf("why: %s\nfailed Block checks (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(dependantsInRegistry(t, blockFails), gated, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\nskip/depends_failed against the DependsOn closure of %v (-want +got):\n%s", tc.why, blockFails, diff)
			}
			cfgYaml := dependantsInRegistry(t, []string{"cfg.yaml"})
			if len(cfgYaml) == 0 {
				t.Fatalf("nothing depends on cfg.yaml in the registry; the acceptance has no silencing to show")
			}

			shown := []string{"sec.store", "cache.writable"}
			for _, id := range catalog {
				if strings.HasPrefix(id, "env.") {
					shown = append(shown, id)
				}
			}
			for _, id := range shown {
				if v := byID[id].verdict(); v == "skip/depends_failed" || v == "" {
					t.Errorf("why: %s\n%s reads %q; ROADMAP M3 wants it counted and shown next to the broken configuration", tc.why, id, v)
				}
			}
			for _, id := range []string{"var.undefined", "var.empty", "var.file", "var.shadow", "var.protected", "job.unsupported", "art.paths"} {
				if v := byID[id].verdict(); v != "skip/not_applicable" {
					t.Errorf("why: %s\n%s reads %s (%q) on a configuration that never resolved, want skip/not_applicable", tc.why, id, v, byID[id].Detail)
				}
			}
			t.Logf("%d check_result events, failed Block %v, %d skip/depends_failed", len(checks), blockFails, len(gated))
		})
	}
}

const checkNeedsSourceConfig = "workflow:\n" +
	"  rules:\n" +
	"    - when: always\n" +
	"build:\n" +
	"  stage: build\n" +
	"  script: make\n" +
	"  rules:\n" +
	"    - if: $CI_PIPELINE_SOURCE == \"merge_request_event\"\n" +
	"      when: never\n" +
	"    - when: on_success\n" +
	"test:\n" +
	"  stage: test\n" +
	"  needs: [build]\n" +
	"  script: make test\n" +
	"  rules:\n" +
	"    - when: on_success\n"

func fixtureLine(t *testing.T, text, prefix string) int {
	t.Helper()

	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return i + 1
		}
	}
	t.Fatalf("no line starts with %q in the fixture", prefix)

	return 0
}

func TestCheckNeedsExcludedFollowsTheSource(t *testing.T) {
	t.Parallel()

	at := ".gitlab-ci.yml:" + strconv.Itoa(fixtureLine(t, checkNeedsSourceConfig, "test:")) + ":1: "
	tests := []struct {
		name   string
		why    string
		source string
		code   int
		want   string
		errors []errorEvent
	}{
		{
			name:   "merge_request_event on feature/x",
			why:    "ROADMAP M3 acceptance: the needed job is excluded by rules under a merge request; the need is an error of the resolve, code 2 outranks 4",
			source: "merge_request_event",
			code:   2,
			want:   "fail",
		},
		{
			name:   "push on feature/x",
			why:    "ROADMAP M3 acceptance: control run of the same configuration where the needed job stays",
			source: "push",
			code:   0,
			want:   "pass",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": checkNeedsSourceConfig})
			got := runCLI(t, []string{"check", "-C", dir, "--no-git", "--source", tc.source, "--ref", "feature/x", "--output", "json"})
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			byID := checksByID(t, streamedChecks(t, got.stdout))
			r, ok := byID["job.needs.excluded"]
			if !ok {
				t.Fatalf("why: %s\nno check_result for job.needs.excluded", tc.why)
			}
			if r.verdict() != tc.want {
				t.Errorf("why: %s\njob.needs.excluded reads %s (%q), want %s", tc.why, r.verdict(), r.Detail, tc.want)
			}
			if tc.want == "fail" && !strings.HasPrefix(r.Detail, at) {
				t.Errorf("why: %s\njob.needs.excluded Detail = %q, want it to start at the job that needs, %q", tc.why, r.Detail, at)
			}
			for _, id := range []string{"cfg.yaml", "cfg.schema", "pipe.empty"} {
				if v := byID[id].verdict(); v != "pass" {
					t.Errorf("why: %s\n%s reads %s (%q), want pass: the run must differ in job.needs.excluded alone", tc.why, id, v, byID[id].Detail)
				}
			}

			errs, _ := lintStream(t, got.stdout)
			var codes []string
			for _, e := range errs {
				codes = append(codes, e.Code)
			}
			wantCodes := []string{}
			if tc.want == "fail" {
				wantCodes = []string{"job.needs.excluded"}
			}
			if diff := cmp.Diff(wantCodes, codes, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\ncodes of the error events (-want +got):\n%s", tc.why, diff)
			}
			for _, e := range errs {
				if want := fixtureLine(t, checkNeedsSourceConfig, "test:"); e.Line != want {
					t.Errorf("why: %s\n%s at line %d, want %d, the line of test:", tc.why, e.Code, e.Line, want)
				}
			}
		})
	}
}

func TestCheckExitCodeFollowsTheFailOnThreshold(t *testing.T) {
	t.Parallel()

	bom := string([]byte{0xEF, 0xBB, 0xBF})
	tests := []struct {
		name    string
		why     string
		config  string
		extra   []string
		premise map[string]string
		code    int
	}{
		{
			name:    "control: a clean pipeline under warn",
			why:     "nothing fails or warns, so warn has nothing to count",
			config:  treeConfig,
			extra:   []string{"--fail-on", "warn"},
			premise: map[string]string{"cfg.bom": "pass", "pipe.empty": "pass"},
			code:    0,
		},
		{
			name:    "a warn failure under block",
			why:     "SPEC §4.3: under block a Warn prints and leaves the code alone",
			config:  bom + treeConfig,
			premise: map[string]string{"cfg.bom": "fail"},
			code:    0,
		},
		{
			name:    "a warn failure under an explicit block",
			why:     "the flag set to its default behaves as the default",
			config:  bom + treeConfig,
			extra:   []string{"--fail-on", "block"},
			premise: map[string]string{"cfg.bom": "fail"},
			code:    0,
		},
		{
			name:    "a warn failure under warn",
			why:     "SPEC §4.3: under warn any Warn gives code 4",
			config:  bom + treeConfig,
			extra:   []string{"--fail-on", "warn"},
			premise: map[string]string{"cfg.bom": "fail"},
			code:    4,
		},
		{
			name:    "a block failure under block",
			why:     "SPEC §4.3: code 4 on Fail with Severity=Block",
			config:  notCreatedConfig,
			premise: map[string]string{"pipe.empty": "fail"},
			code:    4,
		},
		{
			name:    "an info failure under warn",
			why:     "Severity=Info never gives code 4",
			config:  treeExcludedConfig,
			extra:   []string{"--fail-on", "warn"},
			premise: map[string]string{"job.excluded": "fail"},
			code:    0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.config})
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			byID := checksByID(t, streamedChecks(t, got.stdout))
			for id, want := range tc.premise {
				if v := byID[id].Status; v != want {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: %s = %q, want %s", tc.why, id, v, want)
				}
			}
			if got.code != tc.code {
				var crossing []string
				for _, c := range byID {
					if c.Status == "fail" || c.Status == "warn" {
						crossing = append(crossing, c.Severity+" "+c.verdict()+" "+c.ID)
					}
				}
				slices.Sort(crossing)
				t.Errorf("why: %s\nexit code = %d, want %d\nchecks that fail or warn: %v\nstderr: %s", tc.why, got.code, tc.code, crossing, got.stderr)
			}
			if _, exit := lintStream(t, got.stdout); exit != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, exit, tc.code)
			}
		})
	}
}

func TestCheckCountsTheChecksThatFailTheRun(t *testing.T) {
	t.Parallel()

	bom := string([]byte{0xEF, 0xBB, 0xBF})
	tests := []struct {
		name    string
		why     string
		config  string
		failOn  string
		premise map[string]string
		code    int
		failed  int64
	}{
		{
			name:    "a warn failure under warn",
			why:     "SPEC §4.3: cfg.bom fails at Warn and gives code 4 under warn; the verdict names the check that did it",
			config:  bom + treeConfig,
			failOn:  "warn",
			premise: map[string]string{"cfg.bom": "warn fail"},
			code:    4,
			failed:  1,
		},
		{
			name:    "control: the same warn failure under block",
			why:     "SPEC §4.3: under block a Warn prints and leaves the code alone, so nothing failed the run",
			config:  bom + treeConfig,
			failOn:  "block",
			premise: map[string]string{"cfg.bom": "warn fail"},
			code:    0,
			failed:  0,
		},
		{
			name:    "a block failure under the default",
			why:     "SPEC §4.3: code 4 on Fail with Severity=Block",
			config:  notCreatedConfig,
			premise: map[string]string{"pipe.empty": "block fail"},
			code:    4,
			failed:  1,
		},
		{
			name:    "an info failure under warn",
			why:     "SPEC §4.3: Severity=Info never gives code 4, so it is not counted",
			config:  treeExcludedConfig,
			failOn:  "warn",
			premise: map[string]string{"job.excluded": "info fail"},
			code:    0,
			failed:  0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.config})
			var extra []string
			failOn := "block"
			if tc.failOn != "" {
				extra, failOn = []string{"--fail-on", tc.failOn}, tc.failOn
			}

			stream := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, extra...)...))
			evs := fixtureEvents(t, stream.stdout)
			for _, ev := range evs {
				if want, ok := tc.premise[ev.ID]; ok && ev.Event == "check_result" && ev.Severity+" "+ev.Status != want {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: %s = %s %s, want %s", tc.why, ev.ID, ev.Severity, ev.Status, want)
				}
			}
			if stream.code != tc.code {
				t.Errorf("why: %s\n--output json: exit code = %d, want %d\nstderr: %s", tc.why, stream.code, tc.code, stream.stderr)
			}
			fin := finishedOf(t, evs)
			got, present := fin.Counters["checks_failed"]
			if !present || got != tc.failed {
				t.Errorf("why: %s\npipeline_finished checks_failed = %d (present %v), want %d, present at zero too\ncounters: %v", tc.why, got, present, tc.failed, fin.Counters)
			}
			if n := checksCrossing(evs, failOn); n != got {
				t.Errorf("why: %s\nchecks_failed = %d, the stream holds %d check_result over --fail-on %s", tc.why, got, n, failOn)
			}
			var statusFails, finishedFails int64
			for _, line := range strings.Split(strings.TrimSuffix(stream.stdout, "\n"), "\n") {
				var ev struct {
					Event string `json:"event"`
					Data  struct {
						Status string `json:"status"`
						Fail   int64  `json:"fail"`
					} `json:"data"`
				}
				if err := json.Unmarshal([]byte(line), &ev); err != nil {
					t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
				}
				switch {
				case ev.Event == "check_result" && ev.Data.Status == "fail":
					statusFails++
				case ev.Event == "checks_finished":
					finishedFails = ev.Data.Fail
				}
			}
			if finishedFails != statusFails {
				t.Errorf("why: %s\nchecks_finished fail = %d, the stream holds %d check_result with status fail: the event counts statuses whatever the severity", tc.why, finishedFails, statusFails)
			}
			for _, name := range []string{"jobs", "stages", "sections"} {
				if _, ok := fin.Counters[name]; ok == (name == "sections") {
					t.Errorf("why: %s\ncounter %s present = %v; a run without fixtures counts jobs and stages and no sections\ncounters: %v", tc.why, name, ok, fin.Counters)
				}
			}

			plain := runCLI(t, checkArgs(dir, extra...))
			if plain.code != tc.code {
				t.Errorf("why: %s\nplain: exit code = %d, want %d\nstderr: %s", tc.why, plain.code, tc.code, plain.stderr)
			}
			status := "success"
			if tc.code != 0 {
				status = "failed"
			}
			want := "glci: " + status
			names := make([]string, 0, len(fin.Counters))
			for name := range fin.Counters {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				if n := fin.Counters[name]; n != 0 {
					want += ", " + name + " " + strconv.FormatInt(n, 10)
				}
			}
			lines := strings.Split(strings.TrimSuffix(plain.stdout, "\n"), "\n")
			if diff := cmp.Diff(want, lines[len(lines)-1]); diff != "" {
				t.Errorf("why: %s\nthe plain verdict, the non-zero counters of the stream by name (-want +got):\n%s", tc.why, diff)
			}
			if mentions := strings.Contains(lines[len(lines)-1], "checks_failed"); mentions != (tc.failed > 0) {
				t.Errorf("why: %s\nthe verdict %q names checks_failed = %v, want %v", tc.why, lines[len(lines)-1], mentions, tc.failed > 0)
			}
		})
	}
}

func TestCheckHonoursSkipChecks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		extra []string
		want  map[string]string
	}{
		{name: "control: no --skip-checks", want: map[string]string{"job.excluded": "fail", "job.tags": "pass"}},
		{name: "one id", extra: []string{"--skip-checks", "job.excluded"}, want: map[string]string{"job.excluded": "skip/user_skipped", "job.tags": "pass"}},
		{name: "a comma list", extra: []string{"--skip-checks", "job.excluded,job.tags"}, want: map[string]string{"job.excluded": "skip/user_skipped", "job.tags": "skip/user_skipped"}},
		{name: "a repeated flag", extra: []string{"--skip-checks", "job.excluded", "--skip-checks", "job.tags"}, want: map[string]string{"job.excluded": "skip/user_skipped", "job.tags": "skip/user_skipped"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeExcludedConfig})
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			byID := checksByID(t, streamedChecks(t, got.stdout))
			gotV := map[string]string{}
			for id := range tc.want {
				gotV[id] = byID[id].verdict()
			}
			if diff := cmp.Diff(tc.want, gotV); diff != "" {
				t.Errorf("verdicts (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCheckRefusesTheFlagsItDoesNotTake(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		extra  []string
		stderr string
	}{
		{name: "--privileged", extra: []string{"--privileged"}, stderr: "glci: flag --privileged is not implemented in this release\n"},
		{name: "--password-command", extra: []string{"--password-command", "zzz-print-password"}, stderr: "glci: flag --password-command is not implemented in this release\n"},
		{name: "an empty id in --skip-checks", extra: []string{"--skip-checks", "job.excluded,"}, stderr: "glci: --skip-checks must not hold an empty check id\n"},
		{name: "an unknown id in --skip-checks", extra: []string{"--skip-checks", "zzz.nope"}, stderr: "glci: unknown check id \"zzz.nope\" in --skip-checks\n"},
		{name: "an empty --ignore-var", extra: []string{"--ignore-var", ""}, stderr: "glci: --ignore-var must not hold an empty pattern\n"},
		{name: "an empty --ignore-var beside a pattern", extra: []string{"--ignore-var", "", "--ignore-var", "ZZZ_*"}, stderr: "glci: --ignore-var must not hold an empty pattern\n"},
		{name: "an unknown --fail-on", extra: []string{"--fail-on", "bogus"}, stderr: "glci: unknown value \"bogus\" for --fail-on, expected one of block, warn\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			got := runCLI(t, checkArgs(dir, tc.extra...))
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3", got.code)
			}
			if got.stderr != tc.stderr {
				t.Errorf("stderr = %q, want %q", got.stderr, tc.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing; the run never started", got.stdout)
			}
		})
	}
}

const checkUndefinedVarConfig = "build:\n  stage: build\n  script: echo $ZZZ_UNSET\n"

func TestIgnoreVarSilencesTheUndefinedNameOfCheckAndLeavesTreeAlone(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": checkUndefinedVarConfig})

	tests := []struct {
		name  string
		extra []string
		want  string
	}{
		{name: "control: no --ignore-var", want: "fail"},
		{name: "a pattern over the name", extra: []string{"--ignore-var", "ZZZ_*"}, want: "pass"},
		{name: "a pattern beside the name", extra: []string{"--ignore-var", "YYY_*"}, want: "fail"},
	}
	for _, tc := range tests {
		t.Run("check/"+tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0: var.undefined is Warn\nstderr: %s", got.code, got.stderr)
			}
			r := checksByID(t, streamedChecks(t, got.stdout))["var.undefined"]
			if r.Status != tc.want {
				t.Errorf("var.undefined = %s (%q), want %s", r.verdict(), r.Detail, tc.want)
			}
			if tc.want == "fail" && !strings.Contains(r.Detail, "ZZZ_UNSET") {
				t.Errorf("var.undefined Detail = %q, want it to name ZZZ_UNSET", r.Detail)
			}
		})
	}

	t.Run("tree", func(t *testing.T) {
		t.Parallel()

		control := runCLI(t, treeArgs(dir, "--output", "plain"))
		got := runCLI(t, treeArgs(dir, "--output", "plain", "--ignore-var", "ZZZ_*"))
		if control.code != 0 || got.code != 0 {
			t.Fatalf("exit codes = %d without and %d with --ignore-var, want 0 and 0\nstderr: %q", control.code, got.code, got.stderr)
		}
		if diff := cmp.Diff(control.stdout, got.stdout); diff != "" {
			t.Errorf("tree runs no group D, so --ignore-var has nothing to act on (-without +with):\n%s", diff)
		}
		if got.stderr != control.stderr {
			t.Errorf("stderr = %q with --ignore-var, want %q as without it", got.stderr, control.stderr)
		}
	})
}

func TestCheckAsTemplateSkipsWhatAFragmentLacks(t *testing.T) {
	t.Parallel()

	templ := "skip/template_mode"
	tests := []struct {
		name  string
		why   string
		extra []string
		code  int
		want  map[string]string
	}{
		{
			name:  "a template of hidden jobs only",
			why:   "SPEC §4.4: the checks a fragment cannot answer",
			extra: []string{"--as-template"},
			code:  0,
			want: map[string]string{
				"cfg.stages": templ, "cfg.needs": templ, "cfg.dependencies": templ,
				"cfg.jobs": templ, "job.needs.excluded": templ, "pipe.empty": templ,
			},
		},
		{
			name: "control: the template without the mode",
			why:  "the same checks run on the file as a pipeline: it has no visible job, cfg.jobs fails and gates pipe.empty",
			code: 2,
			want: map[string]string{
				"cfg.stages": "pass", "cfg.needs": "pass", "cfg.dependencies": "pass",
				"cfg.jobs": "fail", "job.needs.excluded": "pass", "pipe.empty": "skip/depends_failed",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", tc.code)
			dir := treeDir(t, map[string]string{"tpl.yml": tplHiddenOnly})
			got := runCLI(t, templateArgs("check", dir, "tpl.yml", append(tc.extra, "--output", "json")...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			byID := checksByID(t, streamedChecks(t, got.stdout))
			gotV := map[string]string{}
			for _, id := range templateSkippedIDs {
				gotV[id] = byID[id].verdict()
			}
			if diff := cmp.Diff(tc.want, gotV); diff != "" {
				t.Errorf("why: %s\ncheck results (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCheckPlainIsTheChecklistAlone(t *testing.T) {
	t.Parallel()

	titles := map[string]string{"A": "Environment", "B": "Configuration", "C": "Connections", "D": "Data", "E": "Runnable"}

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	stream := runCLI(t, checkArgs(dir, "--output", "json"))
	if stream.code != 0 {
		t.Fatalf("--output json: exit code = %d, want 0\nstderr: %s", stream.code, stream.stderr)
	}
	var want []string
	for _, c := range streamedChecks(t, stream.stdout) {
		want = append(want, titles[c.Group]+" "+c.ID)
	}

	for _, extra := range [][]string{nil, {"--output", "plain"}} {
		t.Run(strings.Join(append([]string{"args"}, extra...), " "), func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, checkArgs(dir, extra...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			if got.stderr != "" {
				t.Errorf("stderr = %q, want nothing on a configuration that resolves", got.stderr)
			}
			lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
			if n := len(lines); n < 3 || !strings.HasPrefix(lines[n-1], "glci: success") || lines[n-3] != "" || !strings.HasPrefix(lines[n-2], "  ") {
				t.Fatalf("stdout does not close with an empty line, the summary and the verdict:\n%s", got.stdout)
			}

			var have []string
			group := ""
			for i, line := range lines[:len(lines)-3] {
				switch {
				case line == "":
					if i == 0 || lines[i-1] == "" {
						t.Errorf("line %d: an empty line that separates no two groups:\n%s", i+1, got.stdout)
					}
				case strings.HasPrefix(line, "  "):
					fields := strings.Fields(line)
					if group == "" || len(fields) < 2 {
						t.Errorf("line %d %q is no check line under a group title:\n%s", i+1, line, got.stdout)

						continue
					}
					have = append(have, group+" "+fields[1])
				case slices.Contains(mapValues(titles), line):
					group = line
				default:
					t.Errorf("line %d %q is neither a group title nor a check line; check prints no tree and no stage listing (ADR-0239 D1):\n%s", i+1, line, got.stdout)
				}
			}
			if diff := cmp.Diff(want, have); diff != "" {
				t.Errorf("the checklist against the check_result events of --output json (-json +plain):\n%s", diff)
			}
			if strings.ContainsAny(got.stdout, "┌└│") {
				t.Errorf("stdout holds a frame of the tree:\n%s", got.stdout)
			}
		})
	}
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}

	return out
}

func TestCheckStopsOnATrackedLocalYml(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/local.yml": "default_branch: main\n"})
	gitInit(t, dir)
	gitRun(t, dir, "add", "-f", "--", ".gitlab-ci.yml", ".glci/local.yml")

	got := runCLI(t, []string{"check", "-C", dir, "--source", "push", "--ref", "main", "--output", "json"})
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstdout: %q\nstderr: %q", got.code, got.stdout, got.stderr)
	}
	var refusals []string
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Message string `json:"message"`
				Pos     *struct {
					File string `json:"file"`
				} `json:"pos"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if ev.Event == "error" && ev.Data.Pos != nil {
			refusals = append(refusals, ev.Data.Pos.File+" | "+ev.Data.Message)
		}
	}
	want := []string{".glci/local.yml | " + trackedLocalRefusal}
	if diff := cmp.Diff(want, refusals); diff != "" {
		t.Errorf("error events of the stream, pos.file | message (-want +got):\n%s", diff)
	}
	if n := len(streamedChecks(t, got.stdout)); n != 0 {
		t.Errorf("the stream holds %d check_result events; the run stops before any check", n)
	}

	plain := runCLI(t, []string{"check", "-C", dir, "--source", "push", "--ref", "main"})
	if plain.code != 3 {
		t.Errorf("plain: exit code = %d, want 3\nstderr: %q", plain.code, plain.stderr)
	}
	wantRefusalNamesThePathOnce(t, plain.stderr)
}

const trackedLocalRefusal = "the file is under version control: it describes the trust of this machine and cannot come from the repository"

func wantRefusalNamesThePathOnce(t *testing.T, stderr string) {
	t.Helper()

	var lines []string
	for line := range strings.SplitSeq(stderr, "\n") {
		if strings.Contains(line, trackedLocalRefusal) {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("stderr holds %d lines with the refusal of SPEC §24.1, want 1:\n%s", len(lines), stderr)
	}
	if !strings.Contains(lines[0], ".glci/local.yml: "+trackedLocalRefusal) {
		t.Errorf("the refusal reads %q, want the path, a colon and the reason", lines[0])
	}
	if n := strings.Count(lines[0], ".glci/local.yml"); n != 1 {
		t.Errorf("the refusal names .glci/local.yml %d times, want once:\n%s", n, lines[0])
	}
}

func TestCheckPipeEmptyFollowsAJobSetTheConfigurationLeftWhole(t *testing.T) {
	t.Parallel()

	const tpl = "templates/tpl.yml"
	tests := []struct {
		name    string
		why     string
		files   map[string]string
		extra   []string
		section string
		premise map[string]string
		want    string
		code    int
	}{
		{
			name:    "control: rules exclude every job",
			why:     "SPEC §5.7: the job set is whole and the rules empty it, so pipe.empty runs and fails",
			files:   map[string]string{".gitlab-ci.yml": "a:\n  script: [make]\n  rules:\n    - when: never\n"},
			premise: map[string]string{"cfg.script": "pass", "cfg.jobs": "pass"},
			want:    "fail",
			code:    4,
		},
		{
			name:    "every job without script",
			why:     "SPEC §5.2: cfg.script leaves the entry out of the model before phase 11, so the rules did not empty the pipeline",
			files:   map[string]string{".gitlab-ci.yml": "a:\n  stage: test\n"},
			premise: map[string]string{"cfg.script": "fail", "job.excluded": "pass"},
			want:    "skip/depends_failed",
			code:    2,
		},
		{
			name:    "one job of two without script",
			why:     "SPEC §5.2: the surviving job does not make a count of an invalid configuration a verdict on the pipeline",
			files:   map[string]string{".gitlab-ci.yml": "a:\n  script: [make]\nb:\n  stage: test\n"},
			premise: map[string]string{"cfg.script": "fail"},
			want:    "skip/depends_failed",
			code:    2,
		},
		{
			name:    "no visible job",
			why:     "SPEC §5.2: cfg.jobs finds no job to run, so the rules had nothing to exclude",
			files:   map[string]string{".gitlab-ci.yml": ".a:\n  script: [make]\n"},
			premise: map[string]string{"cfg.jobs": "fail"},
			want:    "skip/depends_failed",
			code:    2,
		},
		{
			name: "a fixture over a template without script",
			why:  "SPEC §4.4: the fixture is a pipeline, and cfg.script of the template line gates pipe.empty in its section",
			files: map[string]string{
				tpl:        "a:\n  stage: test\n",
				"fx/a.yml": "include:\n  - local: " + tpl + "\n",
			},
			extra:   []string{"-f", tpl, "--as-template", "--fixtures", "fx/*.yml"},
			section: "fx/a.yml",
			premise: map[string]string{"cfg.script": "fail", "job.excluded": "pass"},
			want:    "skip/depends_failed",
			code:    2,
		},
		{
			name: "the template section of the same run",
			why:  "ADR-0238 D5: a failed dependency is decided before the mode, so the template section gates pipe.empty too",
			files: map[string]string{
				tpl:        "a:\n  stage: test\n",
				"fx/a.yml": "include:\n  - local: " + tpl + "\n",
			},
			extra:   []string{"-f", tpl, "--as-template", "--fixtures", "fx/*.yml"},
			section: tpl,
			premise: map[string]string{"cfg.script": "fail"},
			want:    "skip/depends_failed",
			code:    2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tc.files)
			got := runCLI(t, checkArgs(dir, append(tc.extra, "--output", "json")...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			byID := sectionChecks(fixtureEvents(t, got.stdout), tc.section)
			for id, want := range tc.premise {
				if v := byID[id]; v != want {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: %s = %q, want %s", tc.why, id, v, want)
				}
			}
			if v := byID["pipe.empty"]; v != tc.want {
				t.Errorf("why: %s\npipe.empty reads %q, want %s", tc.why, v, tc.want)
			}
		})
	}
}

func TestRecheckIsAcceptedByTheCommandsThatKeepNothing(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	lint := []string{"lint", "-C", dir}
	for name, args := range map[string][]string{
		"check":  checkArgs(dir),
		"tree":   treeArgs(dir),
		"lint":   lint,
		"matrix": append([]string{"matrix", "-C", dir}, listProfile...),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			control := runCLI(t, args)
			got := runCLI(t, append(slices.Clone(args), "--recheck"))

			if got.code == 3 || got.code != control.code {
				t.Errorf("exit code with --recheck = %d, without %d, want the same and not 3\nstderr: %s", got.code, control.code, got.stderr)
			}
			if strings.Contains(got.stderr, "--recheck") {
				t.Errorf("stderr = %q, want nothing about --recheck", got.stderr)
			}
		})
	}
}
