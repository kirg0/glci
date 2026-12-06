package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/testfs"
)

func versionLine() string {
	return "glci " + app.Version() + "\n"
}

func brokenProject(t *testing.T) string {
	t.Helper()

	dir := testfs.TempDir(t)
	for name, body := range map[string]string{
		".gitlab-ci.yml":   "{{{ not: yaml: [\n",
		".glci/config.yml": "\t\x00 broken: [\n",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("creating %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("writing %s: %v", path, err)
		}
	}

	return dir
}

func TestVersionEveryCommandPrintsTheLine(t *testing.T) {
	t.Parallel()

	paths := [][]string{{}}
	for _, cmd := range walkCommands(newTree(t)) {
		path := commandPath(cmd)
		if path == builtinHelpCommand || strings.HasPrefix(path, "completion") {
			continue
		}
		paths = append(paths, strings.Fields(path))
	}
	if len(paths) < 17 {
		t.Fatalf("walked %d command paths; the tree has at least 17 commands and the gate scanned too little", len(paths))
	}

	for _, path := range paths {
		name := strings.Join(path, " ")
		for _, position := range []string{"after", "before"} {
			t.Run(name+"/"+position, func(t *testing.T) {
				t.Parallel()

				var args []string
				if position == "after" {
					args = append(append(args, path...), "--version")
				} else {
					args = append([]string{"--version"}, path...)
				}
				got := runCLI(t, args)

				if got.code != 0 || got.stdout != versionLine() || got.stderr != "" {
					t.Errorf("exit code %d, stdout %q, stderr %q; want 0, %q and nothing", got.code, got.stdout, got.stderr, versionLine())
				}
			})
		}
	}
}

func TestVersionComesBeforeEveryOtherCheck(t *testing.T) {
	t.Parallel()

	broken := brokenProject(t)
	missing := filepath.Join(testfs.TempDir(t), "nonexistent")

	tests := []struct {
		name string
		args []string
		why  string
	}{
		{"broken config files", []string{"check", "-C", broken, "--version"}, "the command must not read the project"},
		{"missing directory", []string{"check", "-C", missing, "--version"}, "-C is validated by the command, after the version flag"},
		{"missing file", []string{"check", "-C", broken, "-f", "missing.yml", "--version"}, "-f is validated by the command"},
		{"bad output value", []string{"check", "--output", "bogus", "--version"}, "enum values are validated by the command"},
		{"bad fail-on value", []string{"check", "--fail-on", "x", "--version"}, "enum values are validated by the command"},
		{"empty skip-checks", []string{"check", "--skip-checks", "", "--version"}, "an empty list is refused by the command"},
		{"bad source value", []string{"check", "--source", "bogus", "--version"}, "enum values are validated by the command"},
		{"stage that names no stage", []string{"check", "--stage", "x", "--version"}, "stage names are checked against the pipeline"},
		{"json stream requested", []string{"check", "-C", broken, "--output", "json", "--version"}, "the version line is text and no event stream is opened"},
		{"stage flag of another command", []string{"list", "--stage", "x", "--version"}, "a foreign flag is refused by the command"},
		{"no-needs flag of another command", []string{"init", "--no-needs", "--version"}, "a foreign flag is refused by the command"},
		{"pull flag of another command", []string{"clean", "--pull", "always", "--version"}, "a foreign or unimplemented flag is refused by the command"},
		{"check-baseline flag of another command", []string{"graph", "--check-baseline", "b.json", "--version"}, "a foreign or unimplemented flag is refused by the command"},
		{"build with the flag after", []string{"build", "--version"}, "nothing is started"},
		{"build with the flag before", []string{"--version", "build"}, "nothing is started"},
		{"secrets set", []string{"secrets", "set", "--version"}, "arguments are checked after the version flag"},
		{"show without argument", []string{"show", "--version"}, "ExactArgs is checked after the version flag"},
		{"secrets group", []string{"secrets", "--version"}, "the group is not implemented and says so otherwise"},
		{"includes pin", []string{"includes", "pin", "--version"}, "the command is not implemented and says so otherwise"},
		{"root", []string{"--version"}, "the plain form"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, tc.args)

			if got.code != 0 || got.stdout != versionLine() || got.stderr != "" {
				t.Errorf("why: %s\nexit code %d, stdout %q, stderr %q; want 0, %q and nothing", tc.why, got.code, got.stdout, got.stderr, versionLine())
			}
		})
	}
}

func TestVersionWritesNoOutputFiles(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	stream := filepath.Join(dir, "s.json")
	report := filepath.Join(dir, "r.xml")
	if err := os.WriteFile(stream, []byte("previous content\n"), 0o644); err != nil {
		t.Fatalf("writing %s: %v", stream, err)
	}

	got := runCLI(t, []string{"check", "-C", brokenProject(t), "--json", stream, "--junit", report, "--version"})

	if got.code != 0 || got.stdout != versionLine() || got.stderr != "" {
		t.Errorf("exit code %d, stdout %q, stderr %q; want 0, %q and nothing", got.code, got.stdout, got.stderr, versionLine())
	}
	if _, err := os.Stat(report); !os.IsNotExist(err) {
		t.Errorf("%s exists after --version (stat error %v); no output file may be created", report, err)
	}
	body, err := os.ReadFile(stream)
	if err != nil {
		t.Fatalf("reading %s: %v", stream, err)
	}
	if string(body) != "previous content\n" {
		t.Errorf("%s holds %q after --version; an existing file must not be truncated", stream, body)
	}
}

func TestVersionParseErrorsStillFail(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		why  string
	}{
		{"unknown long flag", []string{"--version", "--zzz"}, "the line is printed after parsing, and parsing fails"},
		{"shorthand v", []string{"-v"}, "the flag has no shorthand"},
		{"non-boolean value", []string{"--version=maybe"}, "a bool flag parses its value"},
		{"bad int flag", []string{"--version", "--concurrency", "x"}, "an int flag parses its value"},
		{"value missing", []string{"--version", "--output"}, "a string flag needs a value"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, tc.args)

			if got.code != 3 || got.stdout != "" || got.stderr == "" {
				t.Errorf("why: %s\nexit code %d, stdout %q, stderr %q; want 3, no stdout and a diagnostic", tc.why, got.code, got.stdout, got.stderr)
			}
		})
	}
}

func TestVersionDoesNotReplaceHelp(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--help", "--version"}, {"help", "--version"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, args)

			if got.code != 0 || !strings.Contains(got.stdout, "Usage:") || got.stdout == versionLine() {
				t.Errorf("exit code %d, stdout %q; want 0 and the help text", got.code, got.stdout)
			}
		})
	}
}

func TestVersionFalseIsAnOffSwitch(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"clean", "init", "secrets"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			dir := secretsScratch(t)
			got := runCLI(t, []string{command, "-C", dir, "--version=false"})

			if strings.Contains(got.stderr, "does not apply") || got.stdout == versionLine() {
				t.Errorf("exit code %d, stdout %q, stderr %q; a switched-off --version is neither refused nor a version line", got.code, got.stdout, got.stderr)
			}
		})
	}

	t.Run("clean succeeds in an empty directory", func(t *testing.T) {
		t.Parallel()

		got := runCLI(t, []string{"clean", "-C", testfs.TempDir(t), "--version=false"})

		if got.code != 0 || strings.Contains(got.stderr, "does not apply") || got.stdout == versionLine() {
			t.Errorf("exit code %d, stdout %q, stderr %q; want 0 and no version line", got.code, got.stdout, got.stderr)
		}
	})
}

func TestVersionIsNotACommand(t *testing.T) {
	t.Parallel()

	got := runCLI(t, []string{"version", "-C", testfs.TempDir(t)})

	if got.stdout == versionLine() {
		t.Errorf("`glci version` printed the version line; the word is a job name for run, not a command")
	}
	if got.code == 0 {
		t.Errorf("exit code 0, stderr %q; running a job named version in an empty project must fail", got.stderr)
	}
}
