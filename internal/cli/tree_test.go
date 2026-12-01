package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

const treeConfig = "stages: [build, test]\ncompile:\n  stage: build\n  script: [make]\nunit:\n  stage: test\n  script: [make test]\n"

const treeNeedsExcludedConfig = "stages: [build, test]\nbuild:\n  stage: build\n  script: [make]\n  rules:\n    - when: never\ntest:\n  stage: test\n  needs: [build]\n  script: [make test]\n"

const treeGlyphs = "" +
	"┌─ build ───┐   ┌─ test ────┐\n" +
	"│ ○ compile │──▶│ ○ unit    │\n" +
	"└───────────┘   └───────────┘\n"

const treeLetters = "" +
	"+- build ----------+   +- test -----------+\n" +
	"| WAIT     compile |-->| WAIT     unit    |\n" +
	"+------------------+   +------------------+\n"

func treeArgs(dir string, extra ...string) []string {
	args := append([]string{"tree", "-C", dir}, listProfile...)

	return append(args, extra...)
}

func treeDir(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := testfs.TempDir(t)
	writeTree(t, dir, files)

	return dir
}

// The tree, one empty line, then the checklist of report.Plain; section titles are its first line
func splitTreeOutput(t *testing.T, stdout, tree string) string {
	t.Helper()

	rest, ok := strings.CutPrefix(stdout, tree+"\n")
	if !ok {
		t.Fatalf("stdout does not open with the tree and an empty line;\nwant prefix:\n%s\ngot:\n%s", tree, stdout)
	}
	if !strings.HasPrefix(rest, "Configuration\n") {
		t.Errorf("after the tree stdout reads %q, want the checklist opening with its group B section", rest[:min(len(rest), 40)])
	}

	return rest
}

func checkTreeChecklist(t *testing.T, checklist string) {
	t.Helper()

	if !strings.Contains(checklist, "\nRunnable\n") {
		t.Errorf("the checklist has no group E section:\n%s", checklist)
	}
	for _, id := range []string{"cfg.yaml", "job.excluded", "job.needs.excluded", "pipe.empty"} {
		if !strings.Contains(checklist, " "+id+" ") {
			t.Errorf("the checklist has no line for %s:\n%s", id, checklist)
		}
	}
	for _, id := range []string{"env.git", "job.tags", "var.undefined"} {
		if strings.Contains(checklist, " "+id+" ") {
			t.Errorf("the checklist has a line for %s; tree runs group B and three checks of group E (SPEC §4.6):\n%s", id, checklist)
		}
	}
}

func TestTreePlainPrintsTheTreeThenTheChecklist(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, treeArgs(dir, "--output", "plain"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}
	checkTreeChecklist(t, splitTreeOutput(t, got.stdout, treeGlyphs))
	for name, out := range map[string]string{"stdout": got.stdout, "stderr": got.stderr} {
		if strings.ContainsRune(out, 0x1b) {
			t.Errorf("%s holds an escape byte; plain output carries no ANSI (ADR-0221):\n%q", name, out)
		}
	}

	again := runCLI(t, treeArgs(dir, "--output", "plain"))
	if diff := cmp.Diff(got.stdout, again.stdout); diff != "" {
		t.Errorf("two runs over the same input differ (-first +second):\n%s", diff)
	}
}

func checkTreeLetters(t *testing.T, got cliRun) {
	t.Helper()

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}
	checkTreeChecklist(t, splitTreeOutput(t, got.stdout, treeLetters))
	for name, out := range map[string]string{"stdout": got.stdout, "stderr": got.stderr} {
		for i := range len(out) {
			if out[i] >= utf8.RuneSelf || out[i] == 0x1b {
				t.Errorf("%s holds byte %#x at offset %d; under NO_COLOR the whole output is plain ASCII (ADR-0221)", name, out[i], i)

				break
			}
		}
	}
}

func TestTreePlainUnderNoColorFlagIsLetters(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	checkTreeLetters(t, runCLI(t, treeArgs(dir, "--output", "plain", "--no-color")))
}

// Not parallel: NO_COLOR is read from the process environment
func TestTreePlainUnderNoColorEnvironmentIsLetters(t *testing.T) {
	t.Setenv("NO_COLOR", "1")

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	checkTreeLetters(t, runCLI(t, treeArgs(dir, "--output", "plain")))
}

func TestTreePlainDrawsNoTreeWithoutAComposition(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		config string
		code   int
		tree   bool
	}{
		{
			name:   "control: a pipeline that resolves",
			why:    "the same command over a composition draws the tree, so its absence below is the effect of the input",
			config: treeConfig,
			code:   0,
			tree:   true,
		},
		{
			name:   "workflow:rules create no pipeline",
			why:    "pipeline_resolved says created false: there is no tree to draw, pipe.empty fails at block",
			config: notCreatedConfig,
			code:   4,
		},
		{
			name:   "a need on an excluded job",
			why:    "an error of the resolve: no pipeline_resolved, the checks still run, code 2 outranks 4",
			config: treeNeedsExcludedConfig,
			code:   2,
		},
		{
			name:   "a configuration that does not parse",
			why:    "an error of the resolve at phase 1: the checklist of group B still prints",
			config: brokenConfig,
			code:   2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.config})
			got := runCLI(t, treeArgs(dir, "--output", "plain"))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if !tc.tree {
				if !strings.HasPrefix(got.stdout, "Configuration\n") {
					t.Errorf("why: %s\nstdout opens with %q, want the checklist and no tree before it", tc.why, got.stdout[:min(len(got.stdout), 80)])
				}
				if strings.ContainsAny(got.stdout, "┌└") {
					t.Errorf("why: %s\nstdout holds a frame of the tree:\n%s", tc.why, got.stdout)
				}

				return
			}
			splitTreeOutput(t, got.stdout, treeGlyphs)
		})
	}
}

const treeExcludedConfig = "build:\n  stage: build\n  script: [make]\nnightly:\n  stage: test\n  script: [make soak]\n  rules:\n    - when: never\n"

func checkResultOf(t *testing.T, stream, id string) (status, reason string) {
	t.Helper()

	found := 0
	for _, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Reason string `json:"reason"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if ev.Event == "check_result" && ev.Data.ID == id {
			found++
			status, reason = ev.Data.Status, ev.Data.Reason
		}
	}
	if found != 1 {
		t.Fatalf("the stream holds %d check_result events for %s, want 1:\n%s", found, id, stream)
	}

	return status, reason
}

func TestTreeHonoursChecksSkip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		configYml  string
		extra      []string
		wantStatus string
		wantReason string
	}{
		{name: "control: no .glci/config.yml", wantStatus: "fail", wantReason: ""},
		{name: "checks.skip names job.excluded", configYml: "checks:\n  skip: [job.excluded]\n", wantStatus: "skip", wantReason: "user_skipped"},
		{name: "--skip-checks names job.excluded", extra: []string{"--skip-checks", "job.excluded"}, wantStatus: "skip", wantReason: "user_skipped"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": treeExcludedConfig}
			if tc.configYml != "" {
				files[".glci/config.yml"] = tc.configYml
			}
			dir := treeDir(t, files)
			got := runCLI(t, treeArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			status, reason := checkResultOf(t, got.stdout, "job.excluded")
			if status != tc.wantStatus || reason != tc.wantReason {
				t.Errorf("job.excluded = %s/%q, want %s/%q", status, reason, tc.wantStatus, tc.wantReason)
			}
		})
	}
}

func TestTreeRefusesTheCheckFlagsItDoesNotHonour(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		extra  []string
		stderr string
	}{
		{name: "--recheck", extra: []string{"--recheck"}, stderr: "glci: flag --recheck is not implemented in this release\n"},
		{name: "the TUI", extra: []string{"--output", "tui"}, stderr: "glci: --output \"tui\" is not implemented in this release\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			got := runCLI(t, treeArgs(dir, tt.extra...))

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3", got.code)
			}
			if got.stderr != tt.stderr {
				t.Errorf("stderr = %q, want %q", got.stderr, tt.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing; the run never started", got.stdout)
			}
		})
	}
}

const treeUnknownKeyConfig = "stages: [build, test]\ncompile:\n  stage: build\n  script: [make]\n  zzz_unknown: kept\nunit:\n  stage: test\n  script: [make test]\n"

func TestTreeExitCodeFollowsTheFailOnThreshold(t *testing.T) {
	t.Parallel()

	bom := string([]byte{0xEF, 0xBB, 0xBF})
	tests := []struct {
		name      string
		why       string
		config    string
		configYml string
		extra     []string
		premise   map[string]string
		code      int
	}{
		{
			name:    "control: a clean pipeline under warn",
			why:     "nothing fails or warns, so warn has nothing to count",
			config:  treeConfig,
			extra:   []string{"--fail-on", "warn"},
			premise: map[string]string{"cfg.schema": "pass", "cfg.bom": "pass", "pipe.empty": "pass"},
			code:    0,
		},
		{
			name:    "a block failure under block",
			why:     "SPEC §4.3: code 4 on Fail with Severity=Block",
			config:  notCreatedConfig,
			premise: map[string]string{"pipe.empty": "fail"},
			code:    4,
		},
		{
			name:    "a block failure under warn",
			why:     "SPEC §4.3: warn adds to block, it does not replace it",
			config:  notCreatedConfig,
			extra:   []string{"--fail-on", "warn"},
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
		{
			name:    "a warn failure under block",
			why:     "SPEC §4.3: under block a Warn prints and leaves the code alone",
			config:  bom + treeConfig,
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
			name:    "a warn status of a block check under block",
			why:     "cfg.schema reports Warn under --allow-unknown-keys; only Fail crosses block (tail 164)",
			config:  treeUnknownKeyConfig,
			extra:   []string{"--allow-unknown-keys"},
			premise: map[string]string{"cfg.schema": "warn"},
			code:    0,
		},
		{
			name:    "a warn status of a block check under warn",
			why:     "SPEC §4.3: under warn any Warn gives code 4, the status of a block check included (tail 164)",
			config:  treeUnknownKeyConfig,
			extra:   []string{"--allow-unknown-keys", "--fail-on", "warn"},
			premise: map[string]string{"cfg.schema": "warn"},
			code:    4,
		},
		{
			name:    "an explicit --fail-on block",
			why:     "the flag set to its default behaves as the default",
			config:  treeUnknownKeyConfig,
			extra:   []string{"--allow-unknown-keys", "--fail-on", "block"},
			premise: map[string]string{"cfg.schema": "warn"},
			code:    0,
		},
		{
			name:      "checks.fail_on warn without the flag",
			why:       "SPEC §6.1: checks.fail_on is the default of --fail-on (tail 287)",
			config:    treeUnknownKeyConfig,
			configYml: "checks:\n  fail_on: warn\n",
			extra:     []string{"--allow-unknown-keys"},
			premise:   map[string]string{"cfg.schema": "warn"},
			code:      4,
		},
		{
			name:      "--fail-on block over checks.fail_on warn",
			why:       "an explicit flag outranks the configuration",
			config:    treeUnknownKeyConfig,
			configYml: "checks:\n  fail_on: warn\n",
			extra:     []string{"--allow-unknown-keys", "--fail-on", "block"},
			premise:   map[string]string{"cfg.schema": "warn"},
			code:      0,
		},
		{
			name:      "--fail-on warn over checks.fail_on block",
			why:       "the flag outranks the configuration towards warn as well",
			config:    treeUnknownKeyConfig,
			configYml: "checks:\n  fail_on: block\n",
			extra:     []string{"--allow-unknown-keys", "--fail-on", "warn"},
			premise:   map[string]string{"cfg.schema": "warn"},
			code:      4,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": tc.config}
			if tc.configYml != "" {
				files[".glci/config.yml"] = tc.configYml
			}
			dir := treeDir(t, files)
			got := runCLI(t, treeArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))

			for id, want := range tc.premise {
				if status, _ := checkResultOf(t, got.stdout, id); status != want {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: %s = %s, want %s", tc.why, id, status, want)
				}
			}
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if _, exit := lintStream(t, got.stdout); exit != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, exit, tc.code)
			}
		})
	}
}

func TestTreeRefusesAnUnknownFailOn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		extra  []string
		stderr string
	}{
		{
			name:   "garbage",
			extra:  []string{"--fail-on", "bogus"},
			stderr: "glci: unknown value \"bogus\" for --fail-on, expected one of block, warn\n",
		},
		{
			name:   "an explicit empty value",
			extra:  []string{"--fail-on="},
			stderr: "glci: unknown value \"\" for --fail-on, expected one of block, warn\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			got := runCLI(t, treeArgs(dir, tc.extra...))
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

func TestTreeJSONStreamCarriesNoTree(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	got := runCLI(t, treeArgs(dir, "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, `"event":"pipeline_resolved"`) {
		t.Fatalf("the stream holds no pipeline_resolved, so the absence of a drawing proves nothing:\n%s", got.stdout)
	}
	for i, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		if !json.Valid([]byte(line)) {
			t.Errorf("stdout line %d is not JSON: %q; the drawing belongs to --output plain", i+1, line)
		}
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want nothing", got.stderr)
	}
}

const treeAllExcludedConfig = "build:\n  stage: build\n  script: [make]\n  rules:\n    - when: never\n"

const treeAllExcludedGlyphs = "" +
	"┌─ build ─┐\n" +
	"│ ⊘ build │\n" +
	"└─────────┘\n"

func TestTreePlainDrawsTheExcludedJobsOfACreatedPipeline(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeAllExcludedConfig})
	got := runCLI(t, treeArgs(dir, "--output", "plain"))
	if got.code != 4 {
		t.Errorf("exit code = %d, want 4: every job is excluded, pipe.empty fails at block\nstderr: %s", got.code, got.stderr)
	}
	checkTreeChecklist(t, splitTreeOutput(t, got.stdout, treeAllExcludedGlyphs))
}
