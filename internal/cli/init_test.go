package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/secrets"
)

const initNoPassword = "glci: no master password: set GLCI_MASTER_PASSWORD or run glci in a terminal\n"

func initMatrixFixtures() map[string][]matrixRun {
	command := func(words ...string) func(dir string) []string {
		return func(dir string) []string { return append(slices.Clone(words), "-C", dir) }
	}
	withStore := func(t *testing.T, dir string) {
		writeSecretStore(t, dir, secretsMaster, map[string]string{"NAME": "v"})
	}

	return map[string][]matrixRun{
		"init": {
			{name: "a new project and the password in the environment", code: 0, password: secretsMaster, argv: command("init", "--non-interactive")},
			{name: "a flag of another command", code: 3, password: secretsMaster, argv: command("init", "--profile", "zzz")},
			{name: "no password anywhere", code: 5, argv: command("init")},
			{name: "a wrong password", code: 5, password: "zzz-wrong", setup: withStore, argv: command("init")},
		},
	}
}

// Not parallel: the fixtures set GLCI_MASTER_PASSWORD, which init reads from the process environment
func TestInitRunsInsideItsRowOfSpec46(t *testing.T) {
	skipOnTerminal(t)

	fixtures := matrixFixtures()
	row, ok := specCheckGroups(t)["init"]
	if !ok {
		t.Fatal("no row of the matrix of SPEC §4.6 names init; the table moved or changed shape")
	}
	walked := 0
	for _, spec := range cli.Commands() {
		if spec.Name != "init" {
			continue
		}
		walked++
		if !spec.Implemented {
			t.Fatal("init is not marked implemented; the gate has nothing to run")
		}
		t.Run(spec.Name, func(t *testing.T) {
			runMatrixGate(t, spec, fixtures, map[string][]string{spec.Name: row}, secretsScratch, true)
		})
	}
	if walked != 1 {
		t.Fatalf("cli.Commands() holds %d rows named init, want 1", walked)
	}
}

func initCreated(t *testing.T, dir string) []string {
	t.Helper()

	var found []string
	for _, name := range []string{"config.yml", "secrets.enc"} {
		if _, err := os.Lstat(filepath.Join(dir, ".glci", name)); err == nil {
			found = append(found, name)
		}
	}

	return found
}

func TestInitRefusesTheFlagsItDoesNotHonour(t *testing.T) {
	t.Parallel()

	honoured := []string{"cwd", "non-interactive", "no-color", "output", "file", "version"}
	t.Log("expectation from the honoured list of runInit: cwd, non-interactive, no-color, output and file are read among the global flags")

	checked := 0
	for _, spec := range cli.Flags() {
		if spec.Command != "" || slices.Contains(honoured, spec.Name) || !spec.Implemented {
			continue
		}
		checked++
		t.Run("--"+spec.Name, func(t *testing.T) {
			t.Parallel()

			flag := "--" + spec.Name
			switch spec.Type {
			case cli.FlagBool:
			case cli.FlagInt:
				flag += "=1"
			default:
				flag += "=zzz-value"
			}
			dir := secretsScratch(t)
			got := runCLI(t, []string{"init", "-C", dir, flag})

			refusals := []string{
				"glci: flag --" + spec.Name + " does not apply to command \"init\": it sets up the project from the terminal and GLCI_MASTER_PASSWORD\n",
				"glci: flag --" + spec.Name + " is not implemented in this release\n",
			}
			if got.code != 3 || !slices.Contains(refusals, got.stderr) || got.stdout != "" {
				t.Errorf("exit code %d, stdout %q, stderr %q; want 3, nothing and one of %q", got.code, got.stdout, got.stderr, refusals)
			}
			if created := initCreated(t, dir); len(created) != 0 {
				t.Errorf("a refused command line created %v", created)
			}
		})
	}
	if checked == 0 {
		t.Fatal("no global flag was walked; the gate scanned nothing")
	}
}

func TestInitCommandLineErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		args   []string
		files  map[string]string
		stderr string
	}{
		{name: "--profile", why: "init has no profile to run under", args: []string{"--profile", "x"}, stderr: "glci: flag --profile does not apply to command \"init\": "},
		{name: "--password-command", why: "a command is run by run only (SPEC §24)", args: []string{"--password-command", "zzz"}, stderr: "glci: flag --password-command "},
		{name: "--json", why: "init streams no events", args: []string{"--json", "out.json"}, stderr: "glci: flag --json "},
		{name: "--junit", why: "init runs no checks", args: []string{"--junit", "out.xml"}, stderr: "glci: flag --junit "},
		{name: "--output json", why: "the form is not available for init", args: []string{"--output", "json"}, stderr: "glci: "},
		{name: "--output tui", why: "init has no screen", args: []string{"--output", "tui"}, stderr: "glci: "},
		{name: "config version 7", why: "SPEC §6: a config of another version is not completed", files: map[string]string{".glci/config.yml": "version: 7\n"}, stderr: "config.yml"},
		{name: "local.yml that does not load", why: "the loader rules over local.yml too", files: map[string]string{".glci/local.yml": "allow_secret_hosts: 5\n"}, stderr: "local.yml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := secretsScratch(t)
			writeTree(t, dir, tc.files)
			got := runCLI(t, append([]string{"init", "-C", dir}, tc.args...))
			if got.code != 3 || !strings.Contains(got.stderr, tc.stderr) {
				t.Errorf("why: %s\nexit code %d, stderr %q; want 3 and stderr holding %q", tc.why, got.code, got.stderr, tc.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: %s\nstdout = %q, want nothing", tc.why, got.stdout)
			}
			if created := initCreated(t, dir); len(created) != 0 && tc.files[".glci/config.yml"] == "" {
				t.Errorf("why: %s\nthe run created %v", tc.why, created)
			}
			if _, err := os.Lstat(filepath.Join(dir, ".glci", "secrets.enc")); err == nil {
				t.Errorf("why: %s\nthe run created secrets.enc", tc.why)
			}
		})
	}
}

// Not parallel: init reads GLCI_MASTER_PASSWORD from the process environment
func TestInitSetsUpAProjectWithoutATerminal(t *testing.T) {
	skipOnTerminal(t)

	for _, remote := range []string{"", "git@gitlab.example.com:grp/p.git"} {
		for _, flag := range []string{"", "--non-interactive"} {
			t.Run("remote "+remote+" "+flag, func(t *testing.T) {
				if remote != "" {
					if _, err := exec.LookPath("git"); err != nil {
						t.Skipf("git is not on PATH (%v): the origin remote is read through it; the case is obligatory in the Linux job of CI", err)
					}
				}
				t.Setenv("GLCI_MASTER_PASSWORD", secretsMaster)

				dir := secretsScratch(t)
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig})
				if remote != "" {
					gitInit(t, dir)
					gitRun(t, dir, "remote", "add", "origin", remote)
				}
				args := []string{"init", "-C", dir}
				if flag != "" {
					args = append(args, flag)
				}
				got := runCLI(t, args)
				if got.code != 0 {
					t.Fatalf("exit code %d, want 0\nstderr: %s", got.code, got.stderr)
				}
				if !strings.Contains(got.stdout, "config: wrote .glci/config.yml\n") {
					t.Errorf("stdout lacks the note on config.yml:\n%s", got.stdout)
				}
				if strings.Contains(got.stdout+got.stderr, secretsMaster) {
					t.Errorf("the password reached the output:\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
				}

				src, err := os.ReadFile(filepath.Join(dir, ".glci", "config.yml"))
				if err != nil {
					t.Fatalf("reading config.yml: %v", err)
				}
				hasURL := strings.Contains(string(src), "url: https://gitlab.example.com\n")
				if hasURL != (remote != "") {
					t.Errorf("config.yml names the URL = %v for remote %q:\n%s", hasURL, remote, src)
				}
				if strings.Contains(string(src), "token_secret") {
					t.Errorf("config.yml names a token that nobody typed:\n%s", src)
				}

				store, err := os.ReadFile(filepath.Join(dir, ".glci", "secrets.enc"))
				if err != nil {
					t.Fatalf("reading secrets.enc: %v", err)
				}
				f, err := secrets.Parse(store)
				if err != nil {
					t.Fatalf("Parse: %v", err)
				}
				v, err := f.Unlock([]byte(secretsMaster))
				if err != nil {
					t.Fatalf("secrets.enc does not open with the password given: %v", err)
				}
				if names := v.Names(); len(names) != 0 {
					t.Errorf("secrets.enc holds %v, want an empty store", names)
				}

				again := runCLI(t, args)
				if again.code != 0 {
					t.Fatalf("second run: exit code %d, want 0\nstderr: %s", again.code, again.stderr)
				}
				after, err := os.ReadFile(filepath.Join(dir, ".glci", "config.yml"))
				if err != nil || string(after) != string(src) {
					t.Errorf("second run changed config.yml (%v):\n%s", err, after)
				}
				afterStore, err := os.ReadFile(filepath.Join(dir, ".glci", "secrets.enc"))
				if err != nil || string(afterStore) != string(store) {
					t.Errorf("second run changed secrets.enc (%v)", err)
				}
				if !strings.Contains(again.stdout, "config: .glci/config.yml exists: it is left as it is, only what it lacks is set up\n") {
					t.Errorf("second run stdout lacks the note on the existing config.yml:\n%s", again.stdout)
				}
			})
		}
	}
}

// Not parallel: init reads GLCI_MASTER_PASSWORD from the process environment
func TestInitStoreFailuresAreCode5(t *testing.T) {
	skipOnTerminal(t)

	tests := []struct {
		name     string
		why      string
		password string
		store    bool
		stderr   string
		created  []string
	}{
		{name: "no password", why: "a store cannot be made without one and nothing can be asked", stderr: initNoPassword},
		{
			name: "wrong password", why: "a store that is there is opened with the password given", password: "zzz-wrong", store: true,
			stderr: "glci: ", created: []string{"secrets.enc"},
		},
		{
			name: "no password for a store that is there", why: "SPEC §4.3: code 5 whatever the store state", store: true,
			stderr: initNoPassword, created: []string{"secrets.enc"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", tc.password)

			dir := secretsScratch(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig})
			var before []byte
			if tc.store {
				writeSecretStore(t, dir, secretsMaster, map[string]string{"NAME": "v"})
				before, _ = os.ReadFile(filepath.Join(dir, ".glci", "secrets.enc"))
			}
			got := runCLI(t, []string{"init", "-C", dir, "--non-interactive"})
			if got.code != 5 || !strings.Contains(got.stderr, tc.stderr) {
				t.Errorf("why: %s\nexit code %d, stderr %q; want 5 and stderr holding %q", tc.why, got.code, got.stderr, tc.stderr)
			}
			if diff := cmp.Diff(tc.created, initCreated(t, dir)); diff != "" {
				t.Errorf("why: %s\nfiles under .glci (-want +got):\n%s", tc.why, diff)
			}
			if tc.store {
				if after, _ := os.ReadFile(filepath.Join(dir, ".glci", "secrets.enc")); string(after) != string(before) {
					t.Errorf("why: %s\nsecrets.enc changed after a refused password", tc.why)
				}
			}
		})
	}
}
