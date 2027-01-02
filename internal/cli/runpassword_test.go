package cli_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

const passwordLog = "password-command.log"

// The log gets a line each time the command runs, so its absence tells that nothing was executed
func loggedCommand(dir, then string) string {
	log := filepath.ToSlash(filepath.Join(dir, passwordLog))
	if os.PathSeparator == '\\' {
		return "echo ran>>" + log + "&" + then
	}

	return "echo ran>>'" + log + "'; " + then
}

func commandRuns(t *testing.T, dir string) int {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(dir, passwordLog))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}

	return strings.Count(string(data), "ran")
}

func runPasswordDir(t *testing.T, config string) string {
	t.Helper()

	dir := checkStoreDir(t, checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1"}))
	writeTree(t, dir, map[string]string{".gitlab-ci.yml": config})
	gitInit(t, dir)

	return dir
}

func writePasswordCommand(t *testing.T, dir, command string) {
	t.Helper()

	writeTree(t, dir, map[string]string{".glci/local.yml": "password_command: '" + strings.ReplaceAll(command, "'", "''") + "'\n"})
}

// Without --no-git: a local.yml whose tracking is unknown loses its password_command
func runPasswordArgs(dir string, extra ...string) []string {
	return append([]string{"run", "-C", dir, "--source", "push", "--ref", "main", "--skip-checks", gitChecks}, extra...)
}

func storeVerdict(evs []events.Event) string {
	for _, ev := range evs {
		if r, ok := ev.Data.(events.CheckResult); ok && r.ID == "sec.store" {
			return r.Status
		}
	}

	return "absent"
}

// Not parallel: GLCI_MASTER_PASSWORD and GITLAB_CI are read from the process environment
func TestRunTakesThePasswordFromTheCommand(t *testing.T) {
	good := "echo " + checkStoreMaster
	tests := []struct {
		name   string
		why    string
		flag   string
		local  string
		env    string
		store  string
		detail string
		code   int
		runs   int
	}{
		{name: "the flag", why: "SPEC §6.4 source 1", flag: good, store: "pass", runs: 1},
		{name: "local.yml", why: "SPEC §6.4: the key equals the flag", local: good, store: "pass", runs: 1},
		{name: "the flag over local.yml", why: "ADR-0266 D4", flag: good, local: "echo zzz-wrong", store: "pass", runs: 1},
		{name: "over the environment", why: "SPEC §6.4: source 1 comes before source 2", flag: good, env: "zzz-wrong", store: "pass", runs: 1},
		{name: "a wrong password", why: "SPEC §6.4: code 5", flag: "echo zzz-wrong", store: "fail", detail: "wrong master password", code: 5, runs: 1},
		{name: "a command that fails", why: "SPEC §6.4: no switch to the next source", flag: "exit 3", env: checkStoreMaster, store: "fail", detail: "password command failed: exit status 3", code: 5, runs: 1},
		{name: "no source", why: "SPEC §6.4 row 4", store: "fail", detail: "no master password", code: 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GITLAB_CI", "")
			t.Setenv("GLCI_MASTER_PASSWORD", tc.env)
			dir := runPasswordDir(t, manualConfig)
			args := runPasswordArgs(dir, "--output", "json", "--non-interactive")
			if tc.flag != "" {
				args = append(args, "--password-command", loggedCommand(dir, tc.flag))
			}
			if tc.local != "" {
				writePasswordCommand(t, dir, loggedCommand(dir, tc.local))
			}

			got := runCLI(t, args)
			store := checksByID(t, streamedChecks(t, got.stdout))["sec.store"]
			if got.code != tc.code || store.Status != tc.store || !strings.Contains(store.Detail, tc.detail) {
				t.Errorf("why: %s\nexit code %d, sec.store %s (%q); want %d, %s, %q\nstderr: %s", tc.why, got.code, store.Status, store.Detail, tc.code, tc.store, tc.detail, got.stderr)
			}
			if n := commandRuns(t, dir); n != tc.runs {
				t.Errorf("why: %s\nthe password command ran %d times, want %d", tc.why, n, tc.runs)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD and GITLAB_CI are read from the process environment
func TestRunInsideGitLabCINeverRunsThePasswordCommand(t *testing.T) {
	for _, source := range []string{"flag", "local.yml"} {
		for _, inCI := range []bool{true, false} {
			name := source + " outside CI"
			if inCI {
				name = source + " in CI"
			}
			t.Run(name, func(t *testing.T) {
				t.Setenv("GITLAB_CI", "")
				if inCI {
					t.Setenv("GITLAB_CI", "true")
				}
				t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
				dir := runPasswordDir(t, manualConfig)
				command := loggedCommand(dir, "echo "+checkStoreMaster)
				report := filepath.Join(dir, "stream.json")
				writeTree(t, dir, map[string]string{"stream.json": "zzz-previous"})
				args := runPasswordArgs(dir, "--non-interactive", "--json", report)
				if source == "flag" {
					args = append(args, "--password-command", command)
				} else {
					writePasswordCommand(t, dir, command)
				}

				got := runCLI(t, args)
				runs := commandRuns(t, dir)
				if !inCI {
					if got.code != 0 || runs != 1 {
						t.Fatalf("control: exit code %d, the command ran %d times, want 0 and 1: the case in CI proves nothing\nstderr: %s", got.code, runs, got.stderr)
					}

					return
				}
				if runs != 0 {
					t.Errorf("why: SPEC §24.1, a commit must not run a command on the runner\nthe command ran %d times", runs)
				}
				if source == "local.yml" {
					if want := "password_command is ignored: glci is running inside GitLab CI"; got.code != 0 || !strings.Contains(got.stderr, want) {
						t.Errorf("why: SPEC §6.4, the key is dropped and the next source serves\nexit code %d, want 0 and a warning %q\nstderr: %s", got.code, want, got.stderr)
					}

					return
				}
				if want := "glci: password command is refused under GITLAB_CI=true: set GLCI_MASTER_PASSWORD instead\n"; got.code != 3 || got.stderr != want {
					t.Errorf("why: SPEC §6.4, the flag is code 3\nexit code %d, stderr %q; want 3, %q", got.code, got.stderr, want)
				}
				if data, err := os.ReadFile(report); err != nil || string(data) != "zzz-previous" {
					t.Errorf("why: a usage error keeps the report of the previous run\n--json file = %q, %v", data, err)
				}
			})
		}
	}
}

// Not parallel: GLCI_MASTER_PASSWORD and GITLAB_CI are read from the process environment
func TestReadingCommandsNeverRunThePasswordCommandOfLocalYml(t *testing.T) {
	t.Setenv("GITLAB_CI", "")
	t.Setenv("GLCI_MASTER_PASSWORD", "")
	dir := runPasswordDir(t, manualConfig)
	writePasswordCommand(t, dir, loggedCommand(dir, "echo "+checkStoreMaster))
	profile := []string{"-C", dir, "--source", "push", "--ref", "main"}
	tests := [][]string{
		append([]string{"check", "--non-interactive", "--skip-checks", gitChecks}, profile...),
		append([]string{"tree", "--output", "plain"}, profile...),
		append([]string{"list"}, profile...),
		append([]string{"vars"}, profile...),
		append([]string{"show", "build"}, profile...),
		append([]string{"graph", "--format", "dot"}, profile...),
		append([]string{"baseline", "write", "--to", "baseline.json"}, profile...),
		{"lint", "-C", dir},
		{"dump", "-C", dir},
		{"matrix", "-C", dir},
		{"includes", "list", "-C", dir},
		{"includes", "test", "-C", dir},
		{"includes", "refresh", "-C", dir},
		{"secrets", "list", "-C", dir},
	}
	for _, args := range tests {
		got := runCLI(t, args)
		if n := commandRuns(t, dir); n != 0 {
			t.Fatalf("why: SPEC §24.2, a reading command executes nothing\n%v ran the password command %d times\nexit code %d, stderr: %s", args, n, got.code, got.stderr)
		}
	}
	if got := runCLI(t, runPasswordArgs(dir, "--non-interactive")); got.code != 0 || commandRuns(t, dir) != 1 {
		t.Errorf("control: run exits %d, the command ran %d times, want 0 and 1: the silence above proves nothing\nstderr: %s", got.code, commandRuns(t, dir), got.stderr)
	}
}

func TestRunRefusesAnEmptyPasswordCommand(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": manualConfig})
	got := runCLI(t, runArgs(dir, "--password-command", ""))
	if want := "glci: invalid value \"\" for --password-command: a command that prints the master password\n"; got.code != 3 || got.stderr != want {
		t.Errorf("exit code %d, stderr %q; want 3, %q", got.code, got.stderr, want)
	}
}

type typedTerminal struct {
	reply  string
	cancel context.CancelFunc
	asked  int
}

func (*typedTerminal) IsTerminal() bool { return true }

func (f *typedTerminal) ReadPassword(string) ([]byte, error) {
	f.asked++
	if f.cancel != nil {
		f.cancel()

		return nil, context.Canceled
	}

	return []byte(f.reply), nil
}

func runCLIAtTerminal(ctx context.Context, t *testing.T, term *typedTerminal, screen tuiFunc, args []string) cliRun {
	t.Helper()

	out := &terminalBuilder{}
	var errOut strings.Builder
	root := newTree(t)
	root.SetArgs(pinVersion(args))
	root.SetOut(out)
	root.SetErr(&errOut)
	code := cli.Report(&errOut, root.ExecuteContext(cli.WithTerminal(cli.WithTUIRunner(ctx, screen), term)))

	return ranCLI(code, out.String(), errOut.String())
}

// Not parallel: GLCI_MASTER_PASSWORD and GITLAB_CI are read from the process environment
func TestRunUnderTheScreenAsksBeforeItOpensAndOnce(t *testing.T) {
	tests := []struct {
		name    string
		why     string
		typed   string
		command string
		extra   []string
		prompts int
		runs    int
		store   string
		code    int
	}{
		{name: "the prompt", why: "SPEC §6.4, §8.5: the screen owns the terminal once it is drawn", typed: checkStoreMaster, prompts: 1, store: "pass"},
		{name: "the command", why: "SPEC §6.4: the command inherits the terminal", command: "echo " + checkStoreMaster, runs: 1, store: "pass"},
		{name: "a wrong password", why: "SPEC §6.4: code 5, and the repeat does not ask again", typed: "zzz-wrong", prompts: 1, store: "fail", code: 5},
		{name: "--non-interactive", why: "SPEC §6.4 row 4", extra: []string{"--non-interactive"}, store: "fail", code: 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GITLAB_CI", "")
			t.Setenv("GLCI_MASTER_PASSWORD", "")
			dir := runPasswordDir(t, repeatConfig)
			args := runPasswordArgs(dir, tc.extra...)
			if tc.command != "" {
				args = append(args, "--password-command", loggedCommand(dir, tc.command))
			}
			term := &typedTerminal{reply: tc.typed}
			rec := &repeatSession{t: t, steps: []repeatStep{{job: ""}, {job: "zzz-b"}}}
			screen := func(ctx context.Context, in io.Reader, out io.Writer, opts tui.Options) error {
				if n := commandRuns(t, dir); term.asked != tc.prompts || n != tc.runs {
					t.Errorf("why: %s\nwhen the screen opens: %d prompts, the command ran %d times; want %d and %d", tc.why, term.asked, n, tc.prompts, tc.runs)
				}

				return rec.run(ctx, in, out, opts)
			}

			got := runCLIAtTerminal(context.Background(), t, term, screen, args)
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			var verdicts []string
			for _, run := range rec.runs {
				verdicts = append(verdicts, storeVerdict(run))
				if picked := pickedOf(run); (len(picked) > 0) != (tc.store == "pass") {
					t.Errorf("why: %s\njobs selected = %v with sec.store %s", tc.why, picked, tc.store)
				}
			}
			if diff := cmp.Diff([]string{tc.store, tc.store, tc.store}, verdicts); diff != "" {
				t.Errorf("why: %s\nsec.store of the run, r and R (-want +got):\n%s", tc.why, diff)
			}
			if n := commandRuns(t, dir); term.asked != tc.prompts || n != tc.runs {
				t.Errorf("why: SPEC §6.4, once per process\n%d prompts, the command ran %d times; want %d and %d", term.asked, n, tc.prompts, tc.runs)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestRunCanceledAtThePromptOpensNoScreen(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")
	dir := runPasswordDir(t, manualConfig)
	report := filepath.Join(dir, "stream.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	got := runCLIAtTerminal(ctx, t, &typedTerminal{cancel: cancel}, refuseScreen(t), runPasswordArgs(dir, "--json", report))
	if got.code != 3 || got.stderr != cancelLine || got.stdout != "" {
		t.Errorf("why: SPEC §4.3, Ctrl-C at the prompt is code 3\nexit code %d, stderr %q, stdout %q; want 3, %q, nothing", got.code, got.stderr, got.stdout, cancelLine)
	}
	requireCanceledStreamEnd(t, readStream(t, report))
}
