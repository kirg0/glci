package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

var emptyFlagCommands = []struct {
	name string
	args func(dir string) []string
}{
	{"lint", func(dir string) []string { return []string{"lint", "-C", dir, "--no-git"} }},
	{"dump", func(dir string) []string { return []string{"dump", "--form", "merged", "-C", dir, "--no-git"} }},
	{"list", func(dir string) []string { return []string{"list", "-C", dir, "--no-git"} }},
	{"show", func(dir string) []string { return []string{"show", "build", "-C", dir, "--no-git"} }},
	{"tree", func(dir string) []string { return treeArgs(dir) }},
	{"graph", func(dir string) []string { return []string{"graph", "--format", "dot", "-C", dir, "--no-git"} }},
	{"vars", func(dir string) []string { return []string{"vars", "-C", dir, "--no-git"} }},
	{"check", func(dir string) []string { return checkArgs(dir) }},
}

const flagValuesConfig = "build:\n  script:\n    - make\n"

func TestASingleEmptyValueOfAFlagIsACommandLineError(t *testing.T) {
	t.Parallel()

	flags := []struct {
		flag   string
		stderr string
		why    string
	}{
		{"--input", `invalid value "" for --input: an input is passed as KEY=VAL or KEY:json=VAL`, "tail 317: the same refusal as --input '' --input a=1"},
		{"--input-file", `invalid value "" for --input-file`, "tail 317: an empty path names no file"},
		{"--var", `invalid value "" for --var: a variable is passed as KEY=VAL`, "tail 317: the same refusal as --var '' --var A=1"},
		{"--var-file", `invalid value "" for --var-file`, "tail 317: an empty path names no file"},
	}

	for _, command := range emptyFlagCommands {
		for _, flag := range flags {
			t.Run(command.name+" "+flag.flag, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), flagValuesConfig)
				base := command.args(dir)

				control := runCLI(t, base)
				if control.code != 0 {
					t.Fatalf("control without %s: exit code = %d, want 0 (stderr: %q)", flag.flag, control.code, control.stderr)
				}

				got := runCLI(t, append(base, flag.flag, ""))

				if got.code != 3 {
					t.Errorf("why: %s\nexit code = %d, want 3 (stderr: %q)", flag.why, got.code, got.stderr)
				}
				if !strings.Contains(got.stderr, flag.stderr) {
					t.Errorf("why: %s\nstderr = %q, want it to hold %q", flag.why, got.stderr, flag.stderr)
				}
			})
		}
	}
}

func TestAnEmptyValueAmongOthersIsStillACommandLineError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		args   []string
		stderr string
	}{
		{"--input", []string{"--input", "", "--input", "a=1"}, `invalid value "" for --input: an input is passed as KEY=VAL or KEY:json=VAL`},
		{"--var", []string{"--var", "", "--var", "A=1"}, `invalid value "" for --var`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), flagValuesConfig)

			got := runCLI(t, append([]string{"lint", "-C", dir, "--no-git"}, tc.args...))

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
			}
			if !strings.Contains(got.stderr, tc.stderr) {
				t.Errorf("stderr = %q, want it to hold %q", got.stderr, tc.stderr)
			}
		})
	}
}

func TestSkipChecksTakesCommaListsButRefusesAnEmptyID(t *testing.T) {
	t.Parallel()

	const empty = "glci: --skip-checks must not hold an empty check id\n"
	tests := []struct {
		name   string
		extra  []string
		code   int
		stderr string
	}{
		{name: "a comma list", extra: []string{"--skip-checks", "job.excluded,job.tags"}, code: 0},
		{name: "a repeated flag", extra: []string{"--skip-checks", "job.excluded", "--skip-checks", "job.tags"}, code: 0},
		{name: "a trailing comma", extra: []string{"--skip-checks", "job.excluded,"}, code: 3, stderr: empty},
		{name: "a single empty value", extra: []string{"--skip-checks", ""}, code: 3, stderr: empty},
		{name: "an empty value first", extra: []string{"--skip-checks", "", "--skip-checks", "job.excluded"}, code: 3, stderr: empty},
		{name: "an empty value last", extra: []string{"--skip-checks", "job.excluded", "--skip-checks", ""}, code: 3, stderr: empty},
	}

	commands := []struct {
		name string
		args func(dir string) []string
	}{
		{"lint", func(dir string) []string { return []string{"lint", "-C", dir, "--no-git"} }},
		{"check", func(dir string) []string { return checkArgs(dir) }},
	}
	for _, command := range commands {
		for _, tc := range tests {
			t.Run(command.name+" "+tc.name, func(t *testing.T) {
				t.Parallel()

				dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeExcludedConfig})

				got := runCLI(t, append(command.args(dir), tc.extra...))

				if got.code != tc.code {
					t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tc.code, got.stderr)
				}
				if got.stderr != tc.stderr {
					t.Errorf("stderr = %q, want %q", got.stderr, tc.stderr)
				}
			})
		}
	}
}

func TestSkipChecksCommaListEqualsTheRepeatedFlag(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeExcludedConfig})
	run := func(extra ...string) cliRun {
		return runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, extra...)...))
	}

	comma := run("--skip-checks", "job.excluded,job.tags")
	repeated := run("--skip-checks", "job.excluded", "--skip-checks", "job.tags")

	if comma.code != repeated.code || comma.stderr != repeated.stderr {
		t.Errorf("comma list: code %d stderr %q; repeated: code %d stderr %q; want the same", comma.code, comma.stderr, repeated.code, repeated.stderr)
	}
	if comma.stdout == "" {
		t.Fatal("the comma list printed nothing: the comparison proves nothing")
	}
	if got, want := verdictsOf(t, comma.stdout), verdictsOf(t, repeated.stdout); got != want {
		t.Errorf("verdicts of the comma list:\n%s\nverdicts of the repeated flag:\n%s", got, want)
	}
}

func verdictsOf(t *testing.T, stdout string) string {
	t.Helper()

	var out strings.Builder
	for _, c := range streamedChecks(t, stdout) {
		out.WriteString(c.ID + " " + c.verdict() + "\n")
	}

	return out.String()
}

func TestAFileFlagThatNamesNoFileIsAnEnvironmentError(t *testing.T) {
	t.Parallel()

	flags := []struct {
		flag   string
		inputs bool
	}{
		{flag: "--var-file"},
		{flag: "--input-file", inputs: true},
	}
	values := []struct {
		name  string
		value string
	}{
		{"a missing file", "nope.yml"},
		{"a directory", "adir"},
	}

	for _, flag := range flags {
		for _, value := range values {
			t.Run(flag.flag+" "+value.name, func(t *testing.T) {
				t.Parallel()

				config := flagValuesConfig
				if flag.inputs {
					config = specConfig
				}
				dir := testfs.TempDir(t)
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": config, "adir/inner.yml": "A: 1\n"})
				args := []string{"lint", "-C", dir, "--no-git"}
				if flag.inputs {
					args = append(args, "--input", "level=low")
				}

				control := runCLI(t, append(args, "--output", "json"))
				if control.code != 0 {
					t.Fatalf("control without %s: exit code = %d, want 0 (stderr: %q)", flag.flag, control.code, control.stderr)
				}

				got := runCLI(t, append(args, flag.flag, value.value, "--output", "json"))

				if got.code != 3 {
					t.Errorf("exit code = %d, want 3 like -f nope.yml (stderr: %q)", got.code, got.stderr)
				}
				if !strings.Contains(got.stdout, "no such file") {
					t.Errorf("stdout = %q, want the error event to say no such file", got.stdout)
				}
				for _, osText := range []string{"Incorrect function", "is a directory"} {
					if strings.Contains(got.stderr+got.stdout, osText) {
						t.Errorf("output carries the operating system text %q: stderr %q stdout %q", osText, got.stderr, got.stdout)
					}
				}
				lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
				if !strings.Contains(got.stdout, `"event":"error"`) || !strings.Contains(got.stdout, `"code":"cfg.file"`) {
					t.Errorf("stdout = %q, want an error event cfg.file", got.stdout)
				}
				if last := lines[len(lines)-1]; !strings.Contains(last, `"exit_code":3`) {
					t.Errorf("last event = %q, want exit_code 3", last)
				}
			})
		}
	}
}

func TestAFileFlagRefusedBySandboxKeepsCode2(t *testing.T) {
	t.Parallel()

	for _, flag := range []string{"--var-file", "--input-file"} {
		for _, value := range []string{"../x.yml", flagAbsolute("/x.yml")} {
			t.Run(flag+" "+value, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), specConfig)

				got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--input", "level=low", flag, value})

				if got.code != 2 {
					t.Errorf("exit code = %d, want 2: the sandbox refuses the path, ADR-0372 D2 (stderr: %q)", got.code, got.stderr)
				}
			})
		}
	}
}
