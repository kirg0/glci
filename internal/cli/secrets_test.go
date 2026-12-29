package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/term"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	secretsMaster = "zzz-master-cli"
	secretsMarker = "zzz-marker-value"
)

var secretsKDF = secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1}

func secretsScratch(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-cli-secrets-")
	if err != nil {
		t.Fatalf("creating a scratch directory: %v", err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if !secretsDirNotEmpty(err) || time.Now().After(deadline) {
				t.Errorf("removing %s: %v", dir, err)

				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	return dir
}

func skipOnTerminal(t *testing.T) {
	t.Helper()

	if term.IsTerminal(int(os.Stdin.Fd())) || term.IsTerminal(int(os.Stdout.Fd())) {
		t.Skip("stdin or stdout is a terminal: the command would prompt or take the terminal branch; the case needs the pipes that go test gives in CI")
	}
}

func writeSecretStore(t *testing.T, dir, password string, values map[string]string) {
	t.Helper()

	v, err := secrets.Create([]byte(password), secretsKDF)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for name, value := range values {
		if err := v.Set(name, secrets.Secret{Value: []byte(value), Updated: time.Date(2026, 7, 27, 10, 0, 5, 0, time.UTC)}); err != nil {
			t.Fatalf("Set %s: %v", name, err)
		}
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if err := config.WriteSecretsStore(dir, data); err != nil {
		t.Fatalf("WriteSecretsStore: %v", err)
	}
}

func writeDamagedSecretStore(t *testing.T, dir string) {
	t.Helper()

	if err := config.WriteSecretsStore(dir, []byte("zzz-not-a-store")); err != nil {
		t.Fatalf("WriteSecretsStore: %v", err)
	}
}

func secretsCommandsOf(t *testing.T) []string {
	t.Helper()

	var names []string
	for _, spec := range cli.Commands() {
		if strings.HasPrefix(spec.Name, "secrets ") {
			names = append(names, spec.Name)
		}
	}
	want := []string{"secrets list", "secrets set", "secrets unset", "secrets rotate", "secrets passwd", "secrets export"}
	if diff := cmp.Diff(slices.Sorted(slices.Values(want)), slices.Sorted(slices.Values(names))); diff != "" {
		t.Fatalf("subcommands of secrets in cli.Commands() (SPEC §6.6, -want +got):\n%s", diff)
	}

	return names
}

func secretsArgsOf(command, dir string) []string {
	args := append(strings.Fields(command), "-C", dir)
	switch command {
	case "secrets set", "secrets unset":
		args = append(args, "NAME")
	case "secrets export":
		args = append(args, "--format", "dotenv")
	}

	return args
}

func TestSecretsCommandLines(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		args   func(dir string) []string
		setup  func(t *testing.T, dir string)
		code   int
		stderr string
		tty    bool
	}{
		{
			name: "list without a store",
			why:  "D1: no file is an empty list, code 0",
			args: func(dir string) []string { return []string{"secrets", "list", "-C", dir} },
		},
		{
			name:   "list over a damaged store",
			why:    "D2: ErrFormat is code 5",
			args:   func(dir string) []string { return []string{"secrets", "list", "-C", dir} },
			setup:  func(t *testing.T, dir string) { writeDamagedSecretStore(t, dir) },
			code:   5,
			stderr: "glci: secrets: malformed secrets.enc: ",
		},
		{
			name:   "list in a directory that is not there",
			why:    "a missing project root is a command line error, code 3",
			args:   func(dir string) []string { return []string{"secrets", "list", "-C", filepath.Join(dir, "zzz-absent")} },
			code:   3,
			stderr: "glci: ",
		},
		{
			name:   "set with an invalid name",
			why:    "D4",
			args:   func(dir string) []string { return []string{"secrets", "set", "1BAD", "-C", dir} },
			code:   3,
			stderr: "glci: invalid secret name \"1BAD\": a name matches [A-Za-z_][A-Za-z0-9_]*\n",
		},
		{
			name:   "set without a name",
			why:    "SPEC §6.6: set takes NAME",
			args:   func(dir string) []string { return []string{"secrets", "set", "-C", dir} },
			code:   3,
			stderr: "glci: accepts 1 arg(s), received 0\n",
		},
		{
			name:   "set with two names",
			why:    "SPEC §6.6: set takes one NAME",
			args:   func(dir string) []string { return []string{"secrets", "set", "A", "B", "-C", dir} },
			code:   3,
			stderr: "glci: accepts 1 arg(s), received 2\n",
		},
		{
			name:   "unset without a name",
			why:    "SPEC §6.6: unset takes NAME",
			args:   func(dir string) []string { return []string{"secrets", "unset", "-C", dir} },
			code:   3,
			stderr: "glci: accepts 1 arg(s), received 0\n",
		},
		{
			name:   "set with an empty --from-file",
			why:    "D4: an empty path is code 3",
			args:   func(dir string) []string { return []string{"secrets", "set", "A", "--from-file", "", "-C", dir} },
			code:   3,
			stderr: "glci: invalid value \"\" for --from-file: a path is required\n",
		},
		{
			name: "set with a --from-file that is not there",
			why:  "D4: an unreadable file is code 3 and comes before the password",
			args: func(dir string) []string {
				return []string{"secrets", "set", "A", "--from-file", filepath.Join(dir, "zzz-absent"), "-C", dir}
			},
			code:   3,
			stderr: "glci: cannot read --from-file ",
		},
		{
			name:   "set without a value source and without a terminal",
			why:    "D4: no --from-file and nothing to type on is code 3",
			args:   func(dir string) []string { return []string{"secrets", "set", "A", "-C", dir} },
			code:   3,
			stderr: "glci: the secret value is typed in a terminal: pass --from-file or run glci in a terminal\n",
			tty:    true,
		},
		{
			name: "set with a file and no master password anywhere",
			why:  "D1: ErrNoPassword is code 5",
			args: func(dir string) []string {
				return []string{"secrets", "set", "A", "--from-file", filepath.Join(dir, "v.txt"), "-C", dir}
			},
			setup:  func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, "v.txt"), "v") },
			code:   5,
			stderr: "glci: no master password: set GLCI_MASTER_PASSWORD or run glci in a terminal\n",
			tty:    true,
		},
		{
			name:   "unset without a store",
			why:    "D1: code 3",
			args:   func(dir string) []string { return []string{"secrets", "unset", "A", "-C", dir} },
			code:   3,
			stderr: "glci: no secrets.enc: run glci secrets set first\n",
		},
		{
			name:   "rotate without a store",
			why:    "D1: code 3",
			args:   func(dir string) []string { return []string{"secrets", "rotate", "-C", dir} },
			code:   3,
			stderr: "glci: no secrets.enc: run glci secrets set first\n",
		},
		{
			name:   "passwd without a terminal",
			why:    "D7: the new password is typed twice",
			args:   func(dir string) []string { return []string{"secrets", "passwd", "-C", dir} },
			code:   3,
			stderr: "glci: glci secrets passwd needs a terminal: the new master password is typed twice\n",
			tty:    true,
		},
		{
			name:   "passwd with an unlisted memory",
			why:    "D7: 16, 32 or 64",
			args:   func(dir string) []string { return []string{"secrets", "passwd", "--kdf-memory", "17", "-C", dir} },
			code:   3,
			stderr: "glci: invalid value 17 for --kdf-memory: want 16, 32 or 64\n",
		},
		{
			name:   "passwd with a memory of zero",
			why:    "D7: an explicit zero is not 'unset'",
			args:   func(dir string) []string { return []string{"secrets", "passwd", "--kdf-memory", "0", "-C", dir} },
			code:   3,
			stderr: "glci: invalid value 0 for --kdf-memory: want 16, 32 or 64\n",
		},
		{
			name:   "passwd with a memory that is no number",
			why:    "D7: the flag is an integer",
			args:   func(dir string) []string { return []string{"secrets", "passwd", "--kdf-memory", "zzz", "-C", dir} },
			code:   3,
			stderr: "glci: invalid argument \"zzz\" for \"--kdf-memory\" flag",
		},
		{
			name:   "export without a format",
			why:    "D9: the format is required",
			args:   func(dir string) []string { return []string{"secrets", "export", "-C", dir} },
			code:   3,
			stderr: "glci: invalid value \"\" for --format: want dotenv or json\n",
		},
		{
			name:   "export with an unknown format",
			why:    "D9",
			args:   func(dir string) []string { return []string{"secrets", "export", "--format", "yaml", "-C", dir} },
			code:   3,
			stderr: "glci: invalid value \"yaml\" for --format: want dotenv or json\n",
		},
		{
			name: "export under --non-interactive",
			why:  "D9: refused before the stdout test and the password",
			args: func(dir string) []string {
				return []string{"secrets", "export", "--format", "dotenv", "--non-interactive", "-C", dir}
			},
			code:   3,
			stderr: "glci: glci secrets export asks for confirmation and is refused under --non-interactive\n",
		},
		{
			name:   "export into a pipe",
			why:    "SPEC §6.6: stdout that is not a terminal is refused",
			args:   func(dir string) []string { return []string{"secrets", "export", "--format", "dotenv", "-C", dir} },
			code:   3,
			stderr: "glci: glci secrets export prints to a terminal only: stdout is not a terminal\n",
			tty:    true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.tty {
				skipOnTerminal(t)
			}
			dir := secretsScratch(t)
			if tc.setup != nil {
				tc.setup(t, dir)
			}
			got := runCLI(t, tc.args(dir))

			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d (stderr: %q)", tc.why, got.code, tc.code, got.stderr)
			}
			switch {
			case tc.stderr == "":
				if got.stderr != "" {
					t.Errorf("why: %s\nstderr = %q, want nothing", tc.why, got.stderr)
				}
			case strings.HasSuffix(tc.stderr, "\n"):
				if got.stderr != tc.stderr {
					t.Errorf("why: %s\nstderr = %q, want %q", tc.why, got.stderr, tc.stderr)
				}
			default:
				if !strings.HasPrefix(got.stderr, tc.stderr) || strings.Count(got.stderr, "\n") != 1 {
					t.Errorf("why: %s\nstderr = %q, want one line starting with %q", tc.why, got.stderr, tc.stderr)
				}
			}
			if got.stdout != "" {
				t.Errorf("why: %s\nstdout = %q, want nothing", tc.why, got.stdout)
			}
		})
	}
}

func TestSecretsCommandsRefuseTheFlagsOfOtherCommands(t *testing.T) {
	t.Parallel()

	honoured := []string{"cwd", "non-interactive", "no-color", "output", "json", "version"}
	t.Log("expectation from D10 of ADR-0270 and D7 of ADR-0456: a secrets command reads cwd, non-interactive, no-color, output and json among the global flags")

	checked := 0
	for _, command := range secretsCommandsOf(t) {
		for _, spec := range cli.Flags() {
			if spec.Command != "" || slices.Contains(honoured, spec.Name) || !spec.Implemented {
				continue
			}
			checked++
			t.Run(command+" --"+spec.Name, func(t *testing.T) {
				t.Parallel()

				flag := "--" + spec.Name
				switch spec.Type {
				case cli.FlagBool:
				case cli.FlagInt:
					flag += "=1"
				default:
					flag += "=zzz-value"
				}
				got := runCLI(t, append(secretsArgsOf(command, secretsScratch(t)), flag))

				refusals := []string{
					"glci: flag --" + spec.Name + " does not apply to command \"" + command + "\": it manages the secret store\n",
					"glci: flag --" + spec.Name + " is not implemented in this release\n",
				}
				if got.code != 3 || !slices.Contains(refusals, got.stderr) || got.stdout != "" {
					t.Errorf("exit code %d, stdout %q, stderr %q; want 3, nothing and one of %q", got.code, got.stdout, got.stderr, refusals)
				}
			})
		}
	}
	if checked == 0 {
		t.Fatal("no global flag was walked; the gate scanned nothing")
	}
}

func TestSecretsCommandsRefuseTheJUnitReport(t *testing.T) {
	t.Parallel()

	for _, command := range secretsCommandsOf(t) {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			dir := secretsScratch(t)
			report := filepath.Join(dir, "report.out")
			got := runCLI(t, append(secretsArgsOf(command, dir), "--junit", report))

			if got.code != 3 || !strings.HasPrefix(got.stderr, "glci: flag --junit ") || strings.Count(got.stderr, "\n") != 1 {
				t.Errorf("exit code %d, stderr %q; want 3 and a one-line refusal of --junit", got.code, got.stderr)
			}
			if _, err := os.Stat(report); !os.IsNotExist(err) {
				t.Errorf("stat of the report = %v, want no file: the refusal comes before any output opens", err)
			}
		})
	}
}

func TestSecretsCommandsHonourTheirGlobalFlags(t *testing.T) {
	t.Parallel()

	for _, extra := range [][]string{
		nil,
		{"--no-color"},
		{"--non-interactive"},
		{"--output", "plain"},
		{"--output=tui"},
	} {
		t.Run(strings.Join(append([]string{"list"}, extra...), " "), func(t *testing.T) {
			t.Parallel()

			args := append([]string{"secrets", "list", "-C", secretsScratch(t)}, extra...)
			got := runCLI(t, args)
			if got.code != 0 || got.stderr != "" || got.stdout != "" {
				t.Errorf("exit code %d, stdout %q, stderr %q; want an empty listing and 0", got.code, got.stdout, got.stderr)
			}
		})
	}
}

func TestSecretsOutputForms(t *testing.T) {
	t.Parallel()

	dir := secretsScratch(t)
	writeSecretStore(t, dir, secretsMaster, map[string]string{"ALPHA": secretsMarker})

	plain := runCLI(t, []string{"secrets", "list", "-C", dir, "--output", "plain"})
	want := "ALPHA  env  2026-07-27T10:00:05Z\n"
	if plain.code != 0 || plain.stdout != want || plain.stderr != "" {
		t.Fatalf("control run with --output plain: code %d, stdout %q, stderr %q; want 0, %q and nothing", plain.code, plain.stdout, plain.stderr, want)
	}
	if strings.Contains(plain.stdout, secretsMarker) {
		t.Fatalf("the listing holds the value: %q", plain.stdout)
	}

	for _, form := range [][]string{{"--output", "tui"}, nil} {
		got := runCLI(t, append([]string{"secrets", "list", "-C", dir}, form...))
		if got != plain {
			t.Errorf("with %v: code %d, stdout %q, stderr %q; want the output of --output plain", form, got.code, got.stdout, got.stderr)
		}
	}

	file := filepath.Join(testfs.TempDir(t), "s.ndjson")
	if got := runCLI(t, []string{"secrets", "list", "-C", dir, "--json", file}); got != plain {
		t.Errorf("with --json: code %d, stdout %q, stderr %q; want the output of --output plain", got.code, got.stdout, got.stderr)
	}
	if stream := readStreamFile(t, file); !strings.Contains(stream, `"event":"secret_listed"`) {
		t.Errorf("the --json file holds no secret_listed: %s", stream)
	}
}

var secretsListLine = regexp.MustCompile(`^\w+ +(env|file) +\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`)

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretsCommandLinesWithAMasterPassword(t *testing.T) {
	skipOnTerminal(t)

	dir := secretsScratch(t)
	valueFile := filepath.Join(dir, "value.txt")
	writeFile(t, valueFile, secretsMarker+"\r\n")
	run := func(t *testing.T, password string, args ...string) cliRun {
		t.Helper()
		t.Setenv("GLCI_MASTER_PASSWORD", password)

		return runCLI(t, append(args, "-C", dir))
	}
	lines := func(got cliRun) []string {
		return slices.DeleteFunc(strings.Split(got.stdout, "\n"), func(s string) bool { return s == "" })
	}

	if got := run(t, secretsMaster, "secrets", "set", "SSH_KEY", "--from-file", valueFile); got.code != 0 || got.stdout != "" || got.stderr != "" {
		t.Fatalf("set: code %d, stdout %q, stderr %q; want 0 and silence", got.code, got.stdout, got.stderr)
	}
	if got := run(t, secretsMaster, "secrets", "set", "A_TOO", "--from-file", valueFile); got.code != 0 {
		t.Fatalf("second set: code %d, stderr %q", got.code, got.stderr)
	}

	listed := run(t, "", "secrets", "list")
	if listed.code != 0 || listed.stderr != "" {
		t.Fatalf("list: code %d, stderr %q", listed.code, listed.stderr)
	}
	got := lines(listed)
	if len(got) != 2 || !strings.HasPrefix(got[0], "A_TOO ") || !strings.HasPrefix(got[1], "SSH_KEY ") {
		t.Fatalf("list = %q, want A_TOO and SSH_KEY by name", got)
	}
	for _, line := range got {
		if !secretsListLine.MatchString(line) || !strings.Contains(line, " file ") {
			t.Errorf("list line %q does not read NAME file RFC3339-UTC", line)
		}
	}
	if strings.Contains(listed.stdout+listed.stderr, secretsMarker) {
		t.Errorf("list printed a value: %q", listed.stdout)
	}

	tests := []struct {
		name     string
		password string
		args     []string
		code     int
		stderr   string
	}{
		{"unset under a wrong password", "zzz-wrong", []string{"secrets", "unset", "A_TOO"}, 5, "glci: secrets: wrong master password\n"},
		{"unset without a password", "", []string{"secrets", "unset", "A_TOO"}, 5, "glci: no master password: set GLCI_MASTER_PASSWORD or run glci in a terminal\n"},
		{"rotate under a wrong password", "zzz-wrong", []string{"secrets", "rotate"}, 5, "glci: secrets: wrong master password\n"},
		{"set under a wrong password", "zzz-wrong", []string{"secrets", "set", "NEW_ONE", "--from-file", valueFile}, 5, "glci: secrets: wrong master password\n"},
		{"unset of a name that is not stored", secretsMaster, []string{"secrets", "unset", "ABSENT"}, 3, "glci: no secret \"ABSENT\" in secrets.enc\n"},
		{"passwd without a terminal", secretsMaster, []string{"secrets", "passwd"}, 3, "glci: glci secrets passwd needs a terminal: the new master password is typed twice\n"},
		{"export under --non-interactive", secretsMaster, []string{"secrets", "export", "--format", "json", "--non-interactive"}, 3, "glci: glci secrets export asks for confirmation and is refused under --non-interactive\n"},
		{"export into a pipe", secretsMaster, []string{"secrets", "export", "--format", "json"}, 3, "glci: glci secrets export prints to a terminal only: stdout is not a terminal\n"},
	}
	before, err := os.ReadFile(config.SecretsStorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := run(t, tc.password, tc.args...)
			if got.code != tc.code || got.stderr != tc.stderr || got.stdout != "" {
				t.Errorf("code %d, stdout %q, stderr %q; want %d, nothing and %q", got.code, got.stdout, got.stderr, tc.code, tc.stderr)
			}
		})
	}
	after, err := os.ReadFile(config.SecretsStorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused command rewrote secrets.enc")
	}

	if got := run(t, secretsMaster, "secrets", "rotate"); got.code != 0 || got.stdout != "" || got.stderr != "" {
		t.Fatalf("rotate: code %d, stdout %q, stderr %q; want 0 and silence", got.code, got.stdout, got.stderr)
	}
	rotated, err := os.ReadFile(config.SecretsStorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(rotated) == string(before) {
		t.Error("rotate left secrets.enc byte for byte the same")
	}

	if got := run(t, secretsMaster, "secrets", "unset", "A_TOO"); got.code != 0 || got.stdout != "" || got.stderr != "" {
		t.Fatalf("unset: code %d, stdout %q, stderr %q; want 0 and silence", got.code, got.stdout, got.stderr)
	}
	left := lines(run(t, "", "secrets", "list"))
	if len(left) != 1 || !strings.HasPrefix(left[0], "SSH_KEY ") {
		t.Errorf("list after unset = %q, want SSH_KEY only", left)
	}
}

func secretsMatrixFixtures() map[string][]matrixRun {
	run := func(name string, code int, password string, setup func(t *testing.T, dir string), argv func(dir string) []string) matrixRun {
		return matrixRun{name: name, code: code, password: password, setup: setup, argv: argv}
	}
	command := func(words ...string) func(dir string) []string {
		return func(dir string) []string { return append(slices.Clone(words), "-C", dir) }
	}
	withStore := func(t *testing.T, dir string) {
		writeSecretStore(t, dir, secretsMaster, map[string]string{"NAME": "v"})
	}
	withValueFile := func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, "v.txt"), "v") }
	setFromFile := func(dir string) []string {
		return []string{"secrets", "set", "NAME", "--from-file", filepath.Join(dir, "v.txt"), "-C", dir}
	}
	damaged := func(t *testing.T, dir string) { writeDamagedSecretStore(t, dir) }

	return map[string][]matrixRun{
		"secrets list": {
			run("no store", 0, "", nil, command("secrets", "list")),
			run("a flag of another command", 3, "", nil, command("secrets", "list", "--profile", "zzz")),
			run("a damaged store", 5, "", damaged, command("secrets", "list")),
		},
		"secrets set": {
			run("a file and the password in the environment", 0, secretsMaster, withValueFile, setFromFile),
			run("a name that is no identifier", 3, secretsMaster, nil, command("secrets", "set", "1BAD")),
			run("a file and no password anywhere", 5, "", withValueFile, setFromFile),
		},
		"secrets unset": {
			run("a stored name", 0, secretsMaster, withStore, command("secrets", "unset", "NAME")),
			run("no store", 3, secretsMaster, nil, command("secrets", "unset", "NAME")),
			run("a wrong password", 5, "zzz-wrong", withStore, command("secrets", "unset", "NAME")),
		},
		"secrets rotate": {
			run("a store", 0, secretsMaster, withStore, command("secrets", "rotate")),
			run("no store", 3, secretsMaster, nil, command("secrets", "rotate")),
			run("a wrong password", 5, "zzz-wrong", withStore, command("secrets", "rotate")),
		},
		"secrets passwd": {
			run("a memory that is not offered", 3, secretsMaster, withStore, command("secrets", "passwd", "--kdf-memory", "17")),
		},
		"secrets export": {
			run("--non-interactive", 3, secretsMaster, withStore, command("secrets", "export", "--format", "dotenv", "--non-interactive")),
		},
	}
}
