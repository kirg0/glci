package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

type masterRun struct {
	status check.Status
	detail string
	code5  bool
	jobs   int
}

func masterOpts(root string, environ ...string) app.LintOptions {
	return app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		NoGit:         true,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main"},
		Environ:       runtimeEnviron(environ),
		GitLabVersion: pinnedVersion,
	}
}

func masterRepo(t *testing.T, store bool) string {
	t.Helper()

	root := writeRepo(t, map[string]string{".gitlab-ci.yml": "build:\n  script: [x]\n", ".glci/config.yml": formConfig})
	if store {
		ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"})
	}

	return root
}

func runWithMaster(t *testing.T, opts app.LintOptions, pw *app.MasterPassword) masterRun {
	t.Helper()

	runner := &fakeRunner{}
	res, err := app.Run(context.Background(), opts, app.CheckFlags{}, app.RunFlags{Runner: runner.run}, nil, pw, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	out := masterRun{code5: res.SecretStoreFailed(), jobs: len(runner.calls())}
	for _, o := range res.Checks {
		if o.Spec.ID == check.SecStore {
			out.status, out.detail = o.Result.Status, o.Result.Detail
		}
	}

	return out
}

func unaskedMaster(t *testing.T, opts app.LintOptions) *app.MasterPassword {
	t.Helper()

	pw, err := app.NewMasterPassword(opts, "", true, nil)
	if err != nil {
		t.Fatalf("NewMasterPassword = %v", err)
	}
	t.Cleanup(pw.Wipe)

	return pw
}

func newMaster(t *testing.T, opts app.LintOptions, command string, term secrets.Terminal) *app.MasterPassword {
	t.Helper()

	pw, err := app.NewMasterPassword(opts, command, false, term)
	if err != nil {
		t.Fatalf("NewMasterPassword = %v", err)
	}
	t.Cleanup(pw.Wipe)

	return pw
}

func TestMasterPasswordIsAskedOncePerProcess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		typed string
		ahead bool
		want  masterRun
	}{
		{name: "before the screen", why: "SPEC §6.4: once per process, every repeat gets a copy", typed: ssMaster, ahead: true, want: masterRun{status: check.StatusPass, detail: "secrets.enc opens: 1 secret, serial 1", jobs: 1}},
		{name: "without a screen", why: "SPEC §6.4: once per process", typed: ssMaster, want: masterRun{status: check.StatusPass, detail: "secrets.enc opens: 1 secret, serial 1", jobs: 1}},
		{name: "a wrong one before the screen", why: "SPEC §6.4: a wrong password is code 5 and starts no job", typed: "zzz-wrong", ahead: true, want: masterRun{status: check.StatusFail, detail: secrets.ErrWrongPassword.Error(), code5: true}},
		{name: "an empty one", why: "SPEC §6.4 row 4: run needs the store", typed: "", want: masterRun{status: check.StatusFail, detail: secrets.ErrNoPassword.Error(), code5: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := masterOpts(masterRepo(t, true))
			tty := &ssTTY{t: t, tty: true, replies: []string{tc.typed}}
			pw := newMaster(t, opts, "", tty)
			if tc.ahead {
				pw.AskAhead(context.Background())
				if _, prompts := tty.touched(); len(prompts) != 1 {
					t.Fatalf("why: the screen takes the terminal next\nprompts before the run = %q, want one", prompts)
				}
			}
			for i := range 2 {
				if diff := cmp.Diff(tc.want, runWithMaster(t, opts, pw), cmp.AllowUnexported(masterRun{})); diff != "" {
					t.Errorf("why: %s\nrun %d (-want +got):\n%s", tc.why, i+1, diff)
				}
			}
			if _, prompts := tty.touched(); len(prompts) != 1 {
				t.Errorf("why: %s\nprompts = %q, want one", tc.why, prompts)
			}
		})
	}
}

func TestMasterPasswordAsksNothingAheadWithoutAStoreToOpen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		store bool
		files map[string]string
	}{
		{name: "no store", why: "SPEC §5.5: the password is asked only when secrets.enc exists"},
		{name: "a file that is no store", why: "SPEC §5.5: a file that does not parse fails without a prompt", files: map[string]string{".glci/secrets.enc": "zzz-not-a-store"}},
		{name: "a local.yml that does not load", why: "the run stops on it, and a password_command in it is unknown", store: true, files: map[string]string{".glci/local.yml": "password_command: [\n"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := masterRepo(t, tc.store)
			for name, src := range tc.files {
				if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(testfs.TempDir(t), "ran")
			tty := &ssTTY{t: t, tty: true}
			pw := newMaster(t, masterOpts(root), touchCommand(marker), tty)
			pw.AskAhead(context.Background())
			if _, prompts := tty.touched(); len(prompts) != 0 {
				t.Errorf("why: %s\nprompts = %q, want none", tc.why, prompts)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("why: %s\nthe password command ran: stat = %v", tc.why, err)
			}
		})
	}
}

func TestMasterPasswordOfAStoreThatAppearsUnderTheScreen(t *testing.T) {
	t.Parallel()

	const again = "it is asked before the screen opens, so start glci run again"
	tests := []struct {
		name    string
		environ []string
		status  check.Status
		detail  string
		code5   bool
	}{
		{name: "nobody is asked", status: check.StatusFail, detail: again, code5: true},
		{name: "the environment still counts", environ: []string{"GLCI_MASTER_PASSWORD=" + ssMaster}, status: check.StatusPass, detail: "secrets.enc opens"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := masterRepo(t, false)
			opts := masterOpts(root, tc.environ...)
			marker := filepath.Join(testfs.TempDir(t), "ran")
			tty := &ssTTY{t: t, tty: true}
			pw := newMaster(t, opts, touchCommand(marker), tty)
			pw.AskAhead(context.Background())
			ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"})

			got := runWithMaster(t, opts, pw)
			if got.status != tc.status || got.code5 != tc.code5 || !strings.Contains(got.detail, tc.detail) {
				t.Errorf("sec.store = %v %q, code 5 = %v; want %v, %q, %v", got.status, got.detail, got.code5, tc.status, tc.detail, tc.code5)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the password command ran under the screen: stat = %v", err)
			}
		})
	}
}

func TestMasterPasswordRefusesTheFlagInsideGitLabCI(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		command string
		environ []string
		want    error
	}{
		{name: "the flag", command: "echo x", environ: []string{"GITLAB_CI=true"}, want: secrets.ErrPasswordCommandInCI},
		{name: "no flag", environ: []string{"GITLAB_CI=true"}},
		{name: "the flag outside CI", command: "echo x", environ: []string{"GITLAB_CI=false"}},
	} {
		if _, err := app.NewMasterPassword(app.LintOptions{Environ: tc.environ}, tc.command, true, nil); !errors.Is(err, tc.want) {
			t.Errorf("%s: NewMasterPassword = %v, want %v", tc.name, err, tc.want)
		}
	}
}
