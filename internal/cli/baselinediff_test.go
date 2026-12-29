package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	cleanAgainstFile    = `no differences from baseline "baseline.json"`
	templateBaselineRel = "ci-baseline.json"
)

var gitProfile = []string{"--source", "push", "--ref", "main"}

func baselineDiffArgs(dir, v string, extra ...string) []string {
	return append([]string{"diff", "-C", dir, "--baseline=" + v}, extra...)
}

func writeBaselineWith(t *testing.T, dir string, flags ...string) {
	t.Helper()

	args := append([]string{"baseline", "write", "-C", dir, "--gitlab-version=" + pinnedVersion}, flags...)
	if got := runCLI(t, args); got.code != 0 {
		t.Fatalf("the fixture does not hold its premise: %v exits %d, want 0\nstdout: %s\nstderr: %s", args, got.code, got.stdout, got.stderr)
	}
}

func needGit(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); --baseline REF asks the real git, and the case is obligatory in CI, where git is installed", err)
	}
}

func commitAll(t *testing.T, dir, message string) {
	t.Helper()

	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", message)
}

func streamShape(t *testing.T, stream string) (types []string, command string) {
	t.Helper()

	types = []string{}
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		types = append(types, env.Event)
		if env.Event != "run_started" {
			continue
		}
		var started struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(env.Data, &started); err != nil {
			t.Fatalf("line %d: run_started: %v\n%s", i+1, err, line)
		}
		command = started.Command
	}

	return types, command
}

func hasLine(text, want string) bool {
	return slices.Contains(strings.Split(text, "\n"), want)
}

func renamedPair(shown string) diffEvent {
	ev := bothPair([]diffItem{{Job: "compile", Field: "job"}}, []diffItem{{Job: "build", Field: "job"}}, nil)
	ev.Baseline = shown

	return ev
}

var renamedLines = []string{`  + job "compile"`, `  - job "build"`}

func renamedConfig() string {
	return strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1)
}

func assertBaselineDiffRun(t *testing.T, why string, got cliRun, want []diffEvent) {
	t.Helper()

	if got.code != 0 {
		t.Errorf("why: %s\nexit code = %d, want 0: a difference is the result of diff, not a failure\nstderr: %s", why, got.code, got.stderr)
	}
	s := summarise(t, got.stdout)
	if diff := cmp.Diff(want, s.diffs); diff != "" {
		t.Errorf("why: %s\nbaseline_diff (-want +got):\n%s", why, diff)
	}
	if s.exitCode != 0 {
		t.Errorf("why: %s\npipeline_finished exit_code = %d, want 0", why, s.exitCode)
	}
	if n, ok := s.counters["baseline_diffs"]; !ok || n != int64(len(want)) {
		t.Errorf("why: %s\npipeline_finished baseline_diffs = %d (present %v), want %d, present at zero too\ncounters: %v", why, n, ok, len(want), s.counters)
	}
	types, command := streamShape(t, got.stdout)
	if command != "diff" {
		t.Errorf("why: %s\nrun_started command = %q, want %q", why, command, "diff")
	}
	if slices.Contains(types, "profile_diff") {
		t.Errorf("why: %s\nthe stream carries profile_diff, which belongs to diff A B only\n%s", why, got.stdout)
	}
}

func TestDiffBaselineAgainstAFileComparesAsBaselineCheck(t *testing.T) {
	t.Parallel()

	const webProfileConfig = "profiles:\n  web:\n    source: web\n    ref: main\n"
	tests := []struct {
		name   string
		why    string
		files  map[string]string
		record []string
		run    []string
		change map[string]string
		diffs  []diffEvent
		lines  []string
	}{
		{
			name: "no change", why: "ADR-0255 D5: no baseline_diff prints the one line without differences",
			files: map[string]string{".gitlab-ci.yml": okConfig}, record: listProfile, run: listProfile,
			diffs: []diffEvent{}, lines: []string{},
		},
		{
			name: "a job added", why: "SPEC §4.5: + job, on the side of the run",
			files: map[string]string{".gitlab-ci.yml": okConfig}, record: listProfile, run: listProfile,
			change: map[string]string{".gitlab-ci.yml": okConfig + "lint:\n  stage: test\n  script: [make lint]\n"},
			diffs:  []diffEvent{bothPair([]diffItem{{Job: "lint", Field: "job"}}, nil, nil)},
			lines:  []string{`  + job "lint"`},
		},
		{
			name: "a need removed", why: "ADR-0015: a lost needs edge is valid and still the regression diff exists to show",
			files: map[string]string{".gitlab-ci.yml": needsConfig}, record: listProfile, run: listProfile,
			change: map[string]string{".gitlab-ci.yml": strings.Replace(needsConfig, "  needs:\n    - job: build\n      optional: true\n", "", 1)},
			diffs: []diffEvent{bothPair(nil, []diffItem{{Job: "deploy", Field: "needs", Value: "build"}},
				[]diffChange{{Job: "deploy", Field: "scheduling_type", From: "dag", To: "stage"}})},
			lines: []string{`  - needs "build" of "deploy"`, `  ~ job "deploy": scheduling_type dag -> stage`},
		},
		{
			name: "no pair in common", why: "ADR-0255 D4: an empty intersection is 0 for diff, where baseline check gives 6",
			files: map[string]string{".gitlab-ci.yml": okConfig}, record: listProfile,
			run: []string{"--no-git", "--source", "merge_request_event", "--ref", "main"},
			diffs: []diffEvent{
				onlyPair(nil, "src=merge_request_event,ref=main", "run_only"),
				onlyPair(nil, pushProfile, "baseline_only"),
			},
			lines: []string{},
		},
		{
			name: "a named profile", why: "ADR-0255 D1: --profile selects the pair as in baseline check",
			files:  map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": webProfileConfig},
			record: []string{"--no-git", "--profile", "web"}, run: []string{"--no-git", "--profile", "web"},
			diffs: []diffEvent{}, lines: []string{},
		},
		{
			name: "fixtures", why: "ADR-0255 D1: --fixtures keys the pairs as in baseline check",
			files:  map[string]string{"fx/a.yml": okConfig, "fx/b.yml": okConfig},
			record: append(slices.Clone(listProfile), "--fixtures", "fx/*.yml"), run: append(slices.Clone(listProfile), "--fixtures", "fx/*.yml"),
			change: map[string]string{"fx/a.yml": renamedConfig()},
			diffs: func() []diffEvent {
				ev := renamedPair(baselineFile)
				ev.Fixture = fixturePath("fx/a.yml")

				return []diffEvent{ev}
			}(),
			lines: renamedLines,
		},
		{
			name: "a fixture naming a profile under the set",
			why: "ADR-0257 D3, ADR-0256 D2: fx/b.yml names web and is the pair (fx/b.yml, web) alone; " +
				"crossed with the set, it would differ under default too",
			files: map[string]string{
				"fx/a.yml": okConfig, "fx/b.yml": okConfig,
				".glci/config.yml": webProfileConfig + "template:\n  fixtures:\n    - path: fx/a.yml\n    - path: fx/b.yml\n      profile: web\n",
			},
			record: []string{"--no-git"}, run: []string{"--no-git"},
			change: map[string]string{"fx/b.yml": renamedConfig()},
			diffs: func() []diffEvent {
				ev := renamedPair(baselineFile)
				ev.Fixture, ev.Profile = fixturePath("fx/b.yml"), "web"

				return []diffEvent{ev}
			}(),
			lines: renamedLines,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "diff", 0)
			dir := treeDir(t, tc.files)
			writeBaselineWith(t, dir, append(slices.Clone(tc.record), "--to", baselineFile)...)
			writeTree(t, dir, tc.change)

			control := runCLI(t, append([]string{"baseline", "check", "-C", dir, "--gitlab-version=" + pinnedVersion, "--from", baselineFile, "--output", "json"}, tc.run...))
			if diff := cmp.Diff(tc.diffs, summarise(t, control.stdout).diffs); diff != "" {
				t.Fatalf("why: %s\nthe fixture does not hold its premise: baseline check finds other differences (-want +got):\n%s", tc.why, diff)
			}

			got := runCLI(t, baselineDiffArgs(dir, baselineFile, append(slices.Clone(tc.run), "--output", "json")...))
			assertBaselineDiffRun(t, tc.why, got, tc.diffs)
			controlTypes, _ := streamShape(t, control.stdout)
			gotTypes, _ := streamShape(t, got.stdout)
			if diff := cmp.Diff(controlTypes, gotTypes); diff != "" {
				t.Errorf("why: %s\nADR-0255 D6: the events of diff --baseline against those of baseline check (-check +diff):\n%s", tc.why, diff)
			}

			first := runCLI(t, baselineDiffArgs(dir, baselineFile, tc.run...))
			if first.code != 0 {
				t.Errorf("why: %s\nplain: exit code = %d, want 0\nstderr: %s", tc.why, first.code, first.stderr)
			}
			if diff := cmp.Diff(tc.lines, diffLines(first.stdout)); diff != "" {
				t.Errorf("why: %s\nplain: lines of the difference (-want +got):\n%s\n%s", tc.why, diff, first.stdout)
			}
			if clean := hasLine(first.stdout, cleanAgainstFile); clean != (len(tc.diffs) == 0) {
				t.Errorf("why: %s\nplain: the line %q present = %v, want %v with %d baseline_diff\n%s", tc.why, cleanAgainstFile, clean, len(tc.diffs) == 0, len(tc.diffs), first.stdout)
			}
			second := runCLI(t, baselineDiffArgs(dir, baselineFile, tc.run...))
			if diff := cmp.Diff(first.stdout, second.stdout); diff != "" {
				t.Errorf("why: %s\nplain: two runs differ (-first +second):\n%s", tc.why, diff)
			}
		})
	}
}

func TestDiffBaselineRefusesABrokenFile(t *testing.T) {
	t.Parallel()

	ci := map[string]string{".gitlab-ci.yml": okConfig}
	run := func(v string) func(string) []string {
		return func(dir string) []string {
			return baselineDiffArgs(dir, v, append(slices.Clone(listProfile), "--output", "json")...)
		}
	}
	tests := []refusal{
		{
			name: "not JSON", why: "ADR-0255 D4: a baseline that does not decode is a broken input, code 2, as in baseline check",
			command: "diff", files: ci, record: true, baseline: func(recorded string) string { return recorded[:len(recorded)/2] },
			args: run(baselineFile), code: 2,
			messages: []string{"not a glci baseline: not JSON: "}, messageHas: "not a glci baseline: not JSON: ",
		},
		{
			name: "another schema and another kind", why: "SPEC §4.5: schema glci.v1, kind baseline; every problem is an error event",
			command: "diff", files: ci, record: true,
			baseline: func(recorded string) string {
				return strings.NewReplacer(`"schema": "glci.v1"`, `"schema": "glci.v2"`, `"kind": "baseline"`, `"kind": "zzz-report"`).Replace(recorded)
			},
			args: run(baselineFile), code: 2,
			messages: []string{
				`not a glci baseline: schema is "glci.v2", want "glci.v1"`,
				`not a glci baseline: kind is "zzz-report", want "baseline"`,
			},
		},
		{
			name: "a pair recorded twice", why: "SPEC §4.5: one entry per pair of fixture and profile",
			command: "diff", files: ci, record: true, baseline: duplicateEntries,
			args: run(baselineFile), code: 2,
			messages: []string{`not a glci baseline: entries[1]: fixture null and profile "src=push,ref=main" are recorded twice`},
		},
		{
			name: "a directory", why: "ADR-0255 D2: a path that exists is a PATH, and a directory is the read error of baseline check, code 3",
			command: "diff", files: map[string]string{".gitlab-ci.yml": okConfig, "zzz-dir/a.txt": "zzz\n"},
			args: run("zzz-dir"), code: 3,
			messages: []string{"cannot read the baseline: "}, messageHas: "cannot read the baseline: ",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runRefusal(t, tc)
		})
	}
}

func TestDiffBaselineResolveErrorEndsAsBaselineCheck(t *testing.T) {
	t.Parallel()

	checkAllowed(t, "diff", 2)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
	recordBaseline(t, dir)
	writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), brokenConfig)

	control := runCLI(t, baselineArgs("check", dir, "--from", baselineFile, "--output", "json"))
	if control.code != 2 {
		t.Fatalf("the fixture does not hold its premise: baseline check exits %d, want 2\nstderr: %s", control.code, control.stderr)
	}
	got := runCLI(t, baselineDiffArgs(dir, baselineFile, append(slices.Clone(listProfile), "--output", "json")...))
	if got.code != 2 {
		t.Errorf("ADR-0255 D4: a resolve error is code 2, as in baseline check; exit code = %d\nstderr: %s", got.code, got.stderr)
	}
	s := summarise(t, got.stdout)
	if s.exitCode != 2 {
		t.Errorf("pipeline_finished exit_code = %d, want 2", s.exitCode)
	}
	if !slices.ContainsFunc(s.messages, func(m string) bool { return strings.Contains(m, "YAML syntax error") }) {
		t.Errorf("no error event names the YAML syntax error; messages: %q", s.messages)
	}
	if diff := cmp.Diff(summarise(t, control.stdout).diffs, s.diffs); diff != "" {
		t.Errorf("ADR-0255 D4: baseline_diff of diff --baseline against baseline check (-check +diff):\n%s", diff)
	}
}

func TestDiffBaselineAgainstARevision(t *testing.T) {
	t.Parallel()

	needGit(t)
	checkAllowed(t, "diff", 0)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": templateBaselineConfig})
	gitInit(t, dir)
	writeBaselineWith(t, dir, gitProfile...)
	commitAll(t, dir, "first")
	writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), renamedConfig())
	writeBaselineWith(t, dir, gitProfile...)

	control := runCLI(t, append([]string{"baseline", "check", "-C", dir, "--gitlab-version=" + pinnedVersion, "--output", "json"}, gitProfile...))
	if s := summarise(t, control.stdout); control.code != 0 || len(s.diffs) != 0 {
		t.Fatalf("the fixture does not hold its premise: the baseline of the work tree matches the run; baseline check exits %d with %v", control.code, s.diffs)
	}

	for _, v := range []string{"HEAD", "main"} {
		why := "ADR-0255 D3: " + v + " is a revision, the file is template.baseline in it, not in the work tree"
		got := runCLI(t, baselineDiffArgs(dir, v, append(slices.Clone(gitProfile), "--output", "json")...))
		assertBaselineDiffRun(t, why, got, []diffEvent{renamedPair(v + ":" + templateBaselineRel)})
		plain := runCLI(t, baselineDiffArgs(dir, v, gitProfile...))
		if diff := cmp.Diff(renamedLines, diffLines(plain.stdout)); diff != "" {
			t.Errorf("why: %s\nplain: lines of the difference (-want +got):\n%s\n%s", why, diff, plain.stdout)
		}
	}

	writeBaselineWith(t, dir, append(slices.Clone(gitProfile), "--to", "main")...)
	path := runCLI(t, baselineDiffArgs(dir, "main", gitProfile...))
	if path.code != 0 || !hasLine(path.stdout, `no differences from baseline "main"`) || len(diffLines(path.stdout)) != 0 {
		t.Errorf("ADR-0255 D2: a file named main beats the branch main; exit code %d, want 0 and the line %q\nstdout: %s\nstderr: %s", path.code, `no differences from baseline "main"`, path.stdout, path.stderr)
	}
	if err := os.Remove(filepath.Join(dir, "main")); err != nil {
		t.Fatal(err)
	}

	commitAll(t, dir, "second")
	head := runCLI(t, baselineDiffArgs(dir, "HEAD", gitProfile...))
	if want := `no differences from baseline "HEAD:ci-baseline.json"`; head.code != 0 || !hasLine(head.stdout, want) || len(diffLines(head.stdout)) != 0 {
		t.Errorf("ADR-0255 D5: the revision that holds the current composition; exit code %d, want 0 and the line %q\nstdout: %s\nstderr: %s", head.code, want, head.stdout, head.stderr)
	}
	parent := runCLI(t, baselineDiffArgs(dir, "HEAD~1", append(slices.Clone(gitProfile), "--output", "json")...))
	assertBaselineDiffRun(t, "ADR-0255 D3: any expression git resolves to a commit", parent, []diffEvent{renamedPair("HEAD~1:" + templateBaselineRel)})
}

func TestDiffBaselineRevisionRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		why        string
		alter      func(recorded string) string
		code       int
		messages   []string
		messageHas string
	}{
		{
			name: "the file is not in the revision", why: "ADR-0255 D3: template.baseline names a path the revision does not hold, code 3",
			code:     3,
			messages: []string{`cannot read the baseline: revision "HEAD" has no file "ci-baseline.json"`},
		},
		{
			name: "not JSON in the revision", why: "ADR-0255 D3: a broken file in the revision is code 2",
			alter: func(recorded string) string { return recorded[:len(recorded)/2] }, code: 2,
			messages: []string{"not a glci baseline: not JSON: "}, messageHas: "not a glci baseline: not JSON: ",
		},
		{
			name: "a pair recorded twice in the revision", why: "ADR-0255 D3: duplicate pairs in the revision are code 2",
			alter: duplicateEntries, code: 2,
			messages: []string{`not a glci baseline: entries[1]: fixture null and profile "src=push,ref=main" are recorded twice`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			needGit(t)
			checkAllowed(t, "diff", tc.code)
			dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": templateBaselineConfig})
			gitInit(t, dir)
			if tc.alter != nil {
				writeBaselineWith(t, dir, gitProfile...)
				file := filepath.Join(dir, templateBaselineRel)
				recorded := readFileText(t, file)
				broken := tc.alter(recorded)
				if broken == recorded || strings.HasPrefix(broken, "zzz: ") {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: the recorded baseline was not altered (%.80s)", tc.why, broken)
				}
				writeFile(t, file, broken)
			}
			commitAll(t, dir, "first")
			writeBaselineWith(t, dir, gitProfile...)

			control := runCLI(t, baselineDiffArgs(dir, templateBaselineRel, gitProfile...))
			if control.code != 0 || !hasLine(control.stdout, `no differences from baseline "ci-baseline.json"`) {
				t.Fatalf("why: %s\nthe fixture does not hold its premise: the work tree holds a sound baseline; diff --baseline %s exits %d\nstdout: %s\nstderr: %s", tc.why, templateBaselineRel, control.code, control.stdout, control.stderr)
			}

			got := runCLI(t, baselineDiffArgs(dir, "HEAD", append(slices.Clone(gitProfile), "--output", "json")...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstdout: %s\nstderr: %s", tc.why, got.code, tc.code, got.stdout, got.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, `"baseline_diff"`) {
				t.Errorf("why: %s\nbaseline_diff next to a refused baseline, want none\n%s", tc.why, got.stdout)
			}
			if tc.messages == nil {
				return
			}
			s := summarise(t, got.stdout)
			messages := slices.Clone(s.messages)
			for i, m := range messages {
				if tc.messageHas != "" && strings.Contains(m, tc.messageHas) {
					messages[i] = tc.messageHas
				}
			}
			if diff := cmp.Diff(tc.messages, messages); diff != "" {
				t.Errorf("why: %s\nmessages of the error events (-want +got):\n%s", tc.why, diff)
			}
			if s.exitCode != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, s.exitCode, tc.code)
			}
		})
	}
}

func TestDiffBaselineRevisionNeedsTemplateBaseline(t *testing.T) {
	t.Parallel()

	needGit(t)
	checkAllowed(t, "diff", 3)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig})
	gitInit(t, dir)
	writeBaselineWith(t, dir, append(slices.Clone(gitProfile), "--to", baselineFile)...)
	commitAll(t, dir, "first")

	assertStderrRefusal(t, "ADR-0255 D3: the file in the revision has no name", baselineDiffArgs(dir, "HEAD", gitProfile...),
		"glci: --baseline REF needs template.baseline in .glci/config.yml to name the file in the revision\n")
}

func assertStderrRefusal(t *testing.T, why string, args []string, stderr string) {
	t.Helper()

	for _, output := range []string{"plain", "json"} {
		got := runCLI(t, append(slices.Clone(args), "--output", output))
		if got.code != 3 {
			t.Errorf("why: %s\n%s: exit code = %d, want 3\nstdout: %s\nstderr: %s", why, output, got.code, got.stdout, got.stderr)
		}
		if got.stderr != stderr || got.stdout != "" {
			t.Errorf("why: %s\n%s: stderr = %q, want %q; stdout = %q, want nothing: the refusal comes before the run", why, output, got.stderr, stderr, got.stdout)
		}
	}
}

func TestDiffBaselineNoGitReadsOnlyFiles(t *testing.T) {
	t.Parallel()

	needGit(t)
	checkAllowed(t, "diff", 0)
	checkAllowed(t, "diff", 3)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": templateBaselineConfig})
	gitInit(t, dir)
	writeBaselineWith(t, dir, gitProfile...)
	commitAll(t, dir, "first")

	control := runCLI(t, baselineDiffArgs(dir, "HEAD", gitProfile...))
	if want := `no differences from baseline "HEAD:ci-baseline.json"`; control.code != 0 || !hasLine(control.stdout, want) {
		t.Fatalf("the fixture does not hold its premise: without --no-git HEAD is read; exit code %d, want 0 and the line %q\nstdout: %s\nstderr: %s", control.code, want, control.stdout, control.stderr)
	}

	noGit := append(slices.Clone(gitProfile), "--no-git")
	assertStderrRefusal(t, "ADR-0255 D7: --no-git reads no revision, even one git would resolve", baselineDiffArgs(dir, "HEAD", noGit...),
		"glci: --baseline \"HEAD\": no such file; --no-git leaves revisions unread\n")

	path := runCLI(t, baselineDiffArgs(dir, templateBaselineRel, noGit...))
	if want := `no differences from baseline "ci-baseline.json"`; path.code != 0 || !hasLine(path.stdout, want) {
		t.Errorf("ADR-0255 D7: --no-git leaves a PATH as it is; exit code %d, want 0 and the line %q\nstdout: %s\nstderr: %s", path.code, want, path.stdout, path.stderr)
	}
}

func TestDiffBaselineNamesNeitherFileNorRevision(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		git     bool
		flags   []string
		v       string
		stderr  string
		gitTail bool
	}{
		{name: "outside a repository", why: "ADR-0255 D2: no file and no git to resolve a revision; the reason of git follows as (git: <reason>), its text is git's", v: "HEAD", gitTail: true, stderr: "glci: --baseline \"HEAD\": no such file and no such git revision\n"},
		{name: "an unknown name in a repository", why: "ADR-0255 D2: git rev-parse resolves nothing", git: true, v: "zzz-nowhere", stderr: "glci: --baseline \"zzz-nowhere\": no such file and no such git revision\n"},
		{name: "a value that starts with a dash", why: "ADR-0255 D2: a value shaped as an option never reaches git", git: true, v: "-zzz", stderr: "glci: --baseline \"-zzz\": no such file and no such git revision\n"},
		{name: "a tree, not a commit", why: "ADR-0255 D2: the revision must peel to a commit", git: true, v: "HEAD^{tree}", stderr: "glci: --baseline \"HEAD^{tree}\": no such file and no such git revision\n"},
		{name: "--no-git outside a repository", why: "ADR-0255 D7: under --no-git a value that is no file names no revision either", flags: []string{"--no-git"}, v: "zzz-nowhere", stderr: "glci: --baseline \"zzz-nowhere\": no such file; --no-git leaves revisions unread\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "diff", 3)
			dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": templateBaselineConfig})
			if tc.git {
				needGit(t)
				gitInit(t, dir)
				writeBaselineWith(t, dir, gitProfile...)
				commitAll(t, dir, "first")
			}

			args := baselineDiffArgs(dir, tc.v, append(slices.Clone(gitProfile), tc.flags...)...)
			if !tc.gitTail {
				assertStderrRefusal(t, tc.why, args, tc.stderr)

				return
			}
			for _, output := range []string{"plain", "json"} {
				got := runCLI(t, append(slices.Clone(args), "--output", output))
				if got.code != 3 || got.stdout != "" {
					t.Errorf("why: %s\n%s: exit code = %d, want 3; stdout = %q, want nothing", tc.why, output, got.code, got.stdout)
				}
				if trimmed, ok := withoutGitTail(got.stderr); !ok || trimmed != tc.stderr {
					t.Errorf("why: %s\n%s: stderr = %q, want %q with (git: <reason>) before the newline", tc.why, output, got.stderr, tc.stderr)
				}
			}
		})
	}
}

func withoutGitTail(stderr string) (string, bool) {
	head, reason, found := strings.Cut(stderr, " (git: ")
	reason, closed := strings.CutSuffix(reason, ")\n")
	if !found || !closed || reason == "" || strings.Contains(reason, "\n") {
		return stderr, false
	}

	return head + "\n", true
}
