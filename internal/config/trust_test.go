package config_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
)

func TestTrustGateRefusesATrackedLocalYml(t *testing.T) {
	t.Parallel()

	root := repoWithLocal(t)
	tracker := &fakeTracker{state: config.TrackTracked}
	loader := config.Loader{Root: root, Git: tracker, Env: noEnv()}

	res, list := loader.Load()

	if res.LocalStatus != config.LocalRefused {
		t.Errorf("LocalStatus = %s, want %s: git tracks the file", res.LocalStatus, config.LocalRefused)
	}
	if res.LocalStatus.Trusted() {
		t.Errorf("LocalStatus.Trusted() = true for %s", res.LocalStatus)
	}
	if diff := cmp.Diff(config.Local{}, res.Local); diff != "" {
		t.Errorf("Local (-want zero +got): a tracked local.yml is not read at all, including its harmless keys\n%s", diff)
	}

	src := fixture(t, "local/full.yml")
	parsed, _, d := config.ParseLocal(".glci/local.yml", src)
	wantNoDiagnostics(t, "parsing the local fixture on its own", d.Errors)
	if parsed.DefaultBranch != markerDefaultBranch || parsed.PasswordCommand == "" || len(parsed.AllowSecretHosts) == 0 {
		t.Fatalf("the fixture testdata/local/full.yml carries no markers to look for: %+v", parsed)
	}

	rendered := fmt.Sprintf("%+v%+v", res, messages(list))
	for _, marker := range []string{markerDefaultBranch, markerPassword, markerHost} {
		if strings.Contains(rendered, marker) {
			t.Errorf("the marker %q of the refused local.yml appears in the load result:\n%s", marker, rendered)
		}
	}
	if got := res.LocalKeys.File(); got != "" {
		t.Errorf("LocalKeys.File() = %q, want empty: the file was never parsed, so there is no key index for it", got)
	}

	e := only(t, "diagnostics of a tracked local.yml", list)
	if want := "the file is under version control: it describes the trust of this machine and cannot come from the repository"; e.Msg != want {
		t.Errorf("the refusal reads %q, want %q", e.Msg, want)
	}
	if e.Pos.File != ".glci/local.yml" {
		t.Errorf("the refusal stands at %q, want .glci/local.yml: the position names the file, the message does not repeat it", e.Pos.File)
	}
	if e.Hint == "" {
		t.Error("the refusal carries no hint; the user has to be told to remove the file from the index")
	}
	if !strings.Contains(e.Hint, "index") {
		t.Errorf("the hint reads %q, want it to name the index the file has to leave", e.Hint)
	}
	if e.Code != "" {
		t.Errorf("the refusal carries the check id %q; the trust gate is a precondition and not a check of SPEC §5, and an id would put it into --skip-checks", e.Code)
	}
	wantNoDiagnostics(t, "warnings of a tracked local.yml", res.Warnings)

	if got, want := tracker.askedPath(), ".glci/local.yml"; got != want {
		t.Errorf("git was asked about %q, want %q", got, want)
	}
	if got := tracker.calls.Load(); got != 1 {
		t.Errorf("git was asked %d times, want exactly 1", got)
	}
}

func TestTrustGateOutcomes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		state  config.TrackState
		err    error
		noGit  bool
		envs   map[string]string
		status config.LocalStatus

		wantBranch   string
		wantPassword string
		wantHosts    bool
		wantErrors   int
		wantWarnings int
	}{
		{
			name:   "untracked_is_trusted_and_read_whole",
			state:  config.TrackUntracked,
			status: config.LocalTrusted,

			wantBranch:   markerDefaultBranch,
			wantPassword: "printf " + markerPassword,
			wantHosts:    true,
		},
		{
			name:   "no_git_flag_degrades",
			noGit:  true,
			status: config.LocalDegraded,

			wantBranch:   markerDefaultBranch,
			wantWarnings: 2,
		},
		{
			name:   "git_could_not_answer_degrades",
			state:  config.TrackUnknown,
			err:    errors.New("exec: \"git\": executable file not found in $PATH"),
			status: config.LocalDegraded,

			wantBranch:   markerDefaultBranch,
			wantWarnings: 2,
		},
		{
			name:   "unknown_without_a_reason_degrades",
			state:  config.TrackUnknown,
			status: config.LocalDegraded,

			wantBranch:   markerDefaultBranch,
			wantWarnings: 2,
		},
		{
			name:   "gitlab_ci_drops_the_password_command_of_a_trusted_file",
			state:  config.TrackUntracked,
			envs:   map[string]string{"GITLAB_CI": "true"},
			status: config.LocalTrusted,

			wantBranch:   markerDefaultBranch,
			wantHosts:    true,
			wantWarnings: 1,
		},
		{
			name:   "gitlab_ci_and_an_unknown_status_drop_both",
			state:  config.TrackUnknown,
			envs:   map[string]string{"GITLAB_CI": "true"},
			status: config.LocalDegraded,

			wantBranch:   markerDefaultBranch,
			wantWarnings: 2,
		},
		{
			name:   "gitlab_ci_does_not_soften_a_refusal",
			state:  config.TrackTracked,
			envs:   map[string]string{"GITLAB_CI": "true"},
			status: config.LocalRefused,

			wantErrors: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := repoWithLocal(t)
			tracker := &fakeTracker{state: tc.state, err: tc.err}
			loader := config.Loader{Root: root, Git: tracker, NoGit: tc.noGit, Env: env(tc.envs)}

			res, list := loader.Load()

			if res.LocalStatus != tc.status {
				t.Errorf("LocalStatus = %s, want %s\n%s", res.LocalStatus, tc.status, report("diagnostics", list))
			}
			if res.LocalStatus.Trusted() != (tc.status == config.LocalTrusted) {
				t.Errorf("LocalStatus.Trusted() = %v for status %s", res.LocalStatus.Trusted(), res.LocalStatus)
			}
			if got := res.Local.DefaultBranch; got != tc.wantBranch {
				t.Errorf("local.default_branch = %q, want %q: the fallback for a shallow clone is not a trust-bearing key", got, tc.wantBranch)
			}
			if got := res.Local.PasswordCommand; got != tc.wantPassword {
				t.Errorf("local.password_command = %q, want %q", got, tc.wantPassword)
			}
			if hosts := len(res.Local.AllowSecretHosts) > 0; hosts != tc.wantHosts {
				t.Errorf("local.allow_secret_hosts holds %d entries, want any = %v: only a machine whose git could be asked may widen where a secret goes", len(res.Local.AllowSecretHosts), tc.wantHosts)
			}
			if got := list.Len(); got != tc.wantErrors {
				t.Errorf("%d errors, want %d\n%s", got, tc.wantErrors, report("errors", list))
			}
			if got := res.Warnings.Len(); got != tc.wantWarnings {
				t.Errorf("%d warnings, want %d\n%s", got, tc.wantWarnings, report("warnings", res.Warnings))
			}
			if tc.wantPassword == "" && tc.status != config.LocalRefused {
				e := wantMessage(t, "warnings", res.Warnings, "password_command")
				if !strings.Contains(e.Msg, "ignored") {
					t.Errorf("the warning reads %q, want it to say the key is ignored", e.Msg)
				}
			}
			for _, w := range res.Warnings.Errs {
				if w.Pos.File != ".glci/local.yml" || strings.Contains(w.Msg, ".glci/local.yml") {
					t.Errorf("the warning stands at %q and reads %q; want it at .glci/local.yml, named by the position alone", w.Pos.File, w.Msg)
				}
			}
			if tc.noGit && tracker.calls.Load() != 0 {
				t.Errorf("git was asked %d times under --no-git, want 0", tracker.calls.Load())
			}
		})
	}
}

func TestGitLabCIDetectionIsTheExactValueTrue(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		value string
		set   bool
		inCI  bool
	}{
		{name: "lowercase_true", value: "true", set: true, inCI: true},
		{name: "uppercase_true", value: "TRUE", set: true},
		{name: "capitalised_true", value: "True", set: true},
		{name: "mixed_case_true", value: "tRuE", set: true},
		{name: "true_with_a_trailing_space", value: "true ", set: true},
		{name: "false", value: "false", set: true},
		{name: "one", value: "1", set: true},
		{name: "yes", value: "yes", set: true},
		{name: "empty_but_set", value: "", set: true},
		{name: "unset", value: "", set: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			vars := map[string]string{}
			if tc.set {
				vars["GITLAB_CI"] = tc.value
			}
			loader := config.Loader{
				Root: repoWithLocal(t),
				Git:  &fakeTracker{state: config.TrackUntracked},
				Env:  env(vars),
			}

			res, list := loader.Load()
			wantNoDiagnostics(t, "errors", list)

			if res.LocalStatus != config.LocalTrusted {
				t.Fatalf("LocalStatus = %s, want %s: this case is about the environment and not about git", res.LocalStatus, config.LocalTrusted)
			}
			kept := res.Local.PasswordCommand != ""
			if kept == tc.inCI {
				t.Errorf("GITLAB_CI=%q (set=%v): password_command = %q, want it %s",
					tc.value, tc.set, res.Local.PasswordCommand, map[bool]string{true: "dropped", false: "kept"}[tc.inCI])
			}
			if tc.inCI {
				e := wantMessage(t, "warnings", res.Warnings, "password_command")
				if !strings.Contains(e.Msg, "GitLab CI") {
					t.Errorf("the warning reads %q, want it to name GitLab CI as the reason", e.Msg)
				}
			}
		})
	}
}

func TestLocalYmlIsAbsent(t *testing.T) {
	t.Parallel()

	tracker := &fakeTracker{state: config.TrackTracked}
	loader := config.Loader{Root: repoWith(t, nil), Git: tracker, Env: noEnv()}

	res, list := loader.Load()

	wantNoDiagnostics(t, "errors", list)
	wantNoDiagnostics(t, "warnings", res.Warnings)
	if res.LocalStatus != config.LocalAbsent {
		t.Errorf("LocalStatus = %s, want %s", res.LocalStatus, config.LocalAbsent)
	}
	if diff := cmp.Diff(config.Local{}, res.Local); diff != "" {
		t.Errorf("Local (-want zero +got):\n%s", diff)
	}
	if got := tracker.calls.Load(); got != 0 {
		t.Errorf("git was asked %d times about a file that does not exist, want 0", got)
	}
}

func TestLocalYmlAsADirectoryIsNotAFile(t *testing.T) {
	t.Parallel()

	root := repoWith(t, map[string]string{".glci/local.yml/keep.txt": "not a configuration\n"})
	loader := config.Loader{Root: root, Git: &fakeTracker{state: config.TrackUntracked}, Env: noEnv()}

	res, list := loader.Load()

	wantNoDiagnostics(t, "errors", list)
	if res.LocalStatus != config.LocalAbsent {
		t.Errorf("LocalStatus = %s, want %s: a directory is not the file", res.LocalStatus, config.LocalAbsent)
	}
}

func TestLoadDoesNotRunThePasswordCommand(t *testing.T) {
	t.Parallel()

	root := repoWith(t, nil)
	sentinel := filepath.Join(root, "executed.txt")
	local := "password_command: \"" + touchCommand(sentinel) + "\"\n"
	if err := os.MkdirAll(filepath.Join(root, ".glci"), 0o777); err != nil {
		t.Fatalf("creating .glci: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".glci", "local.yml"), []byte(local), 0o666); err != nil {
		t.Fatalf("writing local.yml: %v", err)
	}

	loader := config.Loader{Root: root, Git: &fakeTracker{state: config.TrackUntracked}, Env: noEnv()}
	res, list := loader.Load()
	wantNoDiagnostics(t, "errors", list)

	if _, err := os.Stat(sentinel); err == nil {
		t.Fatalf("%s exists: the load executed the password_command it read, and lint, check and dump must run nothing at all (SPEC §24.2)", sentinel)
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", sentinel, err)
	}
	if res.Local.PasswordCommand == "" {
		t.Error("password_command is empty; the string is carried to whoever is allowed to run it, and this case cannot tell 'not executed' from 'not read'")
	}
}

func touchCommand(path string) string {
	slashed := filepath.ToSlash(path)
	if os.PathSeparator == '\\' {
		return "cmd /c type nul > " + slashed
	}

	return "touch " + slashed
}

func TestTrustGateRefusesWhenNoTrackerIsWired(t *testing.T) {
	t.Parallel()

	t.Run("nil_tracker_refuses_the_file", func(t *testing.T) {
		t.Parallel()

		res, list := config.Loader{Root: repoWithLocal(t), Env: noEnv()}.Load()

		if res.LocalStatus != config.LocalRefused {
			t.Errorf("LocalStatus = %s, want %s: nothing was wired into Loader.Git, and that is a refusal, not an unknown status\n%s",
				res.LocalStatus, config.LocalRefused, report("diagnostics", list))
		}
		if res.Local.DefaultBranch != "" {
			t.Errorf("local.default_branch = %q, want empty: not a single key of a refused file is read", res.Local.DefaultBranch)
		}
		if got := len(list.Errs); got != 1 {
			t.Fatalf("errors = %d, want exactly 1\n%s", got, report("errors", list))
		}
		e := list.Errs[0]
		if want := "cannot tell whether git tracks the file: no git tracker was wired into the loader"; e.Msg != want {
			t.Errorf("message = %q, want %q", e.Msg, want)
		}
		if e.Pos.File != ".glci/local.yml" {
			t.Errorf("the refusal stands at %q, want .glci/local.yml", e.Pos.File)
		}
		if e.Code != "" {
			t.Errorf("code = %q, want empty: a load diagnostic carries no check ID (ADR-0072)", e.Code)
		}
	})

	t.Run("nil_tracker_under_no_git_reads_degraded", func(t *testing.T) {
		t.Parallel()

		res, list := config.Loader{Root: repoWithLocal(t), NoGit: true, Env: noEnv()}.Load()

		wantNoDiagnostics(t, "errors", list)
		if res.LocalStatus != config.LocalDegraded {
			t.Errorf("LocalStatus = %s, want %s: --no-git leaves the status unknown, and unknown is a degraded read",
				res.LocalStatus, config.LocalDegraded)
		}
		if res.Local.DefaultBranch != markerDefaultBranch {
			t.Errorf("local.default_branch = %q, want %q: the harmless keys are read", res.Local.DefaultBranch, markerDefaultBranch)
		}
		if res.Local.PasswordCommand != "" {
			t.Errorf("password_command = %q, want it dropped: whether git tracks the file is unknown", res.Local.PasswordCommand)
		}
		if len(res.Local.AllowSecretHosts) != 0 {
			t.Errorf("allow_secret_hosts = %v, want it dropped: whether git tracks the file is unknown", res.Local.AllowSecretHosts)
		}
	})

	t.Run("nil_tracker_without_local_yml_is_not_asked", func(t *testing.T) {
		t.Parallel()

		root := repoWith(t, map[string]string{".glci/config.yml": "version: 1\n"})
		res, list := config.Loader{Root: root, Env: noEnv()}.Load()

		wantNoDiagnostics(t, "errors", list)
		if res.LocalStatus != config.LocalAbsent {
			t.Errorf("LocalStatus = %s, want %s", res.LocalStatus, config.LocalAbsent)
		}
		if !res.ConfigFound {
			t.Error("ConfigFound = false, want config.yml read: the gate is about local.yml alone")
		}
	})
}

func TestTrackStateString(t *testing.T) {
	t.Parallel()

	cases := map[config.TrackState]string{
		config.TrackUnknown:   "unknown",
		config.TrackTracked:   "tracked",
		config.TrackUntracked: "untracked",
		config.TrackState(9):  "invalid",
	}
	for state, want := range cases {
		if got := state.String(); got != want {
			t.Errorf("TrackState(%d).String() = %q, want %q", state, got, want)
		}
	}
	var zero config.TrackState
	if zero != config.TrackUnknown {
		t.Errorf("the zero TrackState is %s, want %s", zero, config.TrackUnknown)
	}
}

func TestLocalStatusString(t *testing.T) {
	t.Parallel()

	cases := map[config.LocalStatus]string{
		config.LocalAbsent:    "absent",
		config.LocalTrusted:   "trusted",
		config.LocalDegraded:  "degraded",
		config.LocalRefused:   "refused",
		config.LocalStatus(9): "unknown",
	}
	for status, want := range cases {
		if got := status.String(); got != want {
			t.Errorf("LocalStatus(%d).String() = %q, want %q", status, got, want)
		}
		if trusted := status.Trusted(); trusted != (status == config.LocalTrusted) {
			t.Errorf("LocalStatus(%d).Trusted() = %v", status, trusted)
		}
	}
	var zero config.LocalStatus
	if zero != config.LocalAbsent {
		t.Errorf("the zero LocalStatus is %s, want %s: the state of a machine without the file", zero, config.LocalAbsent)
	}
}
