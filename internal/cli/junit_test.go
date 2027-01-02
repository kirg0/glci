package cli_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/testfs"
)

const junitRefusal = "glci: flag --junit is not implemented in this release\n"

type junitDoc struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Tests    string       `xml:"tests,attr"`
	Failures string       `xml:"failures,attr"`
	Skipped  string       `xml:"skipped,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    string      `xml:"tests,attr"`
	Failures string      `xml:"failures,attr"`
	Errors   string      `xml:"errors,attr"`
	Skipped  string      `xml:"skipped,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Classname string         `xml:"classname,attr"`
	Name      string         `xml:"name,attr"`
	Failure   []junitMessage `xml:"failure"`
	Skipped   []junitMessage `xml:"skipped"`
	SystemOut []string       `xml:"system-out"`
	Error     []junitMessage `xml:"error"`
}

type junitMessage struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

type streamCheck struct {
	ID       string `json:"id"`
	Group    string `json:"group"`
	Severity string `json:"severity"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail"`
}

func streamChecks(t *testing.T, stream string) []streamCheck {
	t.Helper()

	var out []streamCheck
	for _, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if ev.Event != "check_result" {
			continue
		}
		var c streamCheck
		if err := json.Unmarshal(ev.Data, &c); err != nil {
			t.Fatalf("a check_result is not the payload of SPEC §16.1: %v\n%s", err, line)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		t.Fatalf("the stream holds no check_result:\n%s", stream)
	}

	return out
}

func readJUnit(t *testing.T, path string) (junitDoc, []byte) {
	t.Helper()

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the --junit file: %v", err)
	}
	if !bytes.HasPrefix(src, []byte(`<?xml version="1.0" encoding="UTF-8"?>`+"\n")) {
		t.Errorf("the --junit file opens with %q, want the XML declaration", src[:min(len(src), 60)])
	}
	var doc junitDoc
	if err := xml.Unmarshal(src, &doc); err != nil {
		t.Fatalf("the --junit file does not parse: %v\n%s", err, src)
	}
	if len(doc.Suites) != 1 {
		t.Fatalf("the --junit file holds %d suites, want 1:\n%s", len(doc.Suites), src)
	}
	for _, c := range doc.Suites[0].Cases {
		if len(c.Error) > 0 {
			t.Errorf("testcase %s holds an <error>; ADR-0237 D4 writes none", c.Name)
		}
	}

	return doc, src
}

func junitFailures(doc junitDoc) []string {
	out := []string{}
	for _, c := range doc.Suites[0].Cases {
		if len(c.Failure) > 0 {
			out = append(out, c.Name)
		}
	}

	return out
}

func junitCaseOf(t *testing.T, doc junitDoc, id string) junitCase {
	t.Helper()

	for _, c := range doc.Suites[0].Cases {
		if c.Name == id {
			return c
		}
	}
	t.Fatalf("the report holds no testcase %s", id)

	return junitCase{}
}

func TestTreeJUnitHoldsATestcasePerCheckOfTheRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		config string
		code   int
	}{
		{name: "a pipeline that resolves", why: "ADR-0237 D3: one testcase per check of the plan, in its order", config: treeConfig, code: 0},
		{name: "a configuration that does not parse", why: "ADR-0237 D2: the checks run on a resolve error (ADR-0224), so the report is written under code 2", config: brokenConfig, code: 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": tc.config})
			out := testfs.TempDir(t)
			stream, report := filepath.Join(out, "s.json"), filepath.Join(out, "r.xml")
			got := runCLI(t, treeArgs(dir, "--output", "plain", "--json", stream, "--junit", report))
			if got.code != tc.code {
				t.Fatalf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}

			checks := streamChecks(t, readStreamFile(t, stream))
			doc, _ := readJUnit(t, report)
			var want, have []string
			for _, c := range checks {
				want = append(want, c.Group+" "+c.ID)
			}
			for _, c := range doc.Suites[0].Cases {
				have = append(have, c.Classname+" "+c.Name)
			}
			if diff := cmp.Diff(want, have); diff != "" {
				t.Errorf("why: %s\ntestcases against the check_result events of --json (-stream +report):\n%s", tc.why, diff)
			}
			if s := doc.Suites[0]; s.Name != "glci tree" || s.Errors != "0" {
				t.Errorf("why: %s\ntestsuite name=%q errors=%q, want glci tree and 0", tc.why, s.Name, s.Errors)
			}

			for _, c := range checks {
				tcase := junitCaseOf(t, doc, c.ID)
				var wantSkip []junitMessage
				switch c.Status {
				case "skip":
					wantSkip = []junitMessage{{Message: c.Reason, Text: c.Detail}}
				case "needs_input":
					wantSkip = []junitMessage{{Message: "needs_input", Text: c.Detail}}
				}
				if diff := cmp.Diff(wantSkip, tcase.Skipped); diff != "" {
					t.Errorf("why: %s\n%s (status %s): skipped (-want +got):\n%s", tc.why, c.ID, c.Status, diff)
				}
			}
		})
	}
}

func TestTreeJUnitFailuresFollowTheFailOnThreshold(t *testing.T) {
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
		failures  []string
	}{
		{
			name: "a warn failure under block", why: "SPEC §4.3: under block a Warn leaves the code alone, so it is no JUnit failure",
			config: bom + treeConfig, premise: map[string]string{"cfg.bom": "fail"}, code: 0, failures: []string{},
		},
		{
			name: "a warn failure under warn", why: "SPEC §4.3: under warn any Warn gives code 4, and the failure follows it",
			config: bom + treeConfig, extra: []string{"--fail-on", "warn"}, premise: map[string]string{"cfg.bom": "fail"}, code: 4, failures: []string{"cfg.bom"},
		},
		{
			name: "a block failure under block", why: "SPEC §4.3: code 4 on Fail with Severity=Block",
			config: notCreatedConfig, premise: map[string]string{"pipe.empty": "fail"}, code: 4, failures: []string{"pipe.empty"},
		},
		{
			name: "an info failure under warn", why: "Severity=Info never gives code 4, nor a failure",
			config: treeExcludedConfig, extra: []string{"--fail-on", "warn"}, premise: map[string]string{"job.excluded": "fail"}, code: 0, failures: []string{},
		},
		{
			name: "a warn status of a block check under block", why: "only Fail crosses block (tail 164)",
			config: treeUnknownKeyConfig, extra: []string{"--allow-unknown-keys"}, premise: map[string]string{"cfg.schema": "warn"}, code: 0, failures: []string{},
		},
		{
			name: "checks.fail_on warn without the flag", why: "ADR-0237 D4: the effective threshold, checks.fail_on as the default of --fail-on (SPEC §6.1)",
			config: treeUnknownKeyConfig, configYml: "checks:\n  fail_on: warn\n", extra: []string{"--allow-unknown-keys"},
			premise: map[string]string{"cfg.schema": "warn"}, code: 4, failures: []string{"cfg.schema"},
		},
		{
			name: "--fail-on block over checks.fail_on warn", why: "an explicit flag outranks the configuration, in the report as in the code",
			config: treeUnknownKeyConfig, configYml: "checks:\n  fail_on: warn\n", extra: []string{"--allow-unknown-keys", "--fail-on", "block"},
			premise: map[string]string{"cfg.schema": "warn"}, code: 0, failures: []string{},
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
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := runCLI(t, treeArgs(dir, append([]string{"--output", "json", "--junit", report}, tc.extra...)...))

			for id, want := range tc.premise {
				if status, _ := checkResultOf(t, got.stdout, id); status != want {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: %s = %s, want %s", tc.why, id, status, want)
				}
			}
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			doc, src := readJUnit(t, report)
			failures := junitFailures(doc)
			if diff := cmp.Diff(tc.failures, failures); diff != "" {
				t.Errorf("why: %s\nfailures (-want +got):\n%s\n%s", tc.why, diff, src)
			}
			if (len(failures) > 0) != (got.code == 4) {
				t.Errorf("why: %s\n%d failures under exit code %d: a failure is exactly what gives code 4 (ADR-0237 D4)", tc.why, len(failures), got.code)
			}
			if doc.Failures != doc.Suites[0].Failures || doc.Suites[0].Failures != strconv.Itoa(len(failures)) {
				t.Errorf("why: %s\nfailures=%q on testsuites, %q on testsuite, want %d", tc.why, doc.Failures, doc.Suites[0].Failures, len(failures))
			}
		})
	}
}

func TestTreeJUnitFileIsOverwritten(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	report := filepath.Join(testfs.TempDir(t), "r.xml")
	const stale = "zzz-stale-content "
	writeFile(t, report, strings.Repeat(stale, 64<<10))

	if got := runCLI(t, treeArgs(dir, "--output", "plain", "--junit", report)); got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
	}
	_, src := readJUnit(t, report)
	if bytes.Contains(src, []byte(stale)) {
		t.Errorf("the --junit file kept what was there before the run (%d bytes)", len(src))
	}
}

func TestTreeJUnitThatCannotBeOpenedRefusesTheRun(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	outside := testfs.TempDir(t)
	file := filepath.ToSlash(outside) + "/missing/r.xml"

	got := runCLI(t, treeArgs(dir, "--output", "json", "--junit", file))

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3 (ADR-0237 D2)", got.code)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing: no event goes out before the report opens", got.stdout)
	}
	prefix := `glci: cannot write the JUnit report to "` + file + `": `
	reason, found := strings.CutPrefix(got.stderr, prefix)
	if !found {
		t.Fatalf("stderr = %q, want it to open with %q", got.stderr, prefix)
	}
	if body, ok := strings.CutSuffix(reason, "\n"); !ok || body == "" || strings.Contains(body, "\n") {
		t.Errorf("stderr after the prefix = %q, want the reason on the one line it opens", reason)
	}
	if _, err := os.Stat(filepath.Join(outside, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the missing directory: stat = %v, want it still missing; --junit does not create directories", err)
	}
}

func TestTreeJUnitEmptyPathIsOff(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	control := runCLI(t, treeArgs(dir, "--output", "plain"))
	if control.code != 0 {
		t.Fatalf("control run: exit code = %d, want 0 (stderr %q)", control.code, control.stderr)
	}
	got := runCLI(t, treeArgs(dir, "--output", "plain", "--junit="))

	if got.code != control.code {
		t.Errorf("exit code with --junit= is %d, without %d; an empty path is no report", got.code, control.code)
	}
	if diff := cmp.Diff(control.stdout, got.stdout); diff != "" {
		t.Errorf("stdout (-without +with --junit=):\n%s", diff)
	}
	if diff := cmp.Diff(control.stderr, got.stderr); diff != "" {
		t.Errorf("stderr (-without +with --junit=):\n%s", diff)
	}
}

func TestTreeJUnitRelativePathIsFromTheProcessDirectory(t *testing.T) {
	cwd := testfs.TempDir(t)
	t.Chdir(cwd)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})

	got := runCLI(t, treeArgs(dir, "--output", "plain", "--junit", "r.xml"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
	}

	readJUnit(t, filepath.Join(cwd, "r.xml"))
	if _, err := os.Stat(filepath.Join(dir, "r.xml")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("r.xml under -C: stat = %v, want no file; -C moves the repository, not the path of --junit (ADR-0237 D2)", err)
	}
}

const junitMaskedConfig = "build:\n  stage: build\n  script: [make]\n" + maskedSecret + ":\n  stage: test\n  script: [make soak]\n  rules:\n    - when: never\n"

func TestTreeJUnitMasksTheDetailOfACheck(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, extra ...string) (cliRun, junitDoc, []byte) {
		t.Helper()

		dir := treeDir(t, map[string]string{".gitlab-ci.yml": junitMaskedConfig})
		report := filepath.Join(testfs.TempDir(t), "r.xml")
		got := runCLI(t, treeArgs(dir, append([]string{"--output", "json", "--junit", report}, extra...)...))
		if got.code != 0 {
			t.Fatalf("exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
		}
		doc, src := readJUnit(t, report)

		return got, doc, src
	}

	t.Run("control: without the variable the name stays", func(t *testing.T) {
		t.Parallel()

		_, doc, _ := run(t)
		out := junitCaseOf(t, doc, "job.excluded").SystemOut
		if len(out) != 1 || !strings.Contains(out[0], maskedSecret) {
			t.Fatalf("system-out of job.excluded = %q, want it to name the excluded job %s: the fixture carries the marker into a detail", out, maskedSecret)
		}
	})

	t.Run("CI_JOB_TOKEN masks it", func(t *testing.T) {
		t.Parallel()

		got, doc, src := run(t, maskedFlags()...)
		if !strings.Contains(strings.Join(maskedFlags(), " "), maskedSecret) {
			t.Fatal("the flags do not carry the secret; the searches below would prove nothing")
		}
		found := false
		for _, c := range streamChecks(t, got.stdout) {
			if c.ID != "job.excluded" {
				continue
			}
			found = true
			if strings.Contains(c.Detail, maskedSecret) || !strings.Contains(c.Detail, "[MASKED]") {
				t.Errorf("detail of job.excluded in the stream = %q, want [MASKED] for the job name and not the value", c.Detail)
			}
		}
		if !found {
			t.Fatal("the stream holds no job.excluded")
		}
		if bytes.Contains(src, []byte(maskedSecret)) {
			t.Errorf("the --junit file carries the value of CI_JOB_TOKEN (ADR-0237 D5):\n%s", src)
		}
		out := junitCaseOf(t, doc, "job.excluded").SystemOut
		if len(out) != 1 || !strings.Contains(out[0], "[MASKED]") || !strings.HasPrefix(out[0], "fail: ") {
			t.Errorf("system-out of job.excluded = %q, want the status, then the detail with [MASKED] for the job name", out)
		}
	})
}

func TestCommandsWithoutChecksRefuseJUnit(t *testing.T) {
	t.Parallel()

	argsOf := map[string]func(dir string) []string{}
	for _, c := range append(commandsWithoutChecks(), append(baselineCommands(), diffCommand(), includesPinCommand())...) {
		argsOf[c.name] = c.args
	}
	var refusing []string
	for _, spec := range cli.Commands() {
		if !spec.Implemented || slices.Contains(spec.Codes, 4) || passwordCommandNamed(spec.Name) || cleanCommandNamed(spec.Name) || agentCommandNamed(spec.Name) {
			continue
		}
		refusing = append(refusing, spec.Name)
	}
	if len(refusing) == 0 {
		t.Fatal("cli.Commands() holds no wired command without code 4; the test has nothing to walk")
	}
	if diff := cmp.Diff(sortedCopy(refusing), sortedCopy(mapKeys(argsOf))); diff != "" {
		t.Errorf("wired commands without code 4 in cli.Commands() against commandsWithoutChecks (-table +args):\n%s", diff)
	}

	for _, name := range refusing {
		args, ok := argsOf[name]
		if !ok {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := failOnDir(t)
			control := runCLI(t, args(dir))
			if control.code != 0 {
				t.Fatalf("control run: exit code = %d, want 0\nstderr: %s", control.code, control.stderr)
			}

			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := runCLI(t, append(args(dir), "--junit", report))
			if got.code != 3 || got.stderr != junitRefusal || got.stdout != "" {
				t.Errorf("with --junit: code %d, stdout %q, stderr %q; want 3, nothing and %q: SPEC §4.6 gives %s no code 4, so it runs no checks to report (ADR-0237 D1)",
					got.code, got.stdout, got.stderr, junitRefusal, name)
			}
			if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the --junit file: stat = %v, want no file; the refusal comes before any output opens", err)
			}

			broken := treeDir(t, map[string]string{".gitlab-ci.yml": brokenConfig})
			if got := runCLI(t, append(args(broken), "--junit", report)); got.code != 3 || got.stderr != junitRefusal {
				t.Errorf("with --junit on a configuration that does not parse: code %d, stderr %q; want 3 and %q: the refusal comes before the resolve",
					got.code, got.stderr, junitRefusal)
			}

			off := runCLI(t, append(args(dir), "--junit="))
			if off.code != control.code || off.stdout != control.stdout || off.stderr != control.stderr {
				t.Errorf("with --junit=: code %d, stdout %q, stderr %q; want the control run, code %d, stdout %q, stderr %q: an empty path is no report",
					off.code, off.stdout, off.stderr, control.code, control.stdout, control.stderr)
			}
		})
	}
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}
